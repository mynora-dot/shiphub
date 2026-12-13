package docs

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"shiphub/internal/config"
	"shiphub/internal/db"
)

func TestDocumentSliceLimits(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "docs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	cfg := config.Default(5120)
	cfg.GlobalDocs = config.Repository{Enabled: true, Repo: "testowner/docs"}
	s := &Service{DB: database, Config: func() *config.Config { return &cfg }}
	raw := strings.Repeat("short\n", 500) + strings.Repeat("文", 12000) + "\nlast\n"
	if _, err := database.Write.Exec(`INSERT INTO docs_files(project_id,repo,path,content,content_hash)
		VALUES('global','testowner/docs','README.md',?,'test-hash')`, raw); err != nil {
		t.Fatal(err)
	}
	first, err := s.Read(ctx, "global", "README.md", 1, 800, true)
	if err != nil || first.Start != 1 || first.End != 500 || first.Total != 502 || !first.HasMore {
		t.Fatalf("bad first slice: lines %d–%d of %d, has_more=%t, err=%v",
			first.Start, first.End, first.Total, first.HasMore, err)
	}
	long, err := s.Read(ctx, "global", "README.md", 501, 502, true)
	if err != nil || long.End != 501 || !long.HasMore || !long.TruncatedLine ||
		len(long.Content) > 32<<10 || !utf8.ValidString(long.Content) {
		t.Fatalf("bad long-line slice: end=%d, has_more=%t, truncated=%t, bytes=%d, err=%v",
			long.End, long.HasMore, long.TruncatedLine, len(long.Content), err)
	}
	rest, err := s.Read(ctx, "global", "README.md", 502, 0, true)
	if err != nil || rest.Content != "last" || rest.HasMore {
		t.Fatalf("unexpected final slice: %+v, %v", rest, err)
	}
	if _, err := s.Read(ctx, "global", "README.md", 10, 2, true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted backwards line range: %v", err)
	}
}
