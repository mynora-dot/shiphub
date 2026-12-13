package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"shiphub/internal/config"
	"shiphub/internal/storage"
)

func TestBackupKeepsLocalSnapshotAndPrunesOnUploadFailure(t *testing.T) {
	dir := t.TempDir()
	stores, err := storage.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default(5120)
	s := &Service{
		Directory: filepath.Join(dir, "backups"), Passphrase: "test passphrase for backups",
		Config: func() *config.Config { return &cfg }, YAML: func() (string, string) { return "apps: []\n", "" },
		Snapshot: func(_ context.Context, path string) error { return os.WriteFile(path, []byte("test snapshot"), 0600) },
		Storage:  stores,
		Remote:   "missing-backup-provider",
	}
	if err := os.Mkdir(s.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(s.Directory, "shiphub-20200101T000000Z-old.tar.gz.enc")
	if err := os.WriteFile(old, []byte("old snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old+".json", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-Retention - time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	result, err := s.Create(context.Background())
	if err == nil || result.Status != "upload_failed" || result.Filename == "" {
		t.Fatalf("backup did not report upload failure with a local archive: %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(s.Directory, result.Filename)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{old, old + ".json"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("old backup file was not pruned: %s (%v)", path, err)
		}
	}
	// A separate process reads the same persisted status for the dashboard.
	reader := &Service{Directory: s.Directory}
	latest, err := reader.Latest()
	if err != nil || latest == nil || latest.Filename != result.Filename ||
		latest.Status != result.Status || latest.Target != s.Remote {
		t.Fatalf("latest backup status: %+v, %v", latest, err)
	}
}
