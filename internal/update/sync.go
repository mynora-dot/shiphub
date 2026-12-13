package update

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"shiphub/internal/config"
	"shiphub/internal/github"
	"shiphub/internal/storage"
)

type releaseAsset struct {
	github.Asset
	github.PlatformAsset
	Digests                                           storage.Digests
	Signature, Provider, Key, Revision, Status, Error string
	ProviderRevision                                  string
}

func (s *Service) Sync(ctx context.Context, cfg *config.Config, app config.App, releaseID int64, action string) (string, error) {
	if releaseID > 0 && (action == "deleted" || action == "unpublished") {
		_, err := s.DB.Write.ExecContext(ctx, `UPDATE releases SET status='yanked',upstream_yanked=1
			WHERE app_id=? AND github_release_id=? AND EXISTS (SELECT 1 FROM apps WHERE id=? AND repo=? COLLATE NOCASE)`,
			app.ID, releaseID, app.ID, app.Repo)
		return "Release yanked", err
	}
	var releases []github.Release
	if releaseID > 0 {
		r, err := s.GitHub.Release(ctx, app.Repo, releaseID)
		if err != nil {
			return "", err
		}
		releases = []github.Release{r}
	} else {
		var err error
		releases, err = s.GitHub.Releases(ctx, app.Repo)
		if err != nil {
			return "", err
		}
	}

	seen := make(map[int64]bool)
	// Import recent releases on a new installation, and continue reconciling every imported release.
	known, err := s.knownReleases(ctx, app)
	if err != nil {
		return "", err
	}
	local, err := s.Storage.Local(cfg)
	if err != nil {
		return "", err
	}
	var imported int
	var report error
	for _, r := range releases {
		seen[r.ID] = true
		version, vErr := config.Version(r.Tag)
		if r.ID <= 0 || vErr != nil || !storage.ValidKey(r.Tag) || strings.Contains(r.Tag, "/") {
			continue
		}
		if releaseID == 0 && imported >= 20 && !known[r.ID] {
			continue
		}
		var assets []releaseAsset
		if !r.Draft {
			var transferErr error
			assets, transferErr = s.releaseAssets(ctx, cfg, local, app, r)
			if transferErr != nil {
				report = errors.Join(report, fmt.Errorf("release %d: %w", r.ID, transferErr))
			}
		}
		channel := "stable"
		if r.Prerelease || version.Prerelease() != "" {
			channel = "beta"
		}
		if err := s.saveRelease(ctx, app, r, version.String(), channel, assets); err != nil {
			return "", errors.Join(report, err)
		}
		imported++
	}
	if releaseID == 0 {
		for id := range known {
			if !seen[id] {
				if _, err := s.DB.Write.ExecContext(ctx, `UPDATE releases SET status='yanked',upstream_yanked=1
					WHERE app_id=? AND github_release_id=? AND EXISTS(SELECT 1 FROM apps WHERE id=? AND repo=? COLLATE NOCASE)`,
					app.ID, id, app.ID, app.Repo); err != nil {
					return "", errors.Join(report, err)
				}
			}
		}
	}
	if report == nil {
		_, err = s.DB.Write.ExecContext(ctx, `UPDATE apps SET last_release_sync_at=CURRENT_TIMESTAMP WHERE id=? AND repo=? COLLATE NOCASE`, app.ID, app.Repo)
	}
	return fmt.Sprintf("%d releases checked", imported), errors.Join(report, err)
}

func (s *Service) knownReleases(ctx context.Context, app config.App) (map[int64]bool, error) {
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT github_release_id FROM releases WHERE app_id=?`, app.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

func (s *Service) releaseAssets(ctx context.Context, cfg *config.Config, local *storage.Local, app config.App, r github.Release) ([]releaseAsset, error) {
	sums, separate, signatures := make(map[string]string), make(map[string]string), make(map[string]string)
	var report error
	for _, upstream := range r.Assets {
		n := strings.ToLower(upstream.Name)
		if upstream.Size > 1<<20 || (!strings.HasPrefix(n, "sha256sums") && !strings.HasSuffix(n, ".sha256") && !strings.HasSuffix(n, ".sig")) {
			continue
		}
		raw, err := s.GitHub.ReadAsset(ctx, app.Repo, upstream.ID, 1<<20)
		if err != nil {
			report = errors.Join(report, fmt.Errorf("release sidecar %d: %w", upstream.ID, err))
			continue
		}
		switch {
		case strings.HasSuffix(n, ".sig"):
			signatures[upstream.Name[:len(n)-4]] = strings.TrimSpace(string(raw))
		case strings.HasSuffix(n, ".sha256"):
			separate[upstream.Name[:len(n)-7]] = github.SingleChecksum(raw)
		default:
			for name, sum := range github.ChecksumList(raw) {
				sums[name] = sum
			}
		}
	}
	var assets []releaseAsset
	for _, upstream := range r.Assets {
		platform, ok := github.ParseAsset(upstream.Name, app.AssetMatchRules)
		if !ok || upstream.ID <= 0 || upstream.Size <= 0 || !storage.ValidKey(upstream.Name) || strings.Contains(upstream.Name, "/") ||
			(upstream.State != "" && upstream.State != "uploaded") ||
			(len(app.Platforms) != 0 && !slices.Contains(app.Platforms, platform.Platform)) {
			continue
		}
		asset := releaseAsset{Asset: upstream, PlatformAsset: platform, Signature: signatures[upstream.Name], Status: "pending"}
		if asset.ContentType == "" {
			asset.ContentType = "application/octet-stream"
		}
		asset.Digests.SHA256 = separate[upstream.Name]
		if asset.Digests.SHA256 == "" {
			asset.Digests.SHA256 = sums[upstream.Name]
		}
		if asset.Digests.SHA256 == "" {
			asset.Digests.SHA256 = github.SHA256(strings.TrimPrefix(upstream.Digest, "sha256:"))
		}
		asset.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\n%d\n%d\n%s\n%s\n%s",
			strings.ToLower(app.Repo), upstream.ID, upstream.Size, upstream.Name, upstream.UpdatedAt.UTC(), asset.Digests.SHA256))))
		var err error
		asset.Provider, err = storage.Resolve(cfg, "", app, upstream.Size)
		if err == nil {
			asset.ProviderRevision = storage.Fingerprint(cfg.StorageProviders[asset.Provider])
			asset.Key = path.Join("releases", app.ID, r.Tag, asset.Revision[:24], upstream.Name)
			err = s.prepareAsset(ctx, cfg, local, app, r, &asset)
		}
		if err != nil {
			asset.Status, asset.Error = "failed", err.Error()
			report = errors.Join(report, fmt.Errorf("asset %d: %w", upstream.ID, err))
		}
		assets = append(assets, asset)
	}
	return assets, report
}

func (s *Service) prepareAsset(ctx context.Context, cfg *config.Config, local *storage.Local, app config.App, r github.Release, a *releaseAsset) error {
	var status, provider, providerRevision string
	var prior storage.Digests
	err := s.DB.Read.QueryRowContext(ctx, `SELECT ra.sha256,ra.sha512,ra.sync_status,ra.storage_provider,ra.provider_revision
		FROM release_assets ra JOIN releases r ON r.id=ra.release_id
		WHERE r.app_id=? AND r.github_release_id=? AND ra.github_asset_id=? AND ra.source_revision=?`,
		app.ID, r.ID, a.ID, a.Revision).Scan(&prior.SHA256, &prior.SHA512, &status, &provider, &providerRevision)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if prior.SHA256 != "" {
		a.Digests = prior
	}
	if status == "synced" && provider == a.Provider && providerRevision == a.ProviderRevision {
		a.Status = status
		return nil
	}
	remote := a.Provider != "local"
	if !remote && a.Digests.SHA256 != "" && (!app.UpdaterAdapters.Electron || a.Digests.SHA512 != "") {
		return nil
	}
	if a.Digests.SHA256 == "" || a.Digests.SHA512 == "" {
		upstream, err := s.GitHub.OpenAsset(ctx, app.Repo, a.ID)
		if err != nil {
			return err
		}
		defer upstream.Close()
		hashes, err := storage.Receive(ctx, local, a.Key, upstream, a.Size, a.Digests.SHA256, nil)
		if err != nil {
			// A supplied checksum that disagrees with source bytes must not be advertised.
			a.Digests = storage.Digests{}
			return err
		}
		a.Digests = hashes
	}
	if remote {
		provider, err := s.Storage.Get(cfg, a.Provider)
		if err != nil {
			return err
		}
		f, info, err := local.Open(a.Key)
		if err != nil || info.Size() != a.Size {
			if f != nil {
				f.Close()
			}
			upstream, err := s.GitHub.OpenAsset(ctx, app.Repo, a.ID)
			if err != nil {
				return err
			}
			defer upstream.Close()
			hashes, err := storage.Receive(ctx, local, a.Key, upstream, a.Size, a.Digests.SHA256, nil)
			if err != nil {
				return err
			}
			a.Digests = hashes
			f, _, err = local.Open(a.Key)
			if err != nil {
				return err
			}
		}
		err = provider.PutObject(ctx, a.Key, f, a.Size, a.ContentType)
		f.Close()
		if err != nil {
			return err
		}
		_ = local.DeleteObject(ctx, a.Key)
	}
	a.Status = "synced"
	return nil
}

func (s *Service) saveRelease(ctx context.Context, app config.App, r github.Release, version, channel string, assets []releaseAsset) error {
	tx, err := s.DB.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var enabled bool
	var repo string
	if err := tx.QueryRowContext(ctx, `SELECT repo,enabled FROM apps WHERE id=?`, app.ID).Scan(&repo, &enabled); err != nil {
		return err
	}
	if !enabled || !strings.EqualFold(repo, app.Repo) {
		return errors.New("app synchronization source changed")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM releases WHERE app_id=? AND tag_name=? AND github_release_id<>?`, app.ID, r.Tag, r.ID); err != nil {
		return err
	}
	published := r.PublishedAt
	if published.IsZero() {
		published = r.CreatedAt
	}
	if published.IsZero() {
		published = time.Now().UTC()
	}
	status := "active"
	if r.Draft {
		status = "draft"
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO releases(app_id,github_release_id,tag_name,version,channel,title,changelog,status,is_prerelease,published_at)
		VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(app_id,github_release_id) DO UPDATE SET
		tag_name=excluded.tag_name,version=excluded.version,channel=excluded.channel,title=excluded.title,changelog=excluded.changelog,
		status=CASE WHEN releases.admin_yanked=1 THEN 'yanked' ELSE excluded.status END, upstream_yanked=0,
		is_prerelease=excluded.is_prerelease,published_at=excluded.published_at,synced_at=CURRENT_TIMESTAMP RETURNING id`,
		app.ID, r.ID, r.Tag, version, channel, r.Name, r.Body, status, channel == "beta", published.UTC()).Scan(&id); err != nil {
		return err
	}
	if !r.Draft {
		if err := saveAssets(ctx, tx, id, app, assets); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func saveAssets(ctx context.Context, tx *sql.Tx, id int64, app config.App, assets []releaseAsset) error {
	seen := make([]string, 0, len(assets))
	for _, a := range assets {
		seen = append(seen, fmt.Sprint(a.ID))
		if _, err := tx.ExecContext(ctx, `INSERT INTO release_assets
			(release_id,app_id,github_asset_id,file_name,platform,arch,file_format,content_type,size_bytes,sha256,sha512,signature,
			github_api_url,storage_provider,object_key,sync_status,sync_error,source_revision,provider_revision) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(release_id,github_asset_id) DO UPDATE SET file_name=excluded.file_name,platform=excluded.platform,arch=excluded.arch,
			file_format=excluded.file_format,content_type=excluded.content_type,size_bytes=excluded.size_bytes,sha256=excluded.sha256,
			sha512=excluded.sha512,signature=excluded.signature,github_api_url=excluded.github_api_url,storage_provider=excluded.storage_provider,
			object_key=excluded.object_key,sync_status=excluded.sync_status,sync_error=excluded.sync_error,source_revision=excluded.source_revision,
			provider_revision=excluded.provider_revision,
			updated_at=CURRENT_TIMESTAMP`, id, app.ID, a.ID, a.Name, a.Platform, a.Arch, a.Format, a.ContentType, a.Size,
			a.Digests.SHA256, a.Digests.SHA512, a.Signature, "https://api.github.com/repos/"+url.PathEscape(strings.Split(app.Repo, "/")[0])+
				"/"+url.PathEscape(strings.Split(app.Repo, "/")[1])+fmt.Sprintf("/releases/assets/%d", a.ID), a.Provider, a.Key, a.Status,
			a.Error, a.Revision, a.ProviderRevision); err != nil {
			return err
		}
	}
	// IDs came from integer fields. This avoids one SQL parameter per upstream asset.
	query := `DELETE FROM release_assets WHERE release_id=?`
	if len(seen) > 0 {
		query += ` AND github_asset_id NOT IN (` + strings.Join(seen, ",") + `)`
	}
	_, err := tx.ExecContext(ctx, query, id)
	return err
}
