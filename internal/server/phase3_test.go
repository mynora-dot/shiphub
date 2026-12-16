package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"shiphub/internal/backup"
	"shiphub/internal/db"
	"shiphub/internal/remoteconfig"
)

const backupSecret = "a test passphrase for encrypted snapshots"

func TestRemoteConfigurationBetaCrashAndRestore(t *testing.T) {
	artifact := "test artifact"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(artifact)))
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/repos/testowner/phone/releases/assets/") {
			fmt.Fprint(w, artifact)
			return
		}
		if r.URL.Path != "/repos/testowner/phone/releases" {
			http.NotFound(w, r)
			return
		}
		asset := func(id int) string {
			return fmt.Sprintf(`{"id":%d,"name":"phone-universal.apk","size":%d,"digest":"sha256:%s"}`, id, len(artifact), sum)
		}
		// Published dates intentionally disagree with version precedence.
		fmt.Fprintf(w, `[{"id":1,"tag_name":"v1.1.0","published_at":"2026-12-03T21:00:00Z","assets":[%s]},
			{"id":2,"tag_name":"v1.2.0","published_at":"2026-12-02T21:00:00Z","assets":[%s]},
			{"id":3,"tag_name":"v1.3.0-beta.2","prerelease":true,"assets":[%s]},
			{"id":4,"tag_name":"v1.3.0-beta.12","prerelease":true,"assets":[%s]}]`, asset(1), asset(2), asset(3), asset(4))
	}))
	defer gh.Close()
	app, srv := testRuntime(t, gh.URL)
	const public = "/api/v1/apps/phone"
	const admin = "/admin/api/apps/phone"
	rest(t, srv, "GET", "/admin/api/auth/me", "", 401, false, nil)
	rest(t, srv, "POST", "/admin/api/apps", `{"id":"phone","name":"Phone","repo":"testowner/phone","beta_mode":"whitelist",
		"modules":{"updates":true,"remote_config":true,"crash_report":true}}`, 201, true, nil)
	waitFor(t, func() bool {
		var n int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM releases`).Scan(&n) == nil && n == 4
	})
	_, initial := rest(t, srv, "GET", public+"/config", "", 200, false, nil)
	first := initial.Get("ETag")
	if first != db.EmptyConfigETag {
		t.Fatalf("initial ETag %q", first)
	}
	rest(t, srv, "GET", public+"/config", "", 304, false, map[string]string{"If-None-Match": `"obsolete", W/` + first})
	rest(t, srv, "PUT", admin+"/config", `[]`, 400, true, nil)
	result, after := rest(t, srv, "PUT", admin+"/config", `{"maintenance":true,"banner":"hello"}`, 200, true, nil)
	var info remoteconfig.Item
	if err := json.Unmarshal(result.Data, &info); err != nil || info.Version != 2 || info.ETag == first || after.Get("ETag") != info.ETag {
		t.Fatalf("updated config: %s, %v", result.Data, err)
	}
	current, _ := rest(t, srv, "GET", public+"/config", "", 200, false, map[string]string{"If-None-Match": first})
	if string(current.Data) != `{"banner":"hello","maintenance":true}` {
		t.Fatalf("unexpected config: %s", current.Data)
	}
	rest(t, srv, "GET", admin+"/config", "", 200, true, nil)
	rest(t, srv, "GET", public+"/config", "", 304, false, map[string]string{"If-None-Match": info.ETag})

	latest := func(want string, force bool) {
		t.Helper()
		result, _ := rest(t, srv, "GET", public+"/updates/latest?platform=android&channel=beta&device_id=phone-1&current_version=1.0.0", "", 200, false, nil)
		var data struct {
			Latest string `json:"latest_version"`
			Force  bool   `json:"force_update"`
		}
		if json.Unmarshal(result.Data, &data) != nil || data.Latest != want || data.Force != force {
			t.Fatalf("wanted %s (force=%t), got %s", want, force, result.Data)
		}
	}
	latest("1.2.0", false)
	var forceID int64
	if err := app.DB.Read.QueryRow(`SELECT id FROM releases WHERE version='1.1.0'`).Scan(&forceID); err != nil {
		t.Fatal(err)
	}
	rest(t, srv, "PUT", fmt.Sprintf("%s/releases/%d", admin, forceID), `{"force_update":true}`, 200, true, nil)
	rest(t, srv, "POST", admin+"/whitelist", `{"device_id":"phone-1","note":"internal test"}`, 200, true, nil)
	latest("1.3.0-beta.12", true)
	rest(t, srv, "GET", admin+"/whitelist", "", 200, true, nil)
	rest(t, srv, "DELETE", admin+"/whitelist?device_id=phone-1", "", 200, true, nil)
	latest("1.2.0", true)
	rest(t, srv, "PUT", admin+"/min-version", `{"min_supported_version":{"android":"1.1.5"}}`, 200, true, nil)

	crash := `{"app_version":"1.2.0","platform":"android","os_version":"15","error_message":"crash","stack_trace":"sample stack"}`
	rest(t, srv, "POST", public+"/crashes", strings.Repeat("x", 33<<10), 413, false, nil)
	rest(t, srv, "POST", public+"/crashes", strings.TrimSuffix(crash, "}")+`,"user_id":7}`, 400, false, nil)
	for range 3 {
		rest(t, srv, "POST", public+"/crashes", crash, 202, false, nil)
	}
	rest(t, srv, "POST", public+"/crashes", crash, 429, false, nil)
	if _, err := app.DB.Write.Exec(`UPDATE crash_reports SET created_at = datetime('now','-31 days') WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := app.api.Crashes.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	reports, _ := rest(t, srv, "GET", "/admin/api/crashes?app_id=phone", "", 200, true, nil)
	if !strings.Contains(string(reports.Data), `"total":2`) {
		t.Fatalf("crash retention failed: %s", reports.Data)
	}

	saved, _ := rest(t, srv, "POST", "/admin/api/system/backup", "", 201, true, nil)
	var snapshot backup.Result
	if json.Unmarshal(saved.Data, &snapshot) != nil || snapshot.Filename == "" || snapshot.Size == 0 {
		t.Fatalf("bad backup response: %s", saved.Data)
	}
	source := filepath.Join(app.api.Backup.Directory, snapshot.Filename)
	restored := t.TempDir()
	target := filepath.Join(restored, "backup.tar.gz")
	if err := backup.DecryptFile(source, target, backupSecret); err != nil {
		t.Fatal(err)
	}
	unpack(t, target, restored)
	copy, err := db.Open(context.Background(), filepath.Join(restored, "shiphub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	item, err := (remoteconfig.Service{DB: copy}).Get(context.Background(), "phone")
	if err != nil || !bytes.Equal(item.Data, current.Data) || item.Version != 2 {
		t.Fatalf("restored config: %+v, %v", item, err)
	}
}

func unpack(t *testing.T, file, dir string) {
	t.Helper()
	archive, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	reader, err := gzip.NewReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	files := tar.NewReader(reader)
	yaml := false
	for {
		header, err := files.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch header.Name {
		case "apps.yaml":
			payload, _ := io.ReadAll(files)
			yaml = strings.Contains(string(payload), "id: phone")
		case "shiphub.db":
			payload, _ := io.ReadAll(files)
			if err := os.WriteFile(filepath.Join(dir, header.Name), payload, 0600); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("unexpected backup item %q", header.Name)
		}
	}
	if !yaml {
		t.Fatal("backup lacks current apps.yaml")
	}
}

func TestFrozenAdminRoutesAndSession(t *testing.T) {
	_, srv := testRuntime(t, "http://127.0.0.1:1")
	for _, row := range strings.Split(`POST /auth/logout
GET /auth/me
GET /dashboard
GET /apps
POST /apps
PUT /apps/test
DELETE /apps/test
GET /apps/test/releases
PUT /apps/test/releases/1
PUT /apps/test/min-version
GET /store/assets
GET /storage
POST /storage/policy
POST /storage/providers
POST /storage/providers/local/test
POST /storage/local/purge
GET /apps/test/config
PUT /apps/test/config
GET /apps/test/whitelist
POST /apps/test/whitelist
DELETE /apps/test/whitelist
GET /crashes
GET /docs/projects
GET /docs/search
GET /docs/content
POST /sync/all
GET /sync/jobs
GET /system/config-yaml
POST /system/backup`, "\n") {
		method, path, _ := strings.Cut(row, " ")
		rest(t, srv, method, "/admin/api"+path, "", 401, false, nil)
	}
	_, hdr := rest(t, srv, "POST", "/admin/api/auth/login", `{"admin_key":"`+adminKey+`"}`, 200, false, nil)
	cookie := hdr.Get("Set-Cookie")
	if !strings.HasPrefix(cookie, "shiphub_session=") || !strings.Contains(cookie, "HttpOnly") ||
		!strings.Contains(cookie, "SameSite=Strict") {
		t.Fatalf("unexpected cookie: %s", cookie)
	}
	pair, _, _ := strings.Cut(cookie, ";")
	headers := map[string]string{"Cookie": pair}
	rest(t, srv, "GET", "/admin/api/auth/me", "", 200, false, headers)
	rest(t, srv, "POST", "/admin/api/auth/logout", "", 200, false, headers)
	rest(t, srv, "GET", "/admin/api/auth/me", "", 401, false, headers)
}

func TestExpiredTokenHTTP(t *testing.T) {
	_, srv := testRuntime(t, "http://127.0.0.1:1")
	old := time.Now().Add(-time.Hour)
	signed, _ := testSigner(func() time.Time { return old }).Issue("release", 1, "")
	body, _ := rest(t, srv, "GET", "/api/v1/dl/"+signed, "", 410, false, nil)
	if body.Code != 41001 {
		t.Fatalf("got business code %d", body.Code)
	}
}
