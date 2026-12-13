package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"shiphub/internal/config"
	"shiphub/internal/db"
	"shiphub/internal/github"
	"shiphub/internal/storage"
	"shiphub/internal/update"
)

type Service struct {
	DB        *db.DB
	Config    func() *config.Config
	GitHub    *github.Client
	Storage   *storage.Manager
	PublicURL string
	Link      func(string, int64, string) (string, time.Time)
}

type Item struct {
	Manifest
	Size      int64  `json:"size_bytes"`
	Downloads int64  `json:"download_count"`
	Status    string `json:"status"`
	Storage   string `json:"storage_provider"`
	IconBytes int64  `json:"icon_bytes"`
}

type record struct {
	Item
	rowID            int64
	key              string
	revision         string
	sourceRepo       string
	sourceBranch     string
	providerRevision string
	blob             string
	githubID         int64
}

type Query struct {
	App, Scope, Category, Platform, Version, Tag, Text, Sort, Status string
	Shared, Admin                                                    bool
	Page, Size                                                       int
}

type Page struct {
	Items []Item `json:"items"`
	Total int    `json:"total"`
	Page  int    `json:"page"`
	Size  int    `json:"page_size"`
}

var ErrQuery = errors.New("invalid store filter")

const selectAssets = `SELECT id,manifest_json,artifact_size_bytes,download_count,status,storage_provider,object_key,
	source_revision,source_repo,source_branch,source_blob,github_asset_id,icon_bytes,manifest_updated_at,provider_revision FROM store_assets`

type scanner interface{ Scan(...any) error }

func readRecord(row scanner) (record, error) {
	var out record
	var raw string
	var updated time.Time
	err := row.Scan(&out.rowID, &raw, &out.Size, &out.Downloads, &out.Status, &out.Storage, &out.key,
		&out.revision, &out.sourceRepo, &out.sourceBranch, &out.blob, &out.githubID, &out.IconBytes, &updated, &out.providerRevision)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal([]byte(raw), &out.Manifest); err != nil {
		return out, err
	}
	out.UpdatedAt = updated
	return out, nil
}

func sourceAllowed(cfg *config.Config, item record) bool {
	if item.Scope == "shared" {
		return cfg.SharedAssetsRepo.Enabled && strings.EqualFold(cfg.SharedAssetsRepo.Repo, item.sourceRepo) &&
			cfg.SharedAssetsRepo.Branch == item.sourceBranch
	}
	a, ok := cfg.App(item.AppID)
	return ok && a.Active() && a.Modules.Store && strings.EqualFold(a.AssetsRepo, item.sourceRepo) && a.AssetsBranch == item.sourceBranch
}

func Compatible(m Manifest, platform string, ver *semver.Version) bool {
	if platform != "" && len(m.Platforms) > 0 && !slices.Contains(m.Platforms, platform) {
		return false
	}
	if ver != nil {
		if min, err := config.Version(m.Compatibility.Min); err == nil && ver.LessThan(min) {
			return false
		}
		if max, err := config.Version(m.Compatibility.Max); err == nil && ver.GreaterThan(max) {
			return false
		}
	}
	return true
}

func (s *Service) List(ctx context.Context, q Query) (Page, error) {
	result := Page{Items: []Item{}, Page: q.Page, Size: q.Size}
	configSnapshot := s.Config()
	ver, err := config.Version(q.Version)
	if q.Version != "" && err != nil || q.Category != "" && !Category(q.Category) ||
		q.Platform != "" && !config.Platform(q.Platform) || q.Page < 1 || q.Size < 1 || q.Size > 100 ||
		q.Scope != "" && q.Scope != "shared" && q.Scope != "app_exclusive" ||
		q.Status != "" && q.Status != "active" && q.Status != "archived" && q.Status != "invalid" ||
		len(q.Text) > 512 || len(q.Tag) > 128 {
		return result, ErrQuery
	}
	order := "manifest_updated_at DESC,id"
	switch q.Sort {
	case "", "updated_desc":
	case "downloads_desc":
		order = "download_count DESC,id"
	case "name_asc":
		order = "name COLLATE NOCASE,id"
	default:
		return result, ErrQuery
	}
	filter, args := ` WHERE (?='' OR category=?)`, []any{q.Category, q.Category}
	if q.Admin {
		filter += ` AND (?='' OR app_id=?) AND (?='' OR scope=?) AND (?='' OR status=?)`
		args = append(args, q.App, q.App, q.Scope, q.Scope, q.Status, q.Status)
	} else {
		filter += ` AND status='active' AND ((scope='app_exclusive' AND app_id=?) OR (? AND scope='shared' AND app_id='*'))`
		args = append(args, q.App, q.Shared)
	}
	rows, err := s.DB.Read.QueryContext(ctx, selectAssets+filter+` ORDER BY `+order, args...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	needle := strings.ToLower(strings.TrimSpace(q.Text))
	offset := (q.Page - 1) * q.Size
	for rows.Next() {
		item, err := readRecord(rows)
		if err != nil {
			return result, err
		}
		if (!q.Admin && !sourceAllowed(configSnapshot, item)) || !Compatible(item.Manifest, q.Platform, ver) ||
			q.Tag != "" && !slices.Contains(item.Tags, q.Tag) ||
			needle != "" && !strings.Contains(strings.ToLower(item.Name+"\n"+item.Description+"\n"+strings.Join(item.Tags, "\n")), needle) {
			continue
		}
		result.Total++
		if result.Total > offset && len(result.Items) < q.Size {
			item.Artifact.GitHubAssetID = 0
			s.absolutize(&item.Preview)
			result.Items = append(result.Items, item.Item)
		}
	}
	return result, rows.Err()
}

type Detail struct {
	Manifest Manifest  `json:"manifest"`
	Storage  string    `json:"storage"`
	URL      string    `json:"download_url"`
	Size     int64     `json:"size_bytes"`
	SHA256   string    `json:"sha256"`
	Expires  time.Time `json:"expires_at"`
}

func (s *Service) Detail(ctx context.Context, app, category, id string, q Query) (Detail, error) {
	if !Category(category) || !ID(id) || q.Platform != "" && !config.Platform(q.Platform) {
		return Detail{}, ErrQuery
	}
	ver, err := config.Version(q.Version)
	if q.Version != "" && err != nil {
		return Detail{}, ErrQuery
	}
	cfg := s.Config()
	rows, err := s.DB.Read.QueryContext(ctx, selectAssets+
		` WHERE category=? AND asset_id=? AND status='active' AND ((app_id=? AND scope='app_exclusive') OR
		  (? AND app_id='*' AND scope='shared')) ORDER BY CASE scope WHEN 'app_exclusive' THEN 0 ELSE 1 END`, category, id, app, q.Shared)
	if err != nil {
		return Detail{}, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := readRecord(rows)
		if err != nil {
			return Detail{}, err
		}
		if !sourceAllowed(cfg, item) || !Compatible(item.Manifest, q.Platform, ver) {
			continue
		}
		href, expiration := s.Link("store", item.rowID, item.revision)
		item.Artifact.GitHubAssetID = 0
		s.absolutize(&item.Preview)
		return Detail{Manifest: item.Manifest, Storage: item.Storage, URL: href,
			Size: item.Size, SHA256: item.Artifact.SHA256, Expires: expiration}, nil
	}
	if err := rows.Err(); err != nil {
		return Detail{}, err
	}
	return Detail{}, sql.ErrNoRows
}

func (s *Service) absolutize(p *Preview) {
	if p.IconURL != "" {
		p.IconURL = s.PublicURL + p.IconURL
	}
	for i, url := range p.Screenshots {
		p.Screenshots[i] = s.PublicURL + url
	}
}

func (s *Service) Download(ctx context.Context, id int64) (update.Download, error) {
	item, err := readRecord(s.DB.Read.QueryRowContext(ctx, selectAssets+` WHERE id=? AND status='active'`, id))
	if err != nil {
		return update.Download{}, err
	}
	if !sourceAllowed(s.Config(), item) {
		return update.Download{}, sql.ErrNoRows
	}
	return update.Download{AppID: item.AppID, Filename: filename(item.Artifact.File), ContentType: "application/octet-stream",
		SHA256: item.Artifact.SHA256, Size: item.Size, Storage: item.Storage, Key: item.key, Status: "synced", Revision: item.revision,
		ProviderRevision: item.providerRevision,
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			return s.openPackage(ctx, item.sourceRepo, item.blob, item.githubID, item.Artifact)
		}}, nil
}
