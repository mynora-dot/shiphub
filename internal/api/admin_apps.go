package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"shiphub/internal/config"
	"shiphub/internal/store"
)

var errDuplicateApp = errors.New("application ID already exists")

func (s *Server) configError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(c, err)
	case errors.Is(err, config.ErrFileChanged), errors.Is(err, errDuplicateApp):
		Failure(c, http.StatusConflict, Invalid, err.Error())
	default:
		invalid(c, err.Error())
	}
}

func (s *Server) addApp(c *gin.Context) {
	var app config.App
	in := appInput{App: &app}
	if !decode(c, &in, config.MaxYAML, false) {
		return
	}
	err := s.Config.Edit(func(cfg *config.Config) error {
		if _, ok := cfg.App(app.ID); ok {
			return errDuplicateApp
		}
		if app.GitHubTokenID != "" {
			if _, err := s.DB.GetGitHubToken(c.Request.Context(), app.GitHubTokenID); err != nil {
				return errors.New("github_token_id: token not found")
			}
		}
		if err := s.saveAppIcon(c.Request.Context(), cfg, in); err != nil {
			return err
		}
		cfg.Apps = append(cfg.Apps, app)
		return nil
	})
	if err != nil {
		s.configError(c, err)
		return
	}
	app, _ = s.Config.Get().App(app.ID)
	Success(c, http.StatusCreated, app)
}

func (s *Server) editApp(c *gin.Context) {
	id := c.Param("app_id")
	if !config.ID(id) {
		invalid(c, "invalid app_id format")
		return
	}
	err := s.Config.Edit(func(cfg *config.Config) error {
		for i := range cfg.Apps {
			if cfg.Apps[i].ID != id {
				continue
			}
			in := appInput{App: &cfg.Apps[i]}
			if err := decodeBody(c, &in, config.MaxYAML, false); err != nil {
				return err
			}
			if cfg.Apps[i].ID != id {
				return errors.New("application ID cannot be changed")
			}
			if cfg.Apps[i].GitHubTokenID != "" {
				if _, err := s.DB.GetGitHubToken(c.Request.Context(), cfg.Apps[i].GitHubTokenID); err != nil {
					return errors.New("github_token_id: token not found")
				}
			}
			return s.saveAppIcon(c.Request.Context(), cfg, in)
		}
		return sql.ErrNoRows
	})
	if err != nil {
		s.configError(c, err)
		return
	}
	app, _ := s.Config.Get().App(id)
	Success(c, http.StatusOK, app)
}

type appInput struct {
	*config.App
	IconUpload string `json:"icon_upload"`
}

func (s *Server) saveAppIcon(ctx context.Context, cfg *config.Config, in appInput) error {
	if in.IconUpload == "" {
		return nil
	}
	head, value, ok := strings.Cut(in.IconUpload, ",")
	extension := map[string]string{"data:image/webp;base64": ".webp", "data:image/png;base64": ".png"}[head]
	if !ok || extension == "" || len(value) > base64.StdEncoding.EncodedLen(store.MaxPreview) {
		return store.ErrMedia
	}
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return store.ErrMedia
	}
	local, err := s.Storage.Local(cfg)
	if err != nil {
		return err
	}
	in.IconURL, err = store.PutMedia(ctx, local, in.ID, extension, raw)
	return err
}

func (s *Server) removeApp(c *gin.Context) {
	app, ok := s.app(c, false, nil)
	if !ok {
		return
	}
	err := s.Config.Edit(func(cfg *config.Config) error {
		for i := range cfg.Apps {
			if cfg.Apps[i].ID == app.ID {
				cfg.Apps = append(cfg.Apps[:i], cfg.Apps[i+1:]...)
				return nil
			}
		}
		return sql.ErrNoRows
	})
	if err != nil {
		s.configError(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"app_id": app.ID})
}

type appSummary struct {
	config.App
	LatestStable string     `json:"latest_version"`
	LatestBeta   string     `json:"latest_beta"`
	ForceUpdate  bool       `json:"force_update"`
	ReleaseSync  *time.Time `json:"last_release_sync_at"`
	StoreSync    *time.Time `json:"last_assets_sync_at"`
	DocsSync     *time.Time `json:"last_docs_sync_at"`
}

func (s *Server) apps(c *gin.Context) {
	ctx := c.Request.Context()
	cfg := s.Config.Get()
	apps := make([]appSummary, 0, len(cfg.Apps))
	for _, app := range cfg.Apps {
		summary := appSummary{App: app}
		err := s.DB.Read.QueryRowContext(ctx, `SELECT last_release_sync_at,last_assets_sync_at,last_docs_sync_at FROM apps WHERE id=?`, app.ID).
			Scan(&summary.ReleaseSync, &summary.StoreSync, &summary.DocsSync)
		if err != nil && err != sql.ErrNoRows {
			fail(c, err)
			return
		}
		if err := s.latestVersions(ctx, &summary); err != nil {
			fail(c, err)
			return
		}
		apps = append(apps, summary)
	}
	Success(c, http.StatusOK, apps)
}

func (s *Server) latestVersions(ctx context.Context, item *appSummary) error {
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT version,channel,force_update FROM releases
		WHERE app_id=? AND status='active' AND retention_pruned=0`, item.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw, channel string
		var force bool
		if err := rows.Scan(&raw, &channel, &force); err != nil {
			return err
		}
		current := &item.LatestStable
		if channel == "beta" {
			current = &item.LatestBeta
		}
		version, err := config.Version(raw)
		old, _ := config.Version(*current)
		if err == nil && (old == nil || version.GreaterThan(old)) {
			*current = raw
			if channel == "stable" {
				item.ForceUpdate = force
			}
		}
	}
	return rows.Err()
}

func (s *Server) minVersion(c *gin.Context) {
	app, ok := s.app(c, false, nil)
	if !ok {
		return
	}
	var in struct {
		Versions map[string]string `json:"min_supported_version"`
	}
	if !decode(c, &in, 8<<10, false) {
		return
	}
	if in.Versions == nil {
		invalid(c, "min_supported_version must be an object")
		return
	}
	err := s.Config.Edit(func(cfg *config.Config) error {
		for i := range cfg.Apps {
			if cfg.Apps[i].ID == app.ID {
				cfg.Apps[i].MinSupported = in.Versions
				return nil
			}
		}
		return sql.ErrNoRows
	})
	if err != nil {
		s.configError(c, err)
		return
	}
	Success(c, http.StatusOK, in)
}

type releaseInfo struct {
	ID             int64              `json:"id"`
	GitHubID       int64              `json:"github_release_id"`
	Tag            string             `json:"tag_name"`
	Version        string             `json:"version"`
	Channel        string             `json:"channel"`
	Title          string             `json:"title"`
	Changelog      string             `json:"changelog"`
	Status         string             `json:"status"`
	ForceUpdate    bool               `json:"force_update"`
	RolloutPercent int                `json:"rollout_percent"`
	PublishedAt    time.Time          `json:"published_at"`
	Assets         []releaseAssetInfo `json:"assets"`
}

type releaseAssetInfo struct {
	ID        int64  `json:"id"`
	Name      string `json:"file_name"`
	Platform  string `json:"platform"`
	Arch      string `json:"arch"`
	Format    string `json:"file_format"`
	Size      int64  `json:"size_bytes"`
	SHA       string `json:"sha256"`
	Storage   string `json:"storage_provider"`
	Status    string `json:"sync_status"`
	Error     string `json:"sync_error"`
	Downloads int64  `json:"download_count"`
}

func (s *Server) releases(c *gin.Context) {
	app, ok := s.app(c, false, nil)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT id,github_release_id,tag_name,version,channel,title,changelog,status,force_update,rollout_percent,published_at
		FROM releases WHERE app_id=? AND retention_pruned=0 ORDER BY published_at DESC,id DESC`, app.ID)
	if err != nil {
		fail(c, err)
		return
	}
	defer rows.Close()
	items := []releaseInfo{}
	for rows.Next() {
		var item releaseInfo
		if err := rows.Scan(&item.ID, &item.GitHubID, &item.Tag, &item.Version, &item.Channel, &item.Title,
			&item.Changelog, &item.Status, &item.ForceUpdate, &item.RolloutPercent, &item.PublishedAt); err != nil {
			fail(c, err)
			return
		}
		item.Assets, err = s.releaseAssetDetails(ctx, item.ID)
		if err != nil {
			fail(c, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, items)
}

func (s *Server) releaseAssetDetails(ctx context.Context, id int64) ([]releaseAssetInfo, error) {
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT id,file_name,platform,arch,file_format,size_bytes,sha256,storage_provider,
		sync_status,sync_error,download_count FROM release_assets WHERE release_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []releaseAssetInfo{}
	for rows.Next() {
		var item releaseAssetInfo
		if err := rows.Scan(&item.ID, &item.Name, &item.Platform, &item.Arch, &item.Format, &item.Size, &item.SHA,
			&item.Storage, &item.Status, &item.Error, &item.Downloads); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Server) editRelease(c *gin.Context) {
	app, ok := s.app(c, false, nil)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("release_id"), 10, 64)
	if err != nil || id <= 0 {
		invalid(c, "invalid release_id")
		return
	}
	var in struct {
		Force          *bool   `json:"force_update"`
		Status         *string `json:"status"`
		RolloutPercent *int    `json:"rollout_percent"`
	}
	if !decode(c, &in, 4<<10, false) {
		return
	}
	if in.Status == nil && in.Force == nil && in.RolloutPercent == nil {
		invalid(c, "expected force_update, status, or rollout_percent")
		return
	}
	if in.Status != nil && *in.Status != "active" && *in.Status != "yanked" {
		invalid(c, "expected status active or yanked")
		return
	}
	if in.RolloutPercent != nil && (*in.RolloutPercent < 1 || *in.RolloutPercent > 100) {
		invalid(c, "rollout_percent must be between 1 and 100")
		return
	}
	var out struct {
		Force          bool   `json:"force_update"`
		Status         string `json:"status"`
		RolloutPercent int    `json:"rollout_percent"`
	}
	err = s.DB.Write.QueryRowContext(c.Request.Context(), `UPDATE releases SET force_update=coalesce(?,force_update),
		rollout_percent=coalesce(?,rollout_percent),
		admin_yanked=CASE ? WHEN 'yanked' THEN 1 WHEN 'active' THEN 0 ELSE admin_yanked END,
		status=CASE WHEN ?='yanked' THEN 'yanked' WHEN ?='active' AND upstream_yanked=0 AND status<>'draft'
			THEN 'active' ELSE status END WHERE id=? AND app_id=? AND retention_pruned=0 RETURNING force_update,status,rollout_percent`,
		in.Force, in.RolloutPercent, in.Status, in.Status, in.Status, id, app.ID).Scan(&out.Force, &out.Status, &out.RolloutPercent)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, out)
}
