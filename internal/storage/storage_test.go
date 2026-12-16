package storage

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"shiphub/internal/config"
)

func multipartProbeRequest(w http.ResponseWriter, r *http.Request) bool {
	q := r.URL.Query()
	switch {
	case r.Method == "POST" && q.Has("uploads"):
		fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>test-probe</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == "PUT" && q.Get("uploadId") == "test-probe" && q.Get("partNumber") == "1":
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("ETag", `"probe-part"`)
	case r.Method == "POST" && q.Get("uploadId") == "test-probe":
		fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>probe</ETag></CompleteMultipartUploadResult>`)
	default:
		return false
	}
	return true
}

func TestRemoteProbeRetriesTransientReadsOnly(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		wantReads int32
		wantError string
	}{
		{"dropped connection", 0, 2, ""},
		{"unavailable", 503, 2, "HTTP 503"},
		{"signature rejected", 403, 1, "HTTP 403"},
		{"unexpected contents", 200, 1, "invalid body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var puts, reads, deletes atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if multipartProbeRequest(w, r) {
					return
				}
				switch r.Method {
				case http.MethodPut:
					puts.Add(1)
					_, _ = io.Copy(io.Discard, r.Body)
				case http.MethodGet:
					attempt := reads.Add(1)
					if tc.status == 0 {
						if attempt == 1 {
							panic(http.ErrAbortHandler)
						}
						fmt.Fprint(w, "shiphub probe\n")
						return
					}
					http.Error(w, "private payload", tc.status)
				case http.MethodDelete:
					deletes.Add(1)
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer origin.Close()
			driver, err := newAliOSS("oss", config.Provider{
				Type: "aliyun-oss", Endpoint: origin.URL, Bucket: "shiphub-assets", Region: "cn-hangzhou",
			}, func(string) (string, string, string, bool, error) {
				return "test-key", "test-secret", "", true, nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = driver.HealthCheck(context.Background())
			if (err == nil) != (tc.wantError == "") || err != nil && !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("unexpected probe error: %v", err)
			}
			if puts.Load() != 1 || reads.Load() != tc.wantReads || deletes.Load() != 1 {
				t.Fatalf("PUT/GET/DELETE = %d/%d/%d", puts.Load(), reads.Load(), deletes.Load())
			}
		})
	}
}

func TestProbeCancellationRedactsSignature(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := probeGET(ctx, "https://cdn.example.com/probe?auth_key=secret", "")
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("expected cancellation without signed URL: %v", err)
	}
}

func TestDeliveryChecksRangeAndRecoversAfterProbe(t *testing.T) {
	var supportsRanges atomic.Bool
	var reads atomic.Int32
	edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if supportsRanges.Load() {
			http.ServeContent(w, r, "app.exe", time.Time{}, strings.NewReader("test"))
			return
		}
		fmt.Fprint(w, "test")
	}))
	defer edge.Close()
	var health deliveryHealth
	req := httptest.NewRequest("GET", "/download", nil)
	if !health.CanRedirect(req, "file", edge.URL, 4) {
		t.Fatal("full download was rejected")
	}
	req.Header.Set("Range", "bytes=1-2")
	if health.CanRedirect(req, "file", edge.URL, 4) || reads.Load() != 1 {
		t.Fatal("full-body response accepted as a range")
	}
	supportsRanges.Store(true)
	health.recordRead(false)
	if health.CanRedirect(req, "file", edge.URL, 4) || reads.Load() != 1 {
		t.Fatal("failed delivery domain still in use")
	}
	health.recordRead(true)
	if !health.CanRedirect(req, "file", edge.URL, 4) || reads.Load() != 2 {
		t.Fatal("working range delivery did not resume")
	}
}

func TestAliOSSProbeAndCustomDomain(t *testing.T) {
	t.Setenv("TEST_OSS_ACCESS_KEY_ID", "test-key")
	t.Setenv("TEST_OSS_ACCESS_KEY_SECRET", "test-secret")
	var mu sync.Mutex
	var object, objectPath string
	var methods []string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		methods = append(methods, r.Method)
		if !strings.HasPrefix(r.URL.Path, "/shiphub-assets/prefix/probe/") {
			t.Errorf("unexpected OSS path: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if multipartProbeRequest(w, r) {
			return
		}
		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil || !strings.HasPrefix(r.Header.Get("Authorization"), "OSS4-HMAC-SHA256 ") {
				t.Errorf("missing native OSS authorization or unreadable body: %v", err)
				w.WriteHeader(400)
				return
			}
			object, objectPath = string(body), r.URL.Path
		case http.MethodGet:
			q := r.URL.Query()
			if r.URL.Path != objectPath || q.Get("x-oss-signature") == "" || q.Get("x-oss-expires") != "60" {
				t.Error("missing native OSS presigned GET parameters")
				w.WriteHeader(403)
				return
			}
			fmt.Fprint(w, object)
		case http.MethodDelete:
			if r.URL.Path != objectPath || !strings.HasPrefix(r.Header.Get("Authorization"), "OSS4-HMAC-SHA256 ") {
				t.Error("missing native OSS delete authorization or unexpected key")
				w.WriteHeader(403)
				return
			}
			object = ""
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer origin.Close()
	cfg := config.Provider{Type: "aliyun-oss", Region: "cn-hangzhou", Endpoint: origin.URL,
		Bucket: "shiphub-assets", Prefix: "prefix/", SecretRef: "TEST_OSS", SignTTL: "20m"}
	driver, err := newAliOSS("oss", cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := driver.HealthCheck(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	probeMethods, residue := strings.Join(methods, ","), object
	mu.Unlock()
	if probeMethods != "PUT,GET,POST,PUT,POST,DELETE" || residue != "" {
		t.Fatalf("probe methods %s, object after cleanup %q", probeMethods, residue)
	}

	cfg.Domain = "https://download.example.com"
	driver, err = newAliOSS("oss", cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := driver.PresignGetURL(ctx, "release/test file.zip", "测试.zip", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	location, err := url.Parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	q := location.Query()
	if location.Host != "download.example.com" || location.Path != "/prefix/release/test file.zip" ||
		q.Get("x-oss-signature") == "" || q.Get("x-oss-expires") != "1200" ||
		q.Get("response-content-disposition") != Disposition("测试.zip") {
		t.Fatal("custom domain URL did not preserve the native OSS signature, key, TTL, and file name")
	}
}

func TestR2DeliveryUsesOriginSignature(t *testing.T) {
	t.Setenv("TEST_R2_ACCESS_KEY_ID", "test-key")
	t.Setenv("TEST_R2_ACCESS_KEY_SECRET", "test-secret")
	cfg := config.Provider{Type: "cloudflare-r2", Region: "auto", Endpoint: "https://account.r2.cloudflarestorage.com",
		Bucket: "shiphub-assets", Prefix: "prefix/", SecretRef: "TEST_R2", SignTTL: "20m", Domain: "https://download.example.com"}
	driver, err := newS3("r2", cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	signed, err := driver.PresignGetURL(ctx, "release/test file.zip", "test file.zip", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	location, err := url.Parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	q := location.Query()
	if location.Host != "download.example.com" || location.EscapedPath() != "/shiphub-assets/prefix/release/test%20file.zip" ||
		q.Get("X-Amz-SignedHeaders") != "host" || q.Get("X-Amz-Expires") != "1200" ||
		q.Get("response-content-disposition") != Disposition("test file.zip") {
		t.Fatal("R2 delivery URL lost the signed path, TTL, or file name")
	}
	// Verify the signature after restoring the origin, just as the Worker does.
	timestamp, err := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	if err != nil {
		t.Fatal(err)
	}
	origin, err := url.Parse(cfg.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	location.Host = origin.Host
	signature := q.Get("X-Amz-Signature")
	q.Del("X-Amz-Signature")
	location.RawQuery = q.Encode()
	request, err := http.NewRequest(http.MethodGet, location.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	credentials := aws.Credentials{AccessKeyID: "test-key", SecretAccessKey: "test-secret"}
	signer := v4.NewSigner(func(opt *v4.SignerOptions) { opt.DisableURIPathEscaping = true })
	want, _, err := signer.PresignHTTP(ctx, credentials, request, "UNSIGNED-PAYLOAD", "s3", "auto", timestamp)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := url.Parse(want)
	if err != nil {
		t.Fatal(err)
	}
	if signature == "" || signature != expected.Query().Get("X-Amz-Signature") {
		t.Fatal("R2 download signature does not validate against the API origin")
	}
}

func TestRouting(t *testing.T) {
	cfg := config.Default(5120)
	cfg.StorageProviders["r2"] = config.Provider{Enabled: true}
	cfg.StorageProviders["oss"] = config.Provider{Enabled: true}
	cfg.StoragePolicy.DefaultLargeStorage = "r2"
	for _, row := range []struct {
		explicit, bound string
		size            int64
		want            string
	}{
		{"", "", 20 * config.MiB, "local"},
		{"", "local", 20*config.MiB + 1, "r2"},
		{"", "oss", 40 * config.MiB, "oss"},
		{"oss", "local", 40 * config.MiB, "oss"},
		{"local", "oss", 20*config.MiB + 1, "r2"},
	} {
		if got, err := Resolve(&cfg, row.explicit, config.App{Storage: row.bound}, row.size); err != nil || got != row.want {
			t.Fatalf("%+v: %q %v", row, got, err)
		}
	}
	if _, err := Resolve(&cfg, "bogus", config.App{}, 0); err == nil {
		t.Fatal("accepted unknown explicit storage")
	}
}

func TestLocalPurgeProtectsMedia(t *testing.T) {
	local, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, key := range []string{"releases/app/latest.zip", "store/shared/font/sample.zip", "media/app/cover.webp"} {
		if err := local.PutObject(ctx, key, strings.NewReader("one"), 3, ""); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := local.Purge(ctx, 8, false, func(key string) bool { return strings.HasPrefix(key, "store/") })
	if err != nil || removed != 1 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if _, total, err := local.Entries(); err != nil || total != 6 {
		t.Fatalf("total %d, %v", total, err)
	}
	if err := local.PutObject(ctx, "../secret", strings.NewReader("one"), 3, ""); err == nil {
		t.Fatal("accepted traversal")
	}
}

func TestCDNAuthSigningAndRangeProbe(t *testing.T) {
	t.Setenv("TEST_CN_ACCESS_KEY_ID", "ak")
	t.Setenv("TEST_CN_ACCESS_KEY_SECRET", "sk")
	t.Setenv("TEST_CN_CDN_AUTH_KEY", "super-secret-cdn-key")

	verifyTypeA := func(uri, token, secret string) bool {
		parts := strings.Split(token, "-")
		if len(parts) != 4 {
			return false
		}
		exp, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || exp < time.Now().Unix() {
			return false
		}
		raw := fmt.Sprintf("%s-%s-%s-%s-%s", uri, parts[0], parts[1], parts[2], secret)
		sum := md5.Sum([]byte(raw))
		return hex.EncodeToString(sum[:]) == parts[3]
	}

	var mu sync.Mutex
	objects := map[string][]byte{}
	allowRange := true
	enforceAuth := true

	cdnServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		data, ok := objects[r.URL.Path]
		rangeOn, authOn := allowRange, enforceAuth
		mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		if authOn {
			sig := r.URL.Query().Get("sign")
			if !verifyTypeA(r.URL.EscapedPath(), sig, "super-secret-cdn-key") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		if rng := r.Header.Get("Range"); rng != "" && rangeOn {
			if rng == "bytes=0-6" && len(data) >= 7 {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-6/%d", len(data)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[:7])
				return
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}))
	defer cdnServer.Close()

	cosOrigin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if multipartProbeRequest(w, r) {
			return
		}
		// Virtual-hosted or path-style: strip leading /shiphub-cn if present.
		keyPath := strings.TrimPrefix(r.URL.Path, "/shiphub-cn")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			objects[keyPath] = body
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			delete(objects, keyPath)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer cosOrigin.Close()

	cfg := config.Provider{
		Type:        "tencent-cos",
		Enabled:     true,
		Endpoint:    cosOrigin.URL,
		Region:      "ap-guangzhou",
		Bucket:      "shiphub-cn",
		Prefix:      "shiphub/",
		Domain:      cdnServer.URL,
		CDNAuthMode: "tencent-type-a",
		SecretRef:   "TEST_CN",
		SignTTL:     "10m",
	}
	driver, err := newS3("cos-cn", cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Verify signed URL omits /<bucket>/ prefix and passes Type A verification.
	ctx := context.Background()
	signed, err := driver.PresignGetURL(ctx, "releases/app/my installer.exe", "my installer.exe", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.EscapedPath() != "/shiphub/releases/app/my%20installer.exe" {
		t.Fatalf("unexpected CDN path (must not include bucket): %s", parsed.EscapedPath())
	}
	if !verifyTypeA(parsed.EscapedPath(), parsed.Query().Get("sign"), "super-secret-cdn-key") {
		t.Fatalf("invalid Type A signature in %s", signed)
	}

	// 2. Full HealthCheck passes when Range 206 and unsigned-reject are active.
	if _, err := driver.HealthCheck(ctx); err != nil {
		t.Fatalf("expected CDN probe to pass, got: %v", err)
	}

	// 3. HealthCheck fails when CDN does not support Range (206).
	mu.Lock()
	allowRange = false
	mu.Unlock()
	if _, err := driver.HealthCheck(ctx); err == nil || !strings.Contains(err.Error(), "Range") {
		t.Fatalf("expected Range probe failure, got: %v", err)
	}

	// 4. HealthCheck warns when unsigned URL is mistakenly accessible (HTTP 200).
	mu.Lock()
	allowRange = true
	enforceAuth = false
	mu.Unlock()
	if _, err := driver.HealthCheck(ctx); err == nil || !strings.Contains(err.Error(), "security warning") {
		t.Fatalf("expected unsigned security warning, got: %v", err)
	}
}

func TestFingerprintIgnoresCDNMode(t *testing.T) {
	base := config.Provider{
		Type:     "aliyun-oss",
		Endpoint: "https://oss-cn-shenzhen.aliyuncs.com",
		Region:   "cn-shenzhen",
		Bucket:   "shiphub-cn",
		Prefix:   "shiphub/",
	}
	withCDN := base
	withCDN.Domain = "https://dl.example.com"
	withCDN.CDNAuthMode = "aliyun-type-a"
	withCDN.CDNAuthParam = "auth_key"
	if Fingerprint(base) != Fingerprint(withCDN) {
		t.Fatal("changing CDN settings should not change storage fingerprint")
	}
}
