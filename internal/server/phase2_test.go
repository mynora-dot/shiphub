package server

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"shiphub/internal/config"
	"shiphub/internal/store"
)

func TestStoreGitSyncVisibilityAndDownload(t *testing.T) {
	pkg := []byte("package content")
	sum := fmt.Sprintf("%x", sha256.Sum256(pkg))
	icon, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	var removed atomic.Bool
	var manifestRequests atomic.Int64
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pieces := strings.Split(strings.TrimPrefix(r.URL.Path, "/repos/testowner/"), "/")
		repo := pieces[0]
		shared := repo == "assets-shared"
		owner, scope, id := "music-hub", "app_exclusive", "music-night"
		if shared {
			owner, scope, id = "shared", "shared", "shared-night"
		}
		dir := owner + "/theme/" + id
		switch strings.Join(pieces[1:], "/") {
		case "commits/main":
			fmt.Fprint(w, `{"sha":"head","commit":{"tree":{"sha":"root"},"committer":{"date":"2026-12-07T23:00:00Z"}}}`)
		case "git/trees/root":
			if !shared && removed.Load() {
				fmt.Fprint(w, `{"tree":[]}`)
				return
			}
			fmt.Fprintf(w, `{"tree":[{"path":%q,"type":"blob","sha":"manifest"},
				{"path":%q,"type":"blob","sha":"package","size":%d},
				{"path":%q,"type":"blob","sha":"cover","size":%d}]}`,
				dir+"/manifest.json", dir+"/package.zip", len(pkg), dir+"/media/cover.webp", len(icon))
		case "git/blobs/manifest":
			manifestRequests.Add(1)
			app := owner
			if shared {
				app = "*"
			}
			fmt.Fprintf(w, `{"schema_version":1,"scope":%q,"app_id":%q,"id":%q,"category":"theme","name":%q,
				"version":"1.0.0","tags":["dark"],"platforms":["android"],"compatibility":{"min_app_version":"1.2.0"},
				"preview":{"icon_url":"media/cover.webp"},"artifact":{"file":"package.zip","size_bytes":%d,"sha256":%q},
				"payload":{"mode":"dark","accent_color":"#123456","entry_file":"theme.json","supports_glass":true}}`,
				scope, app, id, id, len(pkg), sum)
		case "git/blobs/package":
			w.Write(pkg)
		case "git/blobs/cover":
			w.Write(icon)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	app, srv := testRuntime(t, gh.URL)
	if err := app.Config.Edit(func(c *config.Config) error {
		c.SharedAssetsRepo = config.Repository{Enabled: true, Repo: "testowner/assets-shared", Branch: "main"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rest(t, srv, "POST", "/admin/api/apps", `{"id":"music-hub","name":"Music","repo":"testowner/music",
		"assets_repo":"testowner/assets-music","assets_branch":"main","modules":{"store":true}}`, 201, true, nil)
	rest(t, srv, "POST", "/admin/api/apps", `{"id":"other-app","name":"Other","repo":"testowner/other","modules":{"store":true}}`, 201, true, nil)
	waitFor(t, func() bool {
		var n int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM store_assets WHERE status='active'`).Scan(&n) == nil && n == 2
	})
	for _, test := range []struct {
		query, app string
		total      int
	}{
		{"?app_version=1.2.0&tag=dark&sort=name_asc", "music-hub", 2},
		{"?include_shared=false", "music-hub", 1},
		{"?app_version=1.1.0", "music-hub", 0},
		{"?platform=ios", "music-hub", 0},
		{"?category=theme&page_size=1", "other-app", 1},
	} {
		result, _ := rest(t, srv, "GET", "/api/v1/apps/"+test.app+"/assets"+test.query, "", 200, false, nil)
		var page store.Page
		if err := json.Unmarshal(result.Data, &page); err != nil || page.Total != test.total {
			t.Fatalf("%+v: %s (%v)", test, result.Data, err)
		}
	}
	rest(t, srv, "GET", "/api/v1/apps/other-app/assets/theme/music-night", "", 404, false, nil)
	result, _ := rest(t, srv, "GET", "/api/v1/apps/other-app/assets/theme/shared-night", "", 200, false, nil)
	var detail store.Detail
	if err := json.Unmarshal(result.Data, &detail); err != nil || detail.SHA256 != sum || detail.Manifest.Scope != "shared" {
		t.Fatalf("invalid detail: %s", result.Data)
	}
	for path, body := range map[string][]byte{detail.URL: pkg, detail.Manifest.Preview.IconURL: icon} {
		response, err := srv.Client().Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != 200 || !bytes.Equal(got, body) {
			t.Fatalf("wrong asset response: HTTP %d", response.StatusCode)
		}
	}
	rest(t, srv, "GET", "/admin/api/store/assets?scope=shared&app_version=1.2.0&q=night", "", 200, true, nil)
	rest(t, srv, "POST", "/admin/api/sync/music-hub", `{"job_type":"store_assets"}`, 202, true, nil)
	waitFor(t, func() bool {
		var n int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM sync_jobs WHERE status='success' AND trigger_source='manual'`).Scan(&n) == nil && n == 1
	})
	if n := manifestRequests.Load(); n != 2 {
		t.Fatalf("unchanged manifest was fetched again: %d", n)
	}
	removed.Store(true)
	rest(t, srv, "POST", "/admin/api/sync/music-hub", `{"job_type":"store_assets"}`, 202, true, nil)
	waitFor(t, func() bool {
		var n int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM store_assets WHERE status='archived'`).Scan(&n) == nil && n == 1
	})
	rest(t, srv, "GET", "/api/v1/apps/music-hub/assets/theme/music-night", "", 404, false, nil)
}

func TestDesktopUpdateRoutes(t *testing.T) {
	pkg := []byte("signed installer mock")
	var digest = fmt.Sprintf("%x", sha256.Sum256(pkg))
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/testowner/desktop/releases":
			fmt.Fprintf(w, `[{"id":1,"tag_name":"v1.2.0","body":"release notes","assets":[
				{"id":2,"name":"desktop-x64.exe","size":%d,"digest":"sha256:%s"},
				{"id":3,"name":"desktop-macos-universal.zip","size":%d,"digest":"sha256:%s"},
				{"id":4,"name":"desktop-macos-universal.zip.sig","size":12},
				{"id":5,"name":"desktop-x64.exe.sig","size":12}]}]`, len(pkg), digest, len(pkg), digest)
		case "/repos/testowner/desktop/releases/assets/2", "/repos/testowner/desktop/releases/assets/3":
			w.Write(pkg)
		case "/repos/testowner/desktop/releases/assets/4", "/repos/testowner/desktop/releases/assets/5":
			fmt.Fprint(w, "signature-mock")
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	app, srv := testRuntime(t, gh.URL)
	rest(t, srv, "POST", "/admin/api/apps", `{"id":"desktop","name":"Desktop","repo":"testowner/desktop",
		"updater_adapters":{"tauri":true,"electron":true,"sparkle":true},"modules":{"updates":true}}`, 201, true, nil)
	waitFor(t, func() bool {
		var n int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM release_assets WHERE length(sha512)>0`).Scan(&n) == nil && n == 2
	})
	for _, check := range []struct {
		path, content, marker string
		status                int
	}{
		{"tauri/windows/x86_64/1.0.0", "application/json", `"signature":"signature-mock"`, 200},
		{"tauri/windows/x86_64/1.2.0", "", "", 204},
		{"electron/stable/latest.yml", "application/yaml", base64.StdEncoding.EncodeToString(sha512.New().Sum(nil)), 200},
		{"electron/stable/latest-mac.yml", "application/yaml", "releaseDate:", 200},
		{"sparkle/appcast.xml", "application/rss+xml", `sparkle:edSignature="signature-mock"`, 200},
	} {
		s512 := sha512.Sum512(pkg)
		if check.path == "electron/stable/latest.yml" {
			check.marker = base64.StdEncoding.EncodeToString(s512[:])
		}
		resp, err := srv.Client().Get(srv.URL + "/api/v1/apps/desktop/updates/" + check.path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != check.status || !strings.HasPrefix(resp.Header.Get("Content-Type"), check.content) ||
			!strings.Contains(string(body), check.marker) || check.status == 200 && !strings.Contains(string(body), "/api/v1/dl/") ||
			check.status == 204 && len(body) != 0 {
			t.Errorf("%s HTTP %d: %s", check.path, resp.StatusCode, body)
		}
	}
}
