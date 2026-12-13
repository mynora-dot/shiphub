package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"shiphub/internal/config"

	_ "modernc.org/sqlite"
)

type DB struct {
	Read, Write *sql.DB
	path        string
}

func fileURI(path string, values url.Values) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: values.Encode()}).String()
}

func Open(ctx context.Context, path string) (*DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	// Create with restricted permissions before SQLite opens the file and creates WAL sidecars.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	pragmas := []string{"busy_timeout(5000)", "foreign_keys(ON)", "synchronous(NORMAL)", "cache_size(-32000)", "temp_store(MEMORY)"}
	writer, err := sql.Open("sqlite", fileURI(path, url.Values{"_pragma": append([]string{"busy_timeout(5000)", "journal_mode(WAL)"}, pragmas[1:]...)}))
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	if err := migrate(ctx, writer); err != nil {
		writer.Close()
		return nil, err
	}
	reader, err := sql.Open("sqlite", fileURI(path, url.Values{"mode": {"ro"}, "_pragma": pragmas}))
	if err != nil {
		writer.Close()
		return nil, err
	}
	reader.SetMaxOpenConns(8)
	reader.SetMaxIdleConns(2)
	reader.SetConnMaxIdleTime(time.Minute)
	if err := reader.PingContext(ctx); err != nil {
		writer.Close()
		reader.Close()
		return nil, err
	}
	return &DB{Read: reader, Write: writer, path: path}, nil
}

func (d *DB) Close() error { return errors.Join(d.Read.Close(), d.Write.Close()) }

const EmptyConfigETag = `"44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a"`

func (d *DB) ReconcileApps(ctx context.Context, cfg *config.Config) error {
	tx, err := d.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Preserve the archive for removed applications. The config snapshot provides public visibility.
	if _, err := tx.ExecContext(ctx, `UPDATE apps SET enabled=0 WHERE enabled=1`); err != nil {
		return err
	}
	for _, a := range cfg.Apps {
		var oldRepo string
		err := tx.QueryRowContext(ctx, `SELECT repo FROM apps WHERE id=?`, a.ID).Scan(&oldRepo)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if oldRepo != "" && !strings.EqualFold(oldRepo, a.Repo) {
			if _, err := tx.ExecContext(ctx, `UPDATE releases SET status='yanked', upstream_yanked=1 WHERE app_id=?`, a.ID); err != nil {
				return err
			}
		}
		versions, err := json.Marshal(a.MinSupported)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO apps
			(id,name,description,icon,icon_url,repo,is_private,storage_provider,enabled,min_supported_json,keep_latest_only)
			VALUES (?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
			name=excluded.name,description=excluded.description,icon=excluded.icon,icon_url=excluded.icon_url,
			repo=excluded.repo,is_private=excluded.is_private,storage_provider=excluded.storage_provider,
			enabled=excluded.enabled,min_supported_json=excluded.min_supported_json,
			keep_latest_only=excluded.keep_latest_only,updated_at=CURRENT_TIMESTAMP`,
			a.ID, a.Name, a.Description, a.Icon, a.IconURL, a.Repo, a.Private, a.Storage, a.Active(), string(versions), a.KeepLatestOnly); err != nil {
			return fmt.Errorf("mirror app %s: %w", a.ID, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO remote_configs(app_id,etag) VALUES (?,?)`, a.ID, EmptyConfigETag); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) Health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := d.Read.PingContext(ctx); err != nil {
		return err
	}
	if err := d.Write.PingContext(ctx); err != nil {
		return err
	}
	free, err := freeBytes(filepath.Dir(d.path))
	if err != nil {
		return err
	}
	if free < 500*config.MiB {
		return errors.New("data disk has less than 500 MiB available")
	}
	return nil
}
