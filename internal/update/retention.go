package update

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"shiphub/internal/config"
	"shiphub/internal/storage"
)

func (s *Service) pruneReleases(ctx context.Context, cfg *config.Config, local *storage.Local, app config.App, stable, beta int64) error {
	tx, err := s.DB.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var enabled bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM apps
		WHERE id=? AND repo=? COLLATE NOCASE AND enabled=1 AND keep_latest_only=1)`, app.ID, app.Repo).Scan(&enabled); err != nil || !enabled {
		return err
	}
	// An administrator can yank a selected release while its artifacts are syncing.
	want := 0
	if stable != 0 {
		want++
	}
	if beta != 0 {
		want++
	}
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM releases
		WHERE app_id=? AND github_release_id IN (?,?) AND status='active' AND retention_pruned=0`, app.ID, stable, beta).Scan(&active); err != nil {
		return err
	}
	if active != want {
		return errors.New("retained releases changed during synchronization")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE releases SET retention_pruned=1
		WHERE app_id=? AND retention_pruned=0 AND github_release_id NOT IN (?,?)`, app.ID, stable, beta); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Keep release metadata for force-update boundaries and manual yanks. Keep
	// artifact rows until deletion succeeds so later syncs can retry failed cleanup.
	return s.pruneReleaseAssets(ctx, cfg, local, app.ID)
}

func (s *Service) pruneReleaseAssets(ctx context.Context, cfg *config.Config, local *storage.Local, appID string) error {
	type artifact struct {
		id                      int64
		key, provider, revision string
	}
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT a.id,a.object_key,a.storage_provider,a.provider_revision
		FROM release_assets a JOIN releases r ON r.id=a.release_id
		WHERE r.app_id=? AND r.retention_pruned=1`, appID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var artifacts []artifact
	for rows.Next() {
		var a artifact
		if err := rows.Scan(&a.id, &a.key, &a.provider, &a.revision); err != nil {
			return err
		}
		artifacts = append(artifacts, a)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	var report error
	for _, a := range artifacts {
		err := s.deleteReleaseObject(ctx, cfg, local, appID, a.key, a.provider, a.revision)
		if err == nil {
			_, err = s.DB.Write.ExecContext(ctx, `DELETE FROM release_assets WHERE id=?
				AND EXISTS(SELECT 1 FROM releases r WHERE r.id=release_assets.release_id AND r.retention_pruned=1)`, a.id)
		}
		if err != nil {
			report = errors.Join(report, fmt.Errorf("retired release asset %d: %w", a.id, err))
		}
	}
	return report
}

func (s *Service) deleteReleaseObject(ctx context.Context, cfg *config.Config, local *storage.Local, appID, key, provider, revision string) error {
	if key == "" {
		return nil
	}
	if !storage.ValidKey(key) || !strings.HasPrefix(key, "releases/"+appID+"/") {
		return errors.New("invalid release object key")
	}
	// Remote artifacts can also have a local cached copy from proxy downloads.
	if err := local.DeleteObject(ctx, key); err != nil {
		return err
	}
	if provider == "local" {
		return nil
	}
	if revision != storage.Fingerprint(cfg.StorageProviders[provider]) {
		return fmt.Errorf("storage provider %q no longer matches the release artifact", provider)
	}
	remote, err := s.Storage.Get(cfg, provider)
	if err != nil {
		return err
	}
	return remote.DeleteObject(ctx, key)
}
