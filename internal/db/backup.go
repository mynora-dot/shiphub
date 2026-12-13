package db

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"modernc.org/sqlite"
)

// CopySnapshot uses SQLite's online backup API, the same API used by sqlite3 .backup.
// Writes to the live database can continue while pages are copied.
func CopySnapshot(ctx context.Context, source *sql.DB, target string) error {
	target, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		os.Remove(target)
		return err
	}
	conn, err := source.Conn(ctx)
	if err != nil {
		os.Remove(target)
		return err
	}
	defer conn.Close()
	err = conn.Raw(func(driver any) (result error) {
		handle, ok := driver.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("database driver lacks SQLite online backup support")
		}
		backup, err := handle.NewBackup(fileURI(target, url.Values{"_pragma": {"busy_timeout(5000)"}}))
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, backup.Finish()) }()
		for ctx.Err() == nil {
			more, err := backup.Step(64)
			if err != nil {
				var detail *sqlite.Error
				if !errors.As(err, &detail) || detail.Code()&255 != 5 && detail.Code()&255 != 6 {
					return err
				}
				timer := time.NewTimer(50 * time.Millisecond)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				}
				continue
			}
			if !more {
				return nil
			}
		}
		return ctx.Err()
	})
	if err != nil {
		os.Remove(target)
	}
	return err
}

func SnapshotFile(ctx context.Context, source, target string) error {
	path, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	database, err := sql.Open("sqlite", fileURI(path, url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}))
	if err != nil {
		return err
	}
	defer database.Close()
	return CopySnapshot(ctx, database, target)
}
