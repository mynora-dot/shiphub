package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"shiphub/internal/config"
	"shiphub/internal/github"
)

func TestGitHubTokenManagement(t *testing.T) {
	var seenAuth string
	ghServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"login":"nora-org-bot"}`))
		case "/repos/NoraMusic/NoraMusic-Desktop":
			if seenAuth != "Bearer ghp_org_secret_token_9999" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"full_name":"NoraMusic/NoraMusic-Desktop","default_branch":"main","private":true}`))
		case "/repos/NoraMusic/NoraMusic-Desktop/releases":
			if seenAuth != "Bearer ghp_org_secret_token_9999" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghServer.Close()

	dir := t.TempDir()
	env := config.Env{
		Addr:            "127.0.0.1:0",
		PublicURL:       "http://127.0.0.1:8080",
		DataDir:         filepath.Join(dir, "data"),
		ConfigPath:      filepath.Join(dir, "apps.yaml"),
		Dev:             true,
		HMACSecret:      []byte("0123456789abcdef0123456789abcdef"),
		AdminKey:        "test-admin-key",
		MCPToken:        "test-mcp-token",
		WebhookSecret:   "test-webhook-secret",
		GitHubToken:     "ghp_default_env_token_0000",
		SyncInterval:    time.Hour,
		LocalCacheMaxMB: 100,
	}
	client, err := github.New(ghServer.URL, env.GitHubToken)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := Open(context.Background(), env, nil, client)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	req := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		r := httptest.NewRequest(method, path, &buf)
		r.Header.Set("X-Admin-Key", env.AdminKey)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		rt.Handler.ServeHTTP(w, r)
		return w
	}

	// 1. Create a scoped GitHub token
	w := req(http.MethodPost, "/admin/api/github-tokens", map[string]string{
		"id":         "noramusic",
		"name":       "NoraMusic Org",
		"owner_hint": "NoraMusic",
		"token":      "ghp_org_secret_token_9999",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create token status=%d body=%s", w.Code, w.Body.String())
	}

	// 2. Verify token against org repo
	w = req(http.MethodPost, "/admin/api/github-tokens/noramusic/test", map[string]string{
		"repo": "NoraMusic/NoraMusic-Desktop",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("test token status=%d body=%s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"ok":true`)) || seenAuth != "Bearer ghp_org_secret_token_9999" {
		t.Fatalf("unexpected verify result=%s auth=%q", w.Body.String(), seenAuth)
	}

	// 3. Create app bound to that token
	w = req(http.MethodPost, "/admin/api/apps", map[string]any{
		"id":              "noramusic-desktop",
		"name":            "NoraMusic Desktop",
		"repo":            "NoraMusic/NoraMusic-Desktop",
		"private":         true,
		"github_token_id": "noramusic",
		"platforms":       []string{"windows"},
		"storage":         "local",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create app status=%d body=%s", w.Code, w.Body.String())
	}

	// 4. Deleting an in-use token must fail with 400
	w = req(http.MethodDelete, "/admin/api/github-tokens/noramusic", nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when deleting in-use token, got %d body=%s", w.Code, w.Body.String())
	}

	// 5. Create OSS provider using DB-encrypted credentials (no secret_ref needed)
	w = req(http.MethodPost, "/admin/api/storage/providers", map[string]any{
		"id":                "r2-main",
		"type":              "cloudflare-r2",
		"enabled":           true,
		"endpoint":          "https://127.0.0.1:9443",
		"region":            "auto",
		"bucket":            "shiphub-assets",
		"sign_ttl":          "30m",
		"access_key_id":     "R2KEY1234567890ABCD",
		"access_key_secret": "R2SECRET_SUPER_SECRET_VALUE",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create oss provider status=%d body=%s", w.Code, w.Body.String())
	}

	// 6. GET /admin/api/storage should return masked key_id_hint and never plaintext secret
	w = req(http.MethodGet, "/admin/api/storage", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list storage status=%d body=%s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"r2-main":"R2KE••••ABCD"`)) || bytes.Contains(w.Body.Bytes(), []byte(`R2SECRET_SUPER_SECRET_VALUE`)) {
		t.Fatalf("unexpected storage list body=%s", w.Body.String())
	}

	// 7. Delete unused OSS provider
	w = req(http.MethodDelete, "/admin/api/storage/providers/r2-main", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete oss provider status=%d body=%s", w.Code, w.Body.String())
	}
}
