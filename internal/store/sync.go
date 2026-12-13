package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"shiphub/internal/config"
	"shiphub/internal/github"
	"shiphub/internal/storage"
)

func filename(file string) string { return path.Base(file) }

func (s *Service) Sync(ctx context.Context, cfg *config.Config, owner string, source config.Repository, app config.App) (string, error) {
	tree, err := s.GitHub.Tree(ctx, source.Repo, source.Branch)
	if err != nil {
		return "", err
	}
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT id,source_path,status FROM store_assets WHERE app_id=?`, ownerID(owner))
	if err != nil {
		return "", err
	}
	type indexed struct {
		id     int64
		status string
	}
	existing := make(map[string]indexed)
	for rows.Next() {
		var p string
		var item indexed
		if err := rows.Scan(&item.id, &p, &item.status); err != nil {
			rows.Close()
			return "", err
		}
		existing[p] = item
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	rows.Close()
	local, err := s.Storage.Local(cfg)
	if err != nil {
		return "", err
	}
	byPath := make(map[string]github.TreeEntry, len(tree.Entries))
	for _, item := range tree.Entries {
		if item.Type == "blob" && item.SHA != "" && item.Mode != "120000" && storage.ValidKey(item.Path) {
			byPath[item.Path] = item
		}
	}
	keep := make(map[string]bool)
	changed := 0
	var result error
	for _, entry := range tree.Entries {
		if entry != byPath[entry.Path] {
			continue
		}
		parts := strings.Split(entry.Path, "/")
		if len(parts) != 4 || parts[0] != owner || !Category(parts[1]) || !ID(parts[2]) || parts[3] != "manifest.json" {
			continue
		}
		dir := path.Dir(entry.Path)
		keep[dir] = true
		applied, err := s.syncEntry(ctx, cfg, local, owner, app, source, tree, byPath, entry, parts[1], parts[2])
		if applied {
			changed++
		}
		if err != nil {
			result = errors.Join(result, fmt.Errorf("%s: %w", dir, err))
		}
	}
	if !s.currentSource(owner, source) {
		return "", errors.New("asset registry source changed")
	}
	for dir, prior := range existing {
		if !keep[dir] && prior.status != "archived" {
			_, err := s.DB.Write.ExecContext(ctx, `UPDATE store_assets SET status='archived' WHERE id=?`, prior.id)
			result = errors.Join(result, err)
		}
	}
	if result == nil && owner != "shared" {
		_, result = s.DB.Write.ExecContext(ctx, `UPDATE apps SET last_assets_sync_at=CURRENT_TIMESTAMP WHERE id=?`, owner)
	}
	return fmt.Sprintf("%d store packages scanned, %d changed", len(keep), changed), result
}

func ownerID(owner string) string {
	if owner == "shared" {
		return "*"
	}
	return owner
}

func (s *Service) currentSource(owner string, source config.Repository) bool {
	cfg := s.Config()
	if owner == "shared" {
		r := cfg.SharedAssetsRepo
		return r.Enabled && r.Branch == source.Branch && strings.EqualFold(r.Repo, source.Repo)
	}
	app, ok := cfg.App(owner)
	return ok && app.Active() && app.Modules.Store && app.AssetsBranch == source.Branch && strings.EqualFold(app.AssetsRepo, source.Repo)
}

func (s *Service) syncEntry(ctx context.Context, cfg *config.Config, local *storage.Local, owner string, app config.App, source config.Repository,
	tree github.Tree, entries map[string]github.TreeEntry, manifest github.TreeEntry, category, id string) (bool, error) {
	dir := path.Dir(manifest.Path)
	var saved string
	err := s.DB.Read.QueryRowContext(ctx, `SELECT source_manifest FROM store_assets WHERE app_id=? AND category=? AND asset_id=?
		AND source_repo=? COLLATE NOCASE AND manifest_blob=?`, ownerID(owner), category, id, source.Repo, manifest.SHA).Scan(&saved)
	if err != nil && err != sql.ErrNoRows {
		return false, err
	}
	raw := []byte(saved)
	if len(raw) == 0 {
		raw, err = s.GitHub.ReadBlob(ctx, source.Repo, manifest.SHA, MaxManifest)
		if err != nil {
			return false, err
		}
	}
	parsed, err := Parse(raw, owner, category, id)
	if err != nil {
		return false, s.invalidate(ctx, owner, category, id, source, err)
	}
	provider, err := storage.Resolve(cfg, parsed.Artifact.Storage, app, parsed.Artifact.Size)
	if err != nil {
		return false, err
	}
	blob := ""
	if parsed.Artifact.GitHubAssetID == 0 {
		file := entries[path.Join(dir, parsed.Artifact.File)]
		if file.SHA == "" {
			return false, s.invalidate(ctx, owner, category, id, source, errors.New("artifact file is missing from the Git tree"))
		}
		blob = file.SHA
		if file.Size != parsed.Artifact.Size {
			if file.Size <= 0 || file.Size > 1024 {
				return false, s.invalidate(ctx, owner, category, id, source, errors.New("artifact size does not match the Git tree"))
			}
			pointer, err := s.GitHub.ReadBlob(ctx, source.Repo, file.SHA, 1024)
			if err != nil {
				return false, err
			}
			if !github.VerifyLFSPointer(pointer, parsed.Artifact.SHA256, parsed.Artifact.Size) {
				return false, s.invalidate(ctx, owner, category, id, source, errors.New("invalid Git LFS pointer or artifact size"))
			}
			blob = "lfs:" + file.SHA
		}
	}
	previews := []string{}
	if parsed.Preview.IconURL != "" {
		previews = append(previews, parsed.Preview.IconURL)
	}
	previews = append(previews, parsed.Preview.Screenshots...)
	providerRevision := storage.Fingerprint(cfg.StorageProviders[provider])
	fingerprints := []string{source.Repo, source.Branch, manifest.SHA, blob, provider, providerRevision,
		storage.Fingerprint(cfg.StorageProviders["local"])}
	for _, image := range previews {
		item := entries[path.Join(dir, image)]
		if item.SHA == "" || item.Size > MaxPreview {
			return false, s.invalidate(ctx, owner, category, id, source, errors.New("preview file missing or exceeds 100 KiB"))
		}
		fingerprints = append(fingerprints, item.SHA)
	}
	revision := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(fingerprints, "\n"))))
	var previous string
	err = s.DB.Read.QueryRowContext(ctx, `SELECT source_revision FROM store_assets WHERE app_id=? AND category=? AND asset_id=? AND status='active'`,
		parsed.AppID, category, id).Scan(&previous)
	if err != nil && err != sql.ErrNoRows {
		return false, err
	}
	if previous == revision {
		return false, nil
	}

	var iconBytes int
	upload := func(image string) (string, int, error) {
		imageBytes, err := s.GitHub.ReadBlob(ctx, source.Repo, entries[path.Join(dir, image)].SHA, MaxPreview)
		if err != nil {
			return "", 0, err
		}
		url, err := PutMedia(ctx, local, owner, strings.ToLower(path.Ext(image)), imageBytes)
		return url, len(imageBytes), err
	}
	if parsed.Preview.IconURL != "" {
		parsed.Preview.IconURL, iconBytes, err = upload(parsed.Preview.IconURL)
		if err != nil {
			return false, s.previewError(ctx, owner, category, id, source, err)
		}
	}
	for i, image := range parsed.Preview.Screenshots {
		parsed.Preview.Screenshots[i], _, err = upload(image)
		if err != nil {
			return false, s.previewError(ctx, owner, category, id, source, err)
		}
	}
	a := parsed.Artifact
	key := path.Join("store", parsed.Scope, owner, category, id, parsed.Version, a.SHA256[:24], filename(a.File))
	if err := s.stage(ctx, cfg, local, source.Repo, provider, blob, key, a); err != nil {
		return false, err
	}
	if !s.currentSource(owner, source) {
		return false, errors.New("asset registry source changed")
	}
	if parsed.UpdatedAt.IsZero() {
		parsed.UpdatedAt = tree.Date.UTC()
		if parsed.UpdatedAt.IsZero() {
			parsed.UpdatedAt = time.Now().UTC()
		}
	}
	return true, s.save(ctx, parsed, source, dir, tree.Commit, blob, provider, key, revision, manifest.SHA, providerRevision, raw, iconBytes)
}

func (s *Service) previewError(ctx context.Context, owner, category, id string, source config.Repository, err error) error {
	if errors.Is(err, ErrMedia) {
		return s.invalidate(ctx, owner, category, id, source, err)
	}
	return err
}

func (s *Service) invalidate(ctx context.Context, owner, category, id string, source config.Repository, cause error) error {
	_, err := s.DB.Write.ExecContext(ctx, `UPDATE store_assets SET status='invalid' WHERE app_id=? AND category=? AND asset_id=?
		AND source_repo=? COLLATE NOCASE AND source_branch=?`, ownerID(owner), category, id, source.Repo, source.Branch)
	return errors.Join(cause, err)
}

func (s *Service) openPackage(ctx context.Context, repo, blob string, releaseID int64, a Artifact) (io.ReadCloser, error) {
	if releaseID > 0 {
		return s.GitHub.OpenAsset(ctx, repo, releaseID)
	}
	if strings.HasPrefix(blob, "lfs:") {
		return s.GitHub.OpenLFS(ctx, repo, a.SHA256, a.Size)
	}
	if blob == "" {
		return nil, errors.New("asset has no Git source")
	}
	return s.GitHub.OpenBlob(ctx, repo, blob)
}

func (s *Service) stage(ctx context.Context, cfg *config.Config, local *storage.Local, repo, name, blob, key string, a Artifact) error {
	body, err := s.openPackage(ctx, repo, blob, a.GitHubAssetID, a)
	if err != nil {
		return err
	}
	defer body.Close()
	if _, err := storage.Receive(ctx, local, key, body, a.Size, a.SHA256, nil); err != nil {
		return err
	}
	if name == "local" {
		return nil
	}
	provider, err := s.Storage.Get(cfg, name)
	if err != nil {
		return err
	}
	file, _, err := local.Open(key)
	if err != nil {
		return err
	}
	err = provider.PutObject(ctx, key, file, a.Size, "application/octet-stream")
	file.Close()
	if err == nil {
		_ = local.DeleteObject(ctx, key)
	}
	return err
}

func (s *Service) save(ctx context.Context, m Manifest, source config.Repository, dir, commit, blob, provider, key, revision,
	manifestBlob, providerRevision string, original []byte, iconBytes int) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return err
	}
	platforms, _ := json.Marshal(m.Platforms)
	tags, _ := json.Marshal(m.Tags)
	preview, _ := json.Marshal(m.Preview)
	_, err = s.DB.Write.ExecContext(ctx, `INSERT INTO store_assets
		(asset_id,app_id,scope,category,name,version,author,description,platforms_json,tags_json,min_app_version,max_app_version,
		icon,icon_url,preview_json,payload_json,artifact_file,artifact_size_bytes,artifact_sha256,storage_provider,
		object_key,source_repo,source_path,source_commit_sha,status,manifest_updated_at,manifest_json,
		source_revision,source_branch,source_blob,github_asset_id,icon_bytes,manifest_blob,source_manifest,provider_revision)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'active',?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(app_id,category,asset_id) DO UPDATE SET scope=excluded.scope,name=excluded.name,version=excluded.version,
		author=excluded.author,description=excluded.description,platforms_json=excluded.platforms_json,tags_json=excluded.tags_json,
		min_app_version=excluded.min_app_version,max_app_version=excluded.max_app_version,icon=excluded.icon,
		icon_url=excluded.icon_url,preview_json=excluded.preview_json,payload_json=excluded.payload_json,artifact_file=excluded.artifact_file,
		artifact_size_bytes=excluded.artifact_size_bytes,artifact_sha256=excluded.artifact_sha256,storage_provider=excluded.storage_provider,
		object_key=excluded.object_key,source_repo=excluded.source_repo,source_path=excluded.source_path,source_commit_sha=excluded.source_commit_sha,
		source_revision=excluded.source_revision,source_branch=excluded.source_branch,source_blob=excluded.source_blob,
		github_asset_id=excluded.github_asset_id,icon_bytes=excluded.icon_bytes,status='active',manifest_json=excluded.manifest_json,
		manifest_blob=excluded.manifest_blob,source_manifest=excluded.source_manifest,
		provider_revision=excluded.provider_revision,
		manifest_updated_at=excluded.manifest_updated_at,synced_at=CURRENT_TIMESTAMP`, m.ID, m.AppID, m.Scope, m.Category, m.Name,
		m.Version, m.Author, m.Description, string(platforms), string(tags), m.Compatibility.Min, m.Compatibility.Max,
		m.Preview.Icon, m.Preview.IconURL, string(preview), string(m.Payload), m.Artifact.File, m.Artifact.Size, m.Artifact.SHA256,
		provider, key, source.Repo, dir, commit, m.UpdatedAt, string(payload), revision, source.Branch, blob, m.Artifact.GitHubAssetID,
		iconBytes, manifestBlob, string(original), providerRevision)
	return err
}
