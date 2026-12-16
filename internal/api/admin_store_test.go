package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"shiphub/internal/config"
	"shiphub/internal/db"
	"shiphub/internal/github"
	"shiphub/internal/scheduler"
	"shiphub/internal/storage"
	"shiphub/internal/store"
)

func TestSharedRepoConfigAndPublishEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Mock GitHub API supporting Git Data API (atomic commit) + Tree/Blob sync API.
	var mu sync.Mutex
	headSHA := "commit-initial"
	baseTreeSHA := "tree-initial"
	blobs := map[string][]byte{}
	committedPaths := map[string]string{} // path -> blobSHA
	commitCount := 0
	var lastAuth string

	ghServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		lastAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/org/shared-store/contents/"):
			rel := strings.TrimPrefix(r.URL.Path, "/repos/org/shared-store/contents/")
			for p := range committedPaths {
				if p == rel || strings.HasPrefix(p, rel+"/") {
					fmt.Fprint(w, `[{"name":"manifest.json"}]`)
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)

		case r.Method == http.MethodGet && r.URL.Path == "/repos/org/shared-store/git/ref/heads/main":
			fmt.Fprintf(w, `{"object":{"sha":%q}}`, headSHA)

		case r.Method == http.MethodGet && r.URL.Path == "/repos/org/shared-store/git/commits/"+headSHA:
			fmt.Fprintf(w, `{"tree":{"sha":%q}}`, baseTreeSHA)

		case r.Method == http.MethodPost && r.URL.Path == "/repos/org/shared-store/git/blobs":
			var in struct {
				Content  string `json:"content"`
				Encoding string `json:"encoding"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			raw, _ := base64.StdEncoding.DecodeString(in.Content)
			sum := sha256.Sum256(raw)
			sha := hex.EncodeToString(sum[:20])
			blobs[sha] = raw
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"sha":%q}`, sha)

		case r.Method == http.MethodPost && r.URL.Path == "/repos/org/shared-store/git/trees":
			var in struct {
				BaseTree string `json:"base_tree"`
				Tree     []struct {
					Path string `json:"path"`
					SHA  string `json:"sha"`
				} `json:"tree"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			for _, e := range in.Tree {
				committedPaths[e.Path] = e.SHA
			}
			baseTreeSHA = fmt.Sprintf("tree-%d", commitCount+1)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"sha":%q}`, baseTreeSHA)

		case r.Method == http.MethodPost && r.URL.Path == "/repos/org/shared-store/git/commits":
			commitCount++
			headSHA = fmt.Sprintf("commit-%d", commitCount)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"sha":%q,"html_url":"https://github.com/org/shared-store/commit/%s"}`, headSHA, headSHA)

		case r.Method == http.MethodPatch && r.URL.Path == "/repos/org/shared-store/git/refs/heads/main":
			fmt.Fprintf(w, `{"object":{"sha":%q}}`, headSHA)

		case r.Method == http.MethodGet && r.URL.Path == "/repos/org/shared-store/commits/main":
			fmt.Fprintf(w, `{"sha":%q,"commit":{"tree":{"sha":%q},"committer":{"date":"2026-12-16T15:00:00Z"}}}`, headSHA, baseTreeSHA)

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/org/shared-store/git/trees/"):
			type entry struct {
				Path string `json:"path"`
				Mode string `json:"mode"`
				Type string `json:"type"`
				SHA  string `json:"sha"`
				Size int64  `json:"size"`
			}
			entries := make([]entry, 0, len(committedPaths))
			for p, sha := range committedPaths {
				entries = append(entries, entry{
					Path: p,
					Mode: "100644",
					Type: "blob",
					SHA:  sha,
					Size: int64(len(blobs[sha])),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"sha": baseTreeSHA, "tree": entries, "truncated": false})

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/org/shared-store/git/blobs/"):
			sha := strings.TrimPrefix(r.URL.Path, "/repos/org/shared-store/git/blobs/")
			raw, ok := blobs[sha]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if strings.Contains(r.Header.Get("Accept"), "raw") {
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write(raw)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha":      sha,
				"size":     len(raw),
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString(raw),
			})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghServer.Close()

	// Setup DB, Config (with two store-enabled apps: noramusic-desktop and second-app), Storage, Store, Scheduler, Server.
	database, err := db.Open(ctx, filepath.Join(dataDir, "shiphub.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()

	cfgPath := filepath.Join(tmpDir, "apps.yaml")
	initialYAML := `schema_version: 1
storage_policy:
  auto_oss_threshold_mb: 20
  local_cache_max_mb: 512
storage_providers:
  local:
    type: local
    enabled: true
    sign_ttl: 30m
apps:
  - id: noramusic-desktop
    name: NoraMusic Desktop
    enabled: true
    repo: org/noramusic-desktop
    platforms: [macos, windows]
    storage: local
    modules:
      updates: true
      store: true
      docs: false
      remote_config: false
      crash_report: false
    doc_paths: [docs/]
  - id: second-app
    name: Second App
    enabled: true
    repo: org/second-app
    platforms: [macos, windows]
    storage: local
    modules:
      updates: true
      store: true
      docs: false
      remote_config: false
      crash_report: false
    doc_paths: [docs/]
`
	if err := os.WriteFile(cfgPath, []byte(initialYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	stores, err := storage.NewManager(filepath.Join(dataDir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	cfgMgr, err := config.Open(cfgPath, 512, func(candidate *config.Config) error {
		if err := stores.Prepare(candidate); err != nil {
			return err
		}
		return database.ReconcileApps(ctx, candidate)
	}, nil)
	if err != nil {
		t.Fatalf("config open: %v", err)
	}

	hmacSecret := []byte("0123456789abcdef0123456789abcdef")
	// Store a GitHub token in DB so we only submit github_token_id from the UI/API.
	encTok, err := db.EncryptGitHubToken(hmacSecret, "shared-write-tok", "ghp_secret_write_token_123456")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CreateGitHubToken(ctx, db.GitHubTokenRecord{
		ID: "shared-write-tok", Name: "Shared Repo Write Token", OwnerHint: "org", TokenHint: "ghp_...3456", TokenEnc: encTok,
	}); err != nil {
		t.Fatal(err)
	}

	// Seed an existing app-exclusive asset for noramusic-desktop to ensure it remains queryable.
	exclusiveManifest := `{"schema_version":1,"id":"nora-only-theme","app_id":"noramusic-desktop","scope":"app_exclusive","category":"theme","name":"Nora Exclusive","version":"1.0.0","platforms":["macos"],"tags":[],"compatibility":{"min_app_version":"1.0.0"},"preview":{"icon":"palette"},"payload":{"mode":"dark","accent_color":"#6366f1","entry_file":"theme.json","supports_glass":false},"artifact":{"file":"nora.zip","size_bytes":100,"sha256":"` + strings.Repeat("a", 64) + `"}}`
	if _, err := database.Write.ExecContext(ctx, `INSERT INTO store_assets(
		asset_id,app_id,scope,category,name,version,author,description,platforms_json,tags_json,min_app_version,max_app_version,
		icon,icon_url,preview_json,payload_json,artifact_file,artifact_size_bytes,artifact_sha256,storage_provider,
		object_key,source_repo,source_path,source_commit_sha,status,manifest_updated_at,manifest_json,
		source_revision,source_branch,source_blob,github_asset_id,icon_bytes,manifest_blob,source_manifest,provider_revision
	) VALUES('nora-only-theme','noramusic-desktop','app_exclusive','theme','Nora Exclusive','1.0.0','Nora','Exclusive','["macos"]','[]','1.0.0','','palette','','{}','{}','nora.zip',100,'`+strings.Repeat("a", 64)+`','local','store/nora','org/nora-assets','noramusic-desktop/theme/nora-only-theme','c1','active',CURRENT_TIMESTAMP,?,'rev1','main','b2',0,0,'b1',?,'')`,
		exclusiveManifest, exclusiveManifest); err != nil {
		t.Fatalf("seed exclusive asset: %v", err)
	}
	// Set noramusic-desktop assets_repo so sourceAllowed passes for its exclusive asset.
	if err := cfgMgr.Edit(func(c *config.Config) error {
		c.Apps[0].AssetsRepo = "org/nora-assets"
		c.Apps[0].AssetsBranch = "main"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	ghClient, err := github.New(ghServer.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	storeSvc := &store.Service{
		DB:        database,
		Config:    cfgMgr.Get,
		GitHub:    ghClient,
		Storage:   stores,
		PublicURL: "http://localhost:8080",
	}
	jobs := scheduler.New(database, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := &Server{
		Options: Options{Dev: true},
		Env:     config.Env{DataDir: dataDir, AdminKey: "test-admin-key", HMACSecret: hmacSecret},
		Config:  cfgMgr,
		DB:      database,
		Storage: stores,
		GitHub:  ghClient,
		Store:   storeSvc,
		Jobs:    jobs,
	}
	router, err := srv.Router()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Configure shared_assets_repo via PUT /admin/api/store/shared-repo
	putBody := `{"enabled":true,"repo":"org/shared-store","branch":"main","private":true,"github_token_id":"shared-write-tok"}`
	req := httptest.NewRequest(http.MethodPut, "/admin/api/store/shared-repo", strings.NewReader(putBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Key", "test-admin-key")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT shared-repo status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Simulate reload / page refresh: GET /admin/api/store/shared-repo
	req = httptest.NewRequest(http.MethodGet, "/admin/api/store/shared-repo", nil)
	req.Header.Set("X-Admin-Key", "test-admin-key")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"org/shared-store"`) || !strings.Contains(rec.Body.String(), `"shared-write-tok"`) {
		t.Fatalf("GET shared-repo status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Publish a cross-app shared asset via POST /admin/api/store/shared-assets
	artifactContent := []byte(`{"theme":"midnight-shared","version":"1.0.0"}`)
	makePublishReq := func(id string) *http.Request {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		metaJSON := fmt.Sprintf(`{
			"id":%q,
			"name":"Midnight Shared Theme",
			"category":"theme",
			"version":"1.0.0",
			"author":"ShipHub",
			"description":"Shared across apps",
			"platforms":["macos","windows"],
			"tags":["dark","shared"],
			"compatibility":{"min_app_version":"1.0.0"},
			"preview":{"icon":"palette"},
			"payload":{"mode":"dark","accent_color":"#6366f1","entry_file":"theme.json","supports_glass":true}
		}`, id)
		_ = mw.WriteField("metadata", metaJSON)
		fw, _ := mw.CreateFormFile("file", "midnight-shared.zip")
		_, _ = fw.Write(artifactContent)
		_ = mw.Close()
		r := httptest.NewRequest(http.MethodPost, "/admin/api/store/shared-assets", &buf)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		r.Header.Set("X-Admin-Key", "test-admin-key")
		return r
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, makePublishReq("midnight-shared"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST shared-assets status=%d body=%s", rec.Code, rec.Body.String())
	}
	var pubResp struct {
		Data struct {
			Asset struct {
				Scope  string `json:"scope"`
				AppID  string `json:"app_id"`
				SHA256 string `json:"sha256"`
				Size   int64  `json:"size_bytes"`
			} `json:"asset"`
			Git struct {
				OK        bool     `json:"ok"`
				CommitSHA string   `json:"commit_sha"`
				Paths     []string `json:"paths"`
			} `json:"git"`
			Sync struct {
				Enqueued bool    `json:"enqueued"`
				JobIDs   []int64 `json:"job_ids"`
				Target   string  `json:"target"`
			} `json:"sync"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pubResp); err != nil {
		t.Fatal(err)
	}
	wantSHA := sha256.Sum256(artifactContent)
	if !pubResp.Data.Git.OK || commitCount != 1 || len(pubResp.Data.Git.Paths) != 2 {
		t.Fatalf("expected 1 atomic git commit with 2 files, got %+v count=%d", pubResp.Data.Git, commitCount)
	}
	if pubResp.Data.Asset.Scope != "shared" || pubResp.Data.Asset.AppID != "*" || pubResp.Data.Asset.SHA256 != hex.EncodeToString(wantSHA[:]) || pubResp.Data.Asset.Size != int64(len(artifactContent)) {
		t.Fatalf("unexpected asset metadata: %+v", pubResp.Data.Asset)
	}
	if !pubResp.Data.Sync.Enqueued || len(pubResp.Data.Sync.JobIDs) != 1 || pubResp.Data.Sync.Target != "shared_assets" {
		t.Fatalf("expected shared_assets sync job enqueued, got %+v", pubResp.Data.Sync)
	}
	if lastAuth != "Bearer ghp_secret_write_token_123456" {
		t.Fatalf("expected decrypted token used for GitHub commit, got %q", lastAuth)
	}

	// Duplicate ID in same category must return 409 Conflict.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, makePublishReq("midnight-shared"))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for duplicate shared asset, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Execute shared_assets sync and verify both apps see the shared asset while noramusic-desktop keeps its exclusive asset.
	syncSummary, err := storeSvc.Sync(github.WithToken(ctx, "ghp_secret_write_token_123456"), cfgMgr.Get(), "shared", cfgMgr.Get().SharedAssetsRepo, config.App{})
	if err != nil {
		t.Fatalf("store sync failed: %v", err)
	}
	if !strings.Contains(syncSummary, "1 store packages scanned") {
		t.Fatalf("unexpected sync summary: %s", syncSummary)
	}

	// Admin shared scope listing
	req = httptest.NewRequest(http.MethodGet, "/admin/api/store/assets?scope=shared", nil)
	req.Header.Set("X-Admin-Key", "test-admin-key")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"midnight-shared"`) {
		t.Fatalf("admin shared assets missing new asset: %d %s", rec.Code, rec.Body.String())
	}

	// App 1: noramusic-desktop sees BOTH nora-only-theme AND midnight-shared
	req = httptest.NewRequest(http.MethodGet, "/api/v1/apps/noramusic-desktop/assets?app_version=1.2.0", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"nora-only-theme"`) || !strings.Contains(rec.Body.String(), `"midnight-shared"`) {
		t.Fatalf("noramusic-desktop expected both exclusive and shared assets, got %d %s", rec.Code, rec.Body.String())
	}

	// App 2: second-app sees midnight-shared and NOT nora-only-theme
	req = httptest.NewRequest(http.MethodGet, "/api/v1/apps/second-app/assets?app_version=1.2.0", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"midnight-shared"`) || strings.Contains(rec.Body.String(), `"nora-only-theme"`) {
		t.Fatalf("second-app expected only shared asset, got %d %s", rec.Code, rec.Body.String())
	}
}
