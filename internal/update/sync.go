package update

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"shiphub/internal/config"
	"shiphub/internal/github"
	"shiphub/internal/scheduler"
	"shiphub/internal/storage"
)

type releaseAsset struct {
	github.Asset
	github.PlatformAsset
	Digests                                           storage.Digests
	Signature, Provider, Key, Revision, Status, Error string
	ProviderRevision                                  string
}

type syncRelease struct {
	github.Release
	version *semver.Version
	channel string
}

func (s *Service) Sync(ctx context.Context, cfg *config.Config, app config.App, releaseID int64, action string) (string, error) {
	removed := releaseID > 0 && (action == "deleted" || action == "unpublished")
	if removed {
		_, err := s.DB.Write.ExecContext(ctx, `UPDATE releases SET status='yanked',upstream_yanked=1
			WHERE app_id=? AND github_release_id=? AND EXISTS (SELECT 1 FROM apps WHERE id=? AND repo=? COLLATE NOCASE)`,
			app.ID, releaseID, app.ID, app.Repo)
		if err != nil || !app.KeepLatestOnly {
			return "Release yanked", err
		}
	}
	// The full release list also supplies a fallback when a retained release is removed.
	scheduler.ReportProgress(ctx, scheduler.Progress{Stage: "拉取 Release 列表", CurrentItem: app.Repo})
	full := releaseID == 0 || app.KeepLatestOnly
	var releases []github.Release
	if !full {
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

	// Import recent releases on a new installation, and continue reconciling every imported release.
	known, err := s.knownReleases(ctx, app)
	if err != nil {
		return "", err
	}
	local, err := s.Storage.Local(cfg)
	if err != nil {
		return "", err
	}
	seen := make(map[int64]bool, len(releases))
	candidates := make([]syncRelease, 0, len(releases))
	for _, r := range releases {
		if app.KeepLatestOnly && (r.Draft || removed && r.ID == releaseID) {
			continue
		}
		seen[r.ID] = true
		version, vErr := config.Version(r.Tag)
		if r.ID <= 0 || vErr != nil || !storage.ValidKey(r.Tag) || strings.Contains(r.Tag, "/") {
			continue
		}
		channel := "stable"
		if r.Prerelease || version.Prerelease() != "" {
			channel = "beta"
		}
		candidates = append(candidates, syncRelease{r, version, channel})
	}
	if app.KeepLatestOnly {
		slices.SortStableFunc(candidates, func(a, b syncRelease) int {
			if order := b.version.Compare(a.version); order != 0 {
				return order
			}
			return cmp.Compare(b.ID, a.ID)
		})
	}
	var imported int
	var report error
	retained := make(map[string]int64)
	for _, r := range candidates {
		adminYanked, alreadyImported := known[r.ID]
		if app.KeepLatestOnly && (adminYanked || retained[r.channel] != 0) {
			continue
		}
		if full && !app.KeepLatestOnly && imported >= 20 && !alreadyImported {
			continue
		}
		var assets []releaseAsset
		if !r.Draft {
			var transferErr error
			assets, transferErr = s.releaseAssets(ctx, cfg, local, app, r.Release)
			if transferErr != nil {
				report = errors.Join(report, fmt.Errorf("release %d: %w", r.ID, transferErr))
			}
			if err := ctx.Err(); err != nil {
				// Never reconcile the database with an incomplete asset list.
				if !errors.Is(report, err) {
					report = errors.Join(report, err)
				}
				return "", report
			}
		}
		if app.KeepLatestOnly && len(assets) == 0 {
			continue
		}
		if err := s.saveRelease(ctx, app, r.Release, r.version.String(), r.channel, assets); err != nil {
			return "", errors.Join(report, err)
		}
		if slices.ContainsFunc(assets, func(a releaseAsset) bool { return a.Digests.SHA256 != "" }) {
			retained[r.channel] = r.ID
		}
		imported++
	}
	if full {
		for id := range known {
			if !seen[id] {
				if _, err := s.DB.Write.ExecContext(ctx, `UPDATE releases SET status='yanked',upstream_yanked=1
					WHERE app_id=? AND github_release_id=? AND upstream_yanked=0
					AND EXISTS(SELECT 1 FROM apps WHERE id=? AND repo=? COLLATE NOCASE)`,
					app.ID, id, app.ID, app.Repo); err != nil {
					return "", errors.Join(report, err)
				}
			}
		}
	}
	if report == nil && app.KeepLatestOnly {
		report = s.pruneReleases(ctx, cfg, local, app, retained["stable"], retained["beta"])
	}
	if report == nil {
		_, err = s.DB.Write.ExecContext(ctx, `UPDATE apps SET last_release_sync_at=CURRENT_TIMESTAMP WHERE id=? AND repo=? COLLATE NOCASE`, app.ID, app.Repo)
	}
	return fmt.Sprintf("%d releases checked", imported), errors.Join(report, err)
}

func (s *Service) knownReleases(ctx context.Context, app config.App) (map[int64]bool, error) {
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT github_release_id,admin_yanked FROM releases WHERE app_id=?`, app.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	adminYanked := make(map[int64]bool)
	for rows.Next() {
		var id int64
		var yanked bool
		if err := rows.Scan(&id, &yanked); err != nil {
			return nil, err
		}
		adminYanked[id] = yanked
	}
	return adminYanked, rows.Err()
}

func (s *Service) releaseAssets(ctx context.Context, cfg *config.Config, local *storage.Local, app config.App, r github.Release) ([]releaseAsset, error) {
	sums, separate, signatures := make(map[string]string), make(map[string]string), make(map[string]string)
	missingSignature := make(map[string]bool)
	var report error
	for _, upstream := range r.Assets {
		n := strings.ToLower(upstream.Name)
		if upstream.Size > 1<<20 || (!strings.HasPrefix(n, "sha256sums") && !strings.HasSuffix(n, ".sha256") && !strings.HasSuffix(n, ".sig")) {
			continue
		}
		raw, err := s.GitHub.ReadAsset(ctx, app.Repo, upstream.ID, 1<<20)
		if err != nil {
			if strings.HasSuffix(n, ".sig") {
				missingSignature[upstream.Name[:len(upstream.Name)-4]] = true
			}
			report = errors.Join(report, fmt.Errorf("release sidecar %d: %w", upstream.ID, err))
			if ctx.Err() != nil {
				return nil, report
			}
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
	type candidateAsset struct {
		upstream github.Asset
		platform github.PlatformAsset
	}
	var matched []candidateAsset
	for _, upstream := range r.Assets {
		platform, ok := github.ParseAsset(upstream.Name, app.AssetMatchRules)
		if !ok || upstream.ID <= 0 || upstream.Size <= 0 || !storage.ValidKey(upstream.Name) || strings.Contains(upstream.Name, "/") ||
			(upstream.State != "" && upstream.State != "uploaded") ||
			(len(app.Platforms) != 0 && !slices.Contains(app.Platforms, platform.Platform)) {
			continue
		}
		matched = append(matched, candidateAsset{upstream: upstream, platform: platform})
	}
	totalAssets := len(matched)
	var assets []releaseAsset
	for idx, entry := range matched {
		upstream, platform := entry.upstream, entry.platform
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
			err = s.prepareAsset(ctx, cfg, local, app, r, &asset, missingSignature[upstream.Name], idx, totalAssets)
		}
		if err != nil {
			// Upstream metadata alone is not proof of a usable copy. Only a
			// verified local fallback can survive a failed upload.
			if asset.Digests.SHA512 == "" {
				asset.Digests = storage.Digests{}
			}
			asset.Status, asset.Error = "failed", err.Error()
			report = errors.Join(report, fmt.Errorf("asset %d: %w", upstream.ID, err))
			if ctx.Err() != nil {
				return nil, report
			}
		}
		assets = append(assets, asset)
		scheduler.ReportProgress(ctx, scheduler.Progress{
			Stage:       "同步产物",
			CurrentItem: r.Tag + " / " + upstream.Name,
			DoneItems:   idx + 1,
			TotalItems:  totalAssets,
		})
	}
	return assets, report
}

func (s *Service) prepareAsset(ctx context.Context, cfg *config.Config, local *storage.Local, app config.App, r github.Release, a *releaseAsset, signatureReadFailed bool, idx, total int) error {
	itemLabel := r.Tag + " / " + a.Name
	scheduler.ReportProgress(ctx, scheduler.Progress{
		Stage:       "校验产物",
		CurrentItem: itemLabel,
		DoneItems:   idx,
		TotalItems:  total,
	})
	var status, provider, providerRevision, priorSignature, priorKey string
	var prior storage.Digests
	err := s.DB.Read.QueryRowContext(ctx, `SELECT ra.sha256,ra.sha512,ra.sync_status,ra.storage_provider,ra.provider_revision,ra.signature,ra.object_key
		FROM release_assets ra JOIN releases r ON r.id=ra.release_id
		WHERE r.app_id=? AND r.github_release_id=? AND ra.github_asset_id=? AND ra.source_revision=? AND r.retention_pruned=0`,
		app.ID, r.ID, a.ID, a.Revision).Scan(&prior.SHA256, &prior.SHA512, &status, &provider, &providerRevision, &priorSignature, &priorKey)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if signatureReadFailed && prior.SHA256 != "" {
		a.Signature = priorSignature
	}
	if status == "synced" && prior.SHA256 != "" && priorKey == a.Key && provider == a.Provider && providerRevision == a.ProviderRevision {
		a.Digests = prior
		a.Status = status
		return nil
	}
	// Even a release with a GitHub digest can point at a missing asset.
	// Verify new local installers before offering them to update clients.
	if prior.SHA256 != "" {
		a.Digests.SHA256 = prior.SHA256
	}
	hashes, err := local.Stage(ctx, a.Key, a.Size, a.Digests.SHA256, func(ctx context.Context) (io.ReadCloser, error) {
		rc, openErr := s.GitHub.OpenAsset(ctx, app.Repo, a.ID)
		if openErr != nil {
			return nil, openErr
		}
		return scheduler.WrapReadCloser(ctx, rc, "下载产物", itemLabel, idx, total, a.Size), nil
	})
	if err != nil {
		return err
	}
	a.Digests = hashes
	if a.Provider != "local" {
		destination, err := s.Storage.Get(cfg, a.Provider)
		if err != nil {
			return err
		}
		f, _, err := local.Open(a.Key)
		if err != nil {
			a.Digests = storage.Digests{}
			return err
		}
		body := scheduler.WrapFile(ctx, f, "上传至 "+a.Provider, itemLabel, idx, total, a.Size)
		err = destination.PutObject(ctx, a.Key, body, a.Size, a.ContentType)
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
		status=CASE WHEN releases.admin_yanked=1 THEN 'yanked' ELSE excluded.status END, upstream_yanked=0, retention_pruned=0,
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
