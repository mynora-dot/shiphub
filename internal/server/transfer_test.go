package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"shiphub/internal/update"
)

func TestReleaseAvailabilityAndVerifiedRecovery(t *testing.T) {
	const old, next = "original installer", "new installer"
	var phase, pulls atomic.Int32
	tail := make(chan struct{})
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state := phase.Load()
		switch r.URL.Path {
		case "/repos/test/app/releases":
			fmt.Fprintf(w, `[{"id":1,"tag_name":"v1.0.0","assets":[{"id":1,"name":"app-x64.exe","size":%d,"digest":"sha256:%x"},{"id":2,"name":"app-x64.exe.sig","size":6}]}`, len(old), sha256.Sum256([]byte(old)))
			if state > 0 {
				fmt.Fprintf(w, `,{"id":2,"tag_name":"v2.0.0","assets":[{"id":3,"name":"app-x64.exe","size":%d,"digest":"sha256:%x"}]}`, len(next), sha256.Sum256([]byte(next)))
			}
			fmt.Fprint(w, "]")
		case "/repos/test/app/releases/assets/1":
			fmt.Fprint(w, old)
		case "/repos/test/app/releases/assets/2":
			if state == 1 {
				w.WriteHeader(404)
				return
			}
			fmt.Fprint(w, "signed")
		case "/repos/test/app/releases/assets/3":
			n := pulls.Add(1)
			switch {
			case state == 1 || state == 3:
				w.WriteHeader(404)
			case state == 2 && n == 1:
				w.Header().Set("Content-Length", fmt.Sprint(len(next)))
				fmt.Fprint(w, next[:3])
			case state == 4:
				fmt.Fprint(w, strings.Repeat("x", len(next)))
			case state == 5:
				fmt.Fprint(w, next[:3])
				w.(http.Flusher).Flush()
				select {
				case <-tail:
				case <-time.After(5 * time.Second):
				}
				fmt.Fprint(w, next[3:])
			default:
				fmt.Fprint(w, next)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	rt, srv := testRuntime(t, gh.URL)
	rest(t, srv, "POST", "/admin/api/apps", `{"id":"transfer","name":"Test","repo":"test/app","storage":"local","modules":{"updates":true},"updater_adapters":{"tauri":true}}`, 201, true, nil)
	waitFor(t, func() bool {
		var n int
		return rt.DB.Read.QueryRow(`SELECT count(*) FROM sync_jobs WHERE target_id='transfer' AND status='success'`).Scan(&n) == nil && n == 1
	})
	cfg := rt.Config.Get()
	app, _ := cfg.App("transfer")
	ctx := context.Background()
	latest := func(version string) *update.Asset {
		t.Helper()
		out, _ := rest(t, srv, "GET", "/api/v1/apps/transfer/updates/latest?platform=windows&arch=x64&current_version=0.1.0", "", 200, false, nil)
		var data update.Result
		if json.Unmarshal(out.Data, &data) != nil || data.Latest != version || data.Asset == nil {
			t.Fatalf("expected %s, got %q", version, data.Latest)
		}
		return data.Asset
	}
	phase.Store(1)
	if _, err := rt.updates.Sync(ctx, cfg, app, 0, ""); err == nil {
		t.Fatal("missing source was not reported")
	}
	if latest("1.0.0").Signature != "signed" {
		t.Fatal("lost previous signature")
	}
	info, _ := rest(t, srv, "GET", "/api/v1/apps/transfer/download-info", "", 200, false, nil)
	if !strings.Contains(string(info.Data), `"version":"1.0.0"`) {
		t.Fatal("download page selected unavailable version")
	}
	phase.Store(2)
	pulls.Store(0)
	if _, err := rt.updates.Sync(ctx, cfg, app, 0, ""); err != nil || pulls.Load() != 2 {
		t.Fatalf("expected retry after truncation: %d, %v", pulls.Load(), err)
	}
	url := latest("2.0.0").URL
	cache, err := rt.api.Storage.Local(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var key string
	if err := rt.DB.Read.QueryRow(`SELECT object_key FROM release_assets WHERE github_asset_id=3`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if err := cache.DeleteObject(ctx, key); err != nil {
		t.Fatal(err)
	}
	phase.Store(3)
	head, err := srv.Client().Head(srv.URL + url)
	if err != nil {
		t.Fatal(err)
	}
	head.Body.Close()
	if head.StatusCode != 502 {
		t.Fatalf("missing source HEAD: %d", head.StatusCode)
	}
	latest("1.0.0")
	phase.Store(4)
	rest(t, srv, "GET", url, "", 502, false, nil)
	phase.Store(5)
	pulls.Store(0)
	_, headers := rest(t, srv, "GET", url, "", 503, false, map[string]string{"Range": "bytes=0-2"})
	if headers.Get("Retry-After") == "" {
		t.Fatal("missing retry delay")
	}
	close(tail)
	req, _ := http.NewRequest("GET", srv.URL+url, nil)
	req.Header.Set("Range", "bytes=0-2")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, e := io.ReadAll(resp.Body)
	if e != nil || resp.StatusCode != 206 || string(got) != next[:3] || pulls.Load() != 1 {
		t.Fatalf("resume HTTP %d, %d pulls: %v", resp.StatusCode, pulls.Load(), e)
	}
	latest("2.0.0")
}
