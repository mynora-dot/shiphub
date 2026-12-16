package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"shiphub/internal/config"
	"shiphub/internal/github"
	"shiphub/internal/token"
	"shiphub/internal/update"
)

const adminKey = "test-admin-key"
const mcpToken = "test-readonly-key"
const webhookKey = "test-webhook-key"
const testHMAC = "test hmac key long enough for integrity"

func testSigner(clock func() time.Time) *token.Signer { return token.New([]byte(testHMAC), clock) }

func testRuntime(t *testing.T, gh string) (*Runtime, *httptest.Server) {
	t.Helper()
	client, err := github.New(gh, "test-private-github-token")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	app, err := Open(context.Background(), config.Env{
		AdminKey: adminKey, MCPToken: mcpToken, WebhookSecret: webhookKey, HMACSecret: []byte(testHMAC), BackupPassphrase: backupSecret,
		DataDir: filepath.Join(root, "data"), ConfigPath: filepath.Join(root, "apps.yaml"), SyncInterval: time.Hour,
		Dev: true, LocalCacheMaxMB: 128,
	}, logger, client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	srv := httptest.NewServer(app.Handler)
	t.Cleanup(srv.Close)
	return app, srv
}

type wire struct {
	Code      int             `json:"code"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data"`
	RequestID string          `json:"request_id"`
}

func rest(t *testing.T, srv *httptest.Server, method, path, body string, status int, admin bool, headers map[string]string) (wire, http.Header) {
	t.Helper()
	request, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if admin {
		request.Header.Set("X-Admin-Key", adminKey)
	}
	for k, v := range headers {
		request.Header.Set(k, v)
	}
	response, err := srv.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	if response.StatusCode != status {
		t.Fatalf("%s %s: got HTTP %d, want %d: %s", method, path, response.StatusCode, status, raw)
	}
	var result wire
	if status == 304 || status == 204 {
		if len(raw) != 0 {
			t.Fatalf("unexpected response body: %q", raw)
		}
		return result, response.Header
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.RequestID == "" || len(result.Data) == 0 ||
		result.RequestID != response.Header.Get("X-Request-ID") || status < 400 && result.Code != 0 || status >= 400 && result.Code == 0 {
		t.Fatalf("invalid API envelope: %s (%v)", raw, err)
	}
	return result, response.Header
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not become true")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func hook(t *testing.T, srv *httptest.Server, event, body string, status int) wire {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(webhookKey))
	mac.Write([]byte(body))
	response, _ := rest(t, srv, "POST", "/api/v1/webhooks/github", body, status, false, map[string]string{
		"X-GitHub-Event": event, "X-Hub-Signature-256": "sha256=" + hex.EncodeToString(mac.Sum(nil)),
	})
	return response
}

func TestWebhookSyncOSSAndLocalRange(t *testing.T) {
	artifact := bytes.Repeat([]byte("private release payload\n"), 4096)
	sum := fmt.Sprintf("%x", sha256.Sum256(artifact))
	var pulls atomic.Int64
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-private-github-token" {
			http.Error(w, "no authorization", 401)
			return
		}
		switch r.URL.Path {
		case "/repos/testowner/application/releases":
			fmt.Fprint(w, `[]`)
		case "/repos/testowner/application/releases/70":
			fmt.Fprintf(w, `{"id":70,"tag_name":"v1.2.0","published_at":"2026-12-09T10:00:00Z","assets":[
				{"id":99,"name":"application-universal.apk","size":%d,"content_type":"application/octet-stream"},
				{"id":100,"name":"SHA256SUMS.txt","size":100}]}`, len(artifact))
		case "/repos/testowner/application/releases/assets/100":
			fmt.Fprintf(w, "%s  application-universal.apk\n", sum)
		case "/repos/testowner/application/releases/assets/99":
			pulls.Add(1)
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Error("invalid asset accept header")
			}
			time.Sleep(100 * time.Millisecond)
			w.Write(artifact)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	var mu sync.Mutex
	objects := make(map[string][]byte)
	oss := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPost:
			if r.URL.Query().Has("uploads") {
				fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>probe</UploadId></InitiateMultipartUploadResult>`)
			} else if r.URL.Query().Get("uploadId") == "probe" {
				fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>done</ETag></CompleteMultipartUploadResult>`)
			} else {
				http.NotFound(w, r)
			}
		case http.MethodPut:
			if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
				t.Error("upload lacked S3 signature")
			}
			objects[r.URL.Path], _ = io.ReadAll(r.Body)
			w.Header().Set("ETag", `"test-part"`)
		case http.MethodGet:
			if r.URL.Query().Get("X-Amz-Signature") == "" {
				t.Error("download lacked S3 signature")
			}
			if body, ok := objects[r.URL.Path]; ok {
				http.ServeContent(w, r, "app.apk", time.Time{}, bytes.NewReader(body))
			} else {
				http.NotFound(w, r)
			}
		case http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(204)
		}
	}))
	defer oss.Close()
	app, srv := testRuntime(t, gh.URL)
	t.Setenv("TEST_R2_ACCESS_KEY_ID", "testid")
	t.Setenv("TEST_R2_ACCESS_KEY_SECRET", "testsecret")
	provider := fmt.Sprintf(`{"id":"r2","type":"cloudflare-r2","enabled":true,"endpoint":%q,"region":"auto","bucket":"test-bucket","prefix":"shiphub","sign_ttl":"20m","secret_ref":"TEST_R2"}`, oss.URL)
	rest(t, srv, "POST", "/admin/api/storage/providers", provider, 200, true, nil)
	probe, _ := rest(t, srv, "POST", "/admin/api/storage/providers/r2/test", "", 200, true, nil)
	if !strings.Contains(string(probe.Data), `"ok":true`) {
		t.Fatal(string(probe.Data))
	}
	for id, storage := range map[string]string{"remote-app": "r2", "local-app": "local"} {
		body := fmt.Sprintf(`{"id":%q,"name":"Test","repo":"testowner/application","private":true,"platforms":["android"],"storage":%q,"modules":{"updates":true}}`, id, storage)
		rest(t, srv, "POST", "/admin/api/apps", body, 201, true, nil)
	}
	waitFor(t, func() bool {
		var n int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM sync_jobs WHERE status='success' AND trigger_source='config_add'`).Scan(&n) == nil && n == 2
	})
	event := `{"action":"published","repository":{"full_name":"testowner/application","default_branch":"main"},"release":{"id":70}}`
	rest(t, srv, "POST", "/api/v1/webhooks/github", event, 403, false, nil)
	hook(t, srv, "release", event, 202)
	duplicate := hook(t, srv, "release", event, 202)
	if string(duplicate.Data) != `{"job_ids":[]}` {
		t.Fatalf("duplicate was enqueued: %s", duplicate.Data)
	}
	waitFor(t, func() bool {
		var n int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM sync_jobs WHERE status='success' AND trigger_source='webhook'`).Scan(&n) == nil && n == 2
	})
	latest := func(id string) update.Result {
		t.Helper()
		response, _ := rest(t, srv, "GET", "/api/v1/apps/"+id+"/updates/latest?platform=android&arch=x64&current_version=1.1.0", "", 200, false, nil)
		var result update.Result
		if err := json.Unmarshal(response.Data, &result); err != nil || !result.HasUpdate || result.Asset == nil || result.Asset.SHA256 != sum {
			t.Fatalf("invalid latest result: %s", response.Data)
		}
		return result
	}
	redirectClient := *srv.Client()
	redirectClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	remote := latest("remote-app")
	response, err := redirectClient.Get(srv.URL + remote.Asset.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	location, err := response.Location()
	if err != nil || response.StatusCode != 302 || location.Query().Get("X-Amz-Expires") != "1200" ||
		!strings.HasPrefix(location.Path, "/test-bucket/shiphub/releases/remote-app/") {
		t.Fatalf("wrong OSS redirect: %v, %v, %d", location, err, response.StatusCode)
	}
	response, err = oss.Client().Get(location.String())
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !bytes.Equal(got, artifact) {
		t.Fatal("OSS bytes mismatch")
	}
	local := latest("local-app")
	// The first requests after eviction share one fetch and only receive
	// verified bytes. A same-size damaged cache must also trigger a refill.
	cache, err := app.api.Storage.Local(app.Config.Get())
	if err != nil {
		t.Fatal(err)
	}
	var key string
	if err := app.DB.Read.QueryRow(`SELECT object_key FROM release_assets WHERE app_id='local-app'`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if err := cache.PutObject(context.Background(), key, bytes.NewReader(make([]byte, len(artifact))), int64(len(artifact)), ""); err != nil {
		t.Fatal(err)
	}
	const clients = 5
	var wg sync.WaitGroup
	for range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			response, err := srv.Client().Get(srv.URL + local.Asset.URL)
			if err != nil {
				t.Error(err)
				return
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.StatusCode != 200 || !bytes.Equal(body, artifact) {
				t.Errorf("cold download HTTP %d length %d: %v", response.StatusCode, len(body), err)
			}
		}()
	}
	wg.Wait()
	if pulls.Load() != 3 {
		t.Fatalf("expected two sync pulls and one merged repair, got %d", pulls.Load())
	}
	req, _ := http.NewRequest("GET", srv.URL+local.Asset.URL, nil)
	req.Header.Set("Range", "bytes=5-25")
	response, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	partial, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 206 || !bytes.Equal(partial, artifact[5:26]) || response.Header.Get("ETag") != `"`+sum+`"` {
		t.Fatalf("wrong ranged response HTTP %d: %q", response.StatusCode, partial)
	}
	rejected, headers := rest(t, srv, "GET", local.Asset.URL, "", 416, false, map[string]string{
		"Range": fmt.Sprintf("bytes=%d-", len(artifact)),
	})
	if rejected.Code != 40001 || headers.Get("Content-Range") != fmt.Sprintf("bytes */%d", len(artifact)) {
		t.Fatalf("invalid range response: %+v, %s", rejected, headers.Get("Content-Range"))
	}
	rest(t, srv, "GET", "/api/v1/dl/invalid", "", 403, false, nil)
	hook(t, srv, "release", strings.Replace(event, "published", "deleted", 1), 202)
	waitFor(t, func() bool {
		var n int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM releases WHERE status='yanked'`).Scan(&n) == nil && n == 2
	})
	rest(t, srv, "GET", local.Asset.URL, "", 404, false, nil)
}

func TestMCPAndDocsSync(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/testowner/standards":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/repos/testowner/standards/commits/main":
			fmt.Fprint(w, `{"sha":"commit1","commit":{"tree":{"sha":"root"},"committer":{"date":"2026-12-07T23:00:00Z"}}}`)
		case "/repos/testowner/standards/git/trees/root":
			fmt.Fprint(w, `{"tree":[{"path":"docs/plan.md","type":"blob","sha":"blob1"},{"path":"other.md","type":"blob","sha":"skip"}]}`)
		case "/repos/testowner/standards/git/blobs/blob1":
			fmt.Fprint(w, "---\ntitle: ShipHub 计划\ntags: [OSS]\n---\n# Heading\n统一文档索引与 artifact cache\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	app, srv := testRuntime(t, gh.URL)
	if err := app.Config.Edit(func(c *config.Config) error {
		c.GlobalDocs = config.Repository{Enabled: true, Repo: "testowner/standards", DocPaths: []string{"docs/"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		var count int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM docs_files`).Scan(&count) == nil && count == 1
	})
	response, _ := rest(t, srv, "GET", "/admin/api/docs/search?q="+url.QueryEscape("文档")+"&project_id=global", "", 200, true, nil)
	if !strings.Contains(string(response.Data), `\u003cmark\u003e文档`) {
		t.Fatalf("short query failed: %s", response.Data)
	}
	call := func(path, auth, body string, status int) string {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", "application/json")
		response, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		reply, _ := io.ReadAll(response.Body)
		if response.StatusCode != status {
			t.Fatalf("MCP HTTP=%d: %s", response.StatusCode, reply)
		}
		return string(reply)
	}
	bearer := "Bearer " + mcpToken
	call("/mcp", "Bearer wrong", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, 401)
	init := call("/mcp", bearer, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`, 200)
	if !strings.Contains(init, "2025-03-26") {
		t.Fatal(init)
	}
	call("/mcp", bearer, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202)
	list := call("/mcp", bearer, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, 200)
	toolCases := map[string][2]string{
		"list_projects":        {`{}`, `doc_count`},
		"get_project_overview": {`{"project_id":"global"}`, `docs/plan.md`},
		"search_docs":          {`{"query":"文档索引"}`, `docs/plan.md`},
		"read_doc":             {`{"project_id":"global","path":"docs/plan.md","start_line":6,"end_line":6}`, `commit1`},
	}
	toolRequest := func(id int, name, args string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
	}
	for name, data := range toolCases {
		result := call("/mcp", bearer, toolRequest(3, name, data[0]), 200)
		if !strings.Contains(list, name) || !strings.Contains(result, data[1]) || !strings.Contains(result, `"isError":false`) {
			t.Fatalf("tool %s: %s", name, result)
		}
	}
	unauthorized, err := srv.Client().Get(srv.URL + "/mcp/sse")
	if err != nil {
		t.Fatal(err)
	}
	unauthorized.Body.Close()
	if unauthorized.StatusCode != http.StatusUnauthorized {
		t.Fatalf("SSE without a bearer token: HTTP %d", unauthorized.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/mcp/sse", nil)
	request.Header.Set("Authorization", bearer)
	stream, err := srv.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	scan := bufio.NewScanner(stream.Body)
	var endpoint string
	for scan.Scan() {
		if value, ok := strings.CutPrefix(scan.Text(), "data: /mcp/messages?"); ok {
			endpoint = "/mcp/messages?" + value
			break
		}
	}
	if endpoint == "" {
		t.Fatalf("missing SSE endpoint: %v", scan.Err())
	}
	readEvent := func(id int) string {
		t.Helper()
		for scan.Scan() {
			data, ok := strings.CutPrefix(scan.Text(), "data: ")
			if !ok {
				continue
			}
			var reply struct {
				Protocol string `json:"jsonrpc"`
				ID       int    `json:"id"`
			}
			if json.Unmarshal([]byte(data), &reply) == nil && reply.ID == id && reply.Protocol == "2.0" {
				return data
			}
		}
		t.Fatalf("missing SSE response for request %d: %v", id, scan.Err())
		return ""
	}
	initialize := `{"jsonrpc":"2.0","id":10,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`
	call(endpoint, "Bearer wrong", initialize, 401)
	call(endpoint, bearer, initialize, 202)
	if reply := readEvent(10); !strings.Contains(reply, `"protocolVersion":"2024-11-05"`) {
		t.Fatalf("SSE initialization: %s", reply)
	}
	call(endpoint, bearer, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202)
	call(endpoint, bearer, `{"jsonrpc":"2.0","id":11,"method":"tools/list"}`, 202)
	sseTools := readEvent(11)
	id := 12
	for name, data := range toolCases {
		call(endpoint, bearer, toolRequest(id, name, data[0]), 202)
		reply := readEvent(id)
		if !strings.Contains(sseTools, name) || !strings.Contains(reply, data[1]) || !strings.Contains(reply, `"isError":false`) {
			t.Fatalf("SSE tool %s: %s", name, reply)
		}
		id++
	}
}
