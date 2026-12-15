package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"shiphub/internal/config"
	"shiphub/internal/db"
	"shiphub/internal/docs"
)

func TestResolveProjectAndScopedMCP(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Default(5120)
	enabled := true
	cfg.Apps = []config.App{
		{
			ID:      "noramusic-desktop",
			Name:    "NoraMusic Desktop",
			Enabled: &enabled,
			Repo:    "NoraMusic/NoraMusic-Desktop",
			Modules: &config.Modules{Docs: true},
		},
	}
	_, err = database.Write.ExecContext(ctx, `INSERT INTO docs_files(project_id, repo, path, title, content, content_hash, commit_sha, line_count, size_bytes)
		VALUES('noramusic-desktop', 'NoraMusic/NoraMusic-Desktop', 'docs/ARCH.md', 'Architecture', 'Audio engine pipeline', 'abc', '1234567890', 1, 21)`)
	if err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		Docs:  &docs.Service{DB: database, Config: func() *config.Config { return &cfg }},
		Token: func() string { return "secret-mcp-token" },
	}

	callMCP := func(targetURL, payload string) map[string]any {
		req := httptest.NewRequest(http.MethodPost, targetURL, bytes.NewBufferString(payload))
		req.Header.Set("Authorization", "Bearer secret-mcp-token")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Streamable(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. resolve_project matches SSH git remote URL.
	res := callMCP("/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"resolve_project","arguments":{"repo":"git@github.com:NoraMusic/NoraMusic-Desktop.git"}}}`)
	raw, _ := json.Marshal(res)
	if !strings.Contains(string(raw), "noramusic-desktop") || !strings.Contains(string(raw), "docs/ARCH.md") {
		t.Fatalf("unexpected resolve_project output: %s", raw)
	}

	// 2. Project-scoped URL /mcp?project=noramusic-desktop defaults project_id in read_doc.
	res2 := callMCP("/mcp?project=noramusic-desktop", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_doc","arguments":{"path":"docs/ARCH.md"}}}`)
	raw2, _ := json.Marshal(res2)
	if !strings.Contains(string(raw2), "Audio engine pipeline") {
		t.Fatalf("unexpected scoped read_doc output: %s", raw2)
	}
}
