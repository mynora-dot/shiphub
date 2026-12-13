package storage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"shiphub/internal/config"
)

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
	driver, err := newAliOSS("oss", cfg, nil)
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
	if probeMethods != "PUT,GET,DELETE" || residue != "" {
		t.Fatalf("probe methods %s, object after cleanup %q", probeMethods, residue)
	}

	cfg.Domain = "https://download.example.com"
	driver, err = newAliOSS("oss", cfg, nil)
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
	driver, err := newS3("r2", cfg, nil)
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
