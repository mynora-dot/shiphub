package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"shiphub/internal/github"
	"shiphub/internal/update"
)

func TestLatestOnlyReleaseRetention(t *testing.T) {
	const repo = "testowner/application"
	const target = "retention-app"
	const adminApp = "/admin/api/apps/" + target
	const payload = "test release artifact"
	release := func(id int64, tag string) github.Release {
		return github.Release{ID: id, Tag: tag, Assets: []github.Asset{{ID: id + 100, Name: "app-universal.apk", Size: int64(len(payload))}}}
	}
	var published, broken, removed atomic.Bool
	var oldPulls atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + repo + "/releases":
			list := []github.Release{
				{ID: 4, Tag: "v9.0.0", Draft: true}, {ID: 5, Tag: "v8.0.0"},
				release(1, "v1.9.0"), release(2, "v2.0.0-beta.2"), release(3, "v2.0.0-beta.10"),
			}
			if published.Load() && !removed.Load() {
				list = append(list, release(6, "v1.10.0"))
			}
			_ = json.NewEncoder(w).Encode(list)
		case "/repos/" + repo + "/releases/assets/101":
			oldPulls.Add(1)
			fmt.Fprint(w, payload)
		case "/repos/" + repo + "/releases/assets/102", "/repos/" + repo + "/releases/assets/103":
			fmt.Fprint(w, payload)
		case "/repos/" + repo + "/releases/assets/106":
			if broken.Load() {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, payload)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gh.Close)
	var objectMu sync.Mutex
	objects := map[string]bool{}
	oss := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		objectMu.Lock()
		defer objectMu.Unlock()
		switch r.Method {
		case http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			objects[r.URL.Path] = true
		case http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(oss.Close)
	app, srv := testRuntime(t, gh.URL)
	t.Setenv("RETENTION_R2_ACCESS_KEY_ID", "testid")
	t.Setenv("RETENTION_R2_ACCESS_KEY_SECRET", "testsecret")
	rest(t, srv, "POST", "/admin/api/storage/providers", fmt.Sprintf(`{"id":"r2","type":"cloudflare-r2","enabled":true,
		"endpoint":%q,"region":"auto","bucket":"test-bucket","secret_ref":"RETENTION_R2"}`, oss.URL), 200, true, nil)
	rest(t, srv, "POST", "/admin/api/apps", `{"id":"retention-app","name":"Retention","repo":"testowner/application",
		"platforms":["android"],"storage":"r2","modules":{"updates":true}}`, 201, true, nil)
	waitJobs := func(trigger, kind, status string, count int) {
		t.Helper()
		waitFor(t, func() bool {
			var n int
			return app.DB.Read.QueryRow(`SELECT count(*) FROM sync_jobs WHERE target_id=? AND trigger_source=? AND job_type=? AND status=?`,
				target, trigger, kind, status).Scan(&n) == nil && n == count
		})
	}
	waitJobs("config_add", "full", "success", 1)
	latestStable := func(want string) update.Result {
		t.Helper()
		reply, _ := rest(t, srv, "GET", "/api/v1/apps/"+target+"/updates/latest?platform=android&arch=x64&current_version=1.0.0", "", 200, false, nil)
		var result update.Result
		if err := json.Unmarshal(reply.Data, &result); err != nil || result.Latest != want || result.Asset == nil {
			t.Fatalf("expected a download for %s, got %s (%v)", want, reply.Data, err)
		}
		return result
	}
	old := latestStable("1.9.0")
	var oldID int64
	var oldKey string
	if err := app.DB.Read.QueryRow(`SELECT r.id,a.object_key FROM releases r JOIN release_assets a ON a.release_id=r.id
		WHERE r.app_id=? AND r.github_release_id=1`, target).Scan(&oldID, &oldKey); err != nil {
		t.Fatal(err)
	}
	rest(t, srv, "PUT", fmt.Sprintf("%s/releases/%d", adminApp, oldID), `{"force_update":true}`, 200, true, nil)
	local, err := app.updates.Storage.Local(app.Config.Get())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := local.PutObject(ctx, oldKey, strings.NewReader(payload), int64(len(payload)), ""); err != nil {
		t.Fatal(err)
	}
	remoteExists := func() bool {
		objectMu.Lock()
		defer objectMu.Unlock()
		return objects["/test-bucket/"+oldKey]
	}

	published.Store(true)
	broken.Store(true)
	reply, _ := rest(t, srv, "PUT", adminApp, `{"keep_latest_only":true}`, 200, true, nil)
	raw, _ := app.Config.YAML()
	if !strings.Contains(raw, "keep_latest_only: true") || !strings.Contains(string(reply.Data), `"keep_latest_only":true`) {
		t.Fatalf("retention was not stored and returned: %s", reply.Data)
	}
	waitJobs("config_add", "release", "failed", 1)
	latestStable("1.9.0")
	if _, err := local.StatObject(ctx, oldKey); err != nil || !remoteExists() {
		t.Fatalf("failed sync removed a working artifact: %v", err)
	}

	webhook := func(action string, id int) {
		t.Helper()
		hook(t, srv, "release", fmt.Sprintf(`{"action":%q,"repository":{"full_name":%q},"release":{"id":%d}}`, action, repo, id), 202)
	}
	broken.Store(false)
	webhook("published", 6)
	waitJobs("webhook", "release", "success", 1)
	versions := func(want ...string) {
		t.Helper()
		reply, _ := rest(t, srv, "GET", adminApp+"/releases", "", 200, true, nil)
		var entries []struct{ Version string }
		if err := json.Unmarshal(reply.Data, &entries); err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(entries))
		for _, entry := range entries {
			got = append(got, entry.Version)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("visible versions = %v, want %v", got, want)
		}
	}
	versions("1.10.0", "2.0.0-beta.10")
	if _, err := local.StatObject(ctx, oldKey); !errors.Is(err, fs.ErrNotExist) || remoteExists() {
		t.Fatalf("obsolete artifact was not removed from storage: %v", err)
	}
	rest(t, srv, "GET", old.Asset.URL, "", 404, false, nil)
	if latest := latestStable("1.10.0"); !latest.ForceUpdate {
		t.Fatal("pruning removed a force-update boundary")
	}

	webhook("edited", 1)
	waitJobs("webhook", "release", "success", 2)
	if oldPulls.Load() != 1 {
		t.Fatal("an older release event downloaded a retired artifact")
	}
	versions("1.10.0", "2.0.0-beta.10")

	// The upstream list may still include a release when the deletion event arrives.
	webhook("deleted", 6)
	waitJobs("webhook", "release", "success", 3)
	latestStable("1.9.0")
	versions("1.9.0", "2.0.0-beta.10")
	if !remoteExists() {
		t.Fatal("fallback release was not restored to storage")
	}

	removed.Store(true)
	rest(t, srv, "PUT", adminApp, `{"keep_latest_only":false}`, 200, true, nil)
	waitJobs("config_add", "release", "success", 1)
	versions("1.9.0", "2.0.0-beta.2", "2.0.0-beta.10", "8.0.0", "9.0.0")
}
