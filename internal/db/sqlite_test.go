package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestWALMigrationsAndFTSTriggers(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "with space.db")
	d, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { d.Close() }()
	var mode string
	var fk, busy int
	if err := d.Write.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode %q, %v", mode, err)
	}
	if err := d.Write.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys=%d, %v", fk, err)
	}
	if err := d.Read.QueryRow(`PRAGMA busy_timeout`).Scan(&busy); err != nil || busy != 5000 {
		t.Fatalf("busy_timeout=%d, %v", busy, err)
	}
	if d.Read.Stats().MaxOpenConnections != 8 || d.Write.Stats().MaxOpenConnections != 1 {
		t.Fatal("unexpected pool configuration")
	}
	if _, err := d.Read.Exec(`INSERT INTO daily_metrics VALUES ('today','invalid',1)`); err == nil {
		t.Fatal("read pool accepted a write")
	}
	if _, err := d.Write.Exec(`INSERT INTO docs_files(project_id,repo,path,title,content,content_hash)
		VALUES ('global','org/repo','README.md','设计','配置热重载','hash')`); err != nil {
		t.Fatal(err)
	}
	check := func(query string, want int) {
		t.Helper()
		var count int
		err := d.Read.QueryRow(`SELECT count(*) FROM docs_fts WHERE docs_fts MATCH ?`, query).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("FTS %q count=%d, %v", query, count, err)
		}
	}
	check("配置热", 1)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	check("配置热", 1)
	if _, err := d.Write.Exec(`UPDATE docs_files SET content='uploading artifacts'`); err != nil {
		t.Fatal(err)
	}
	check("配置热", 0)
	check("artifact", 1)
	if _, err := d.Write.Exec(`DELETE FROM docs_files`); err != nil {
		t.Fatal(err)
	}
	check("artifact", 0)
}
