package api

import (
	"database/sql"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"shiphub/internal/config"
	"shiphub/internal/scheduler"
)

func (s *Server) dashboard(c *gin.Context) {
	ctx := c.Request.Context()
	if err := s.Metrics.Flush(ctx); err != nil {
		fail(c, err)
		return
	}
	cfg := s.Config.Get()
	var providers int
	for _, p := range cfg.StorageProviders {
		if p.Enabled && p.Type != "local" {
			providers++
		}
	}
	var downloads, offloaded, updates int64
	err := s.DB.Read.QueryRowContext(ctx, `SELECT coalesce(sum(CASE WHEN metric='downloads' THEN count END),0),
		coalesce(sum(CASE WHEN metric='oss_downloads' THEN count END),0),coalesce(sum(CASE WHEN metric='updates' THEN count END),0)
		FROM daily_metrics WHERE day=?`, time.Now().UTC().Format(time.DateOnly)).Scan(&downloads, &offloaded, &updates)
	if err != nil {
		fail(c, err)
		return
	}
	projects, err := s.Docs.Projects(ctx, false)
	if err != nil {
		fail(c, err)
		return
	}
	docCount := 0
	for _, p := range projects {
		docCount += p.DocCount
	}
	jobs, _, err := s.Jobs.Jobs(ctx, "", 10, 0)
	if err != nil {
		fail(c, err)
		return
	}
	local, err := s.Storage.Local(cfg)
	if err != nil {
		fail(c, err)
		return
	}
	_, total, err := local.Entries()
	if err != nil {
		fail(c, err)
		return
	}
	var ratio float64
	if downloads > 0 {
		ratio = float64(offloaded) / float64(downloads)
	}
	_, validation := s.Config.YAML()
	failed, err := s.authFailures(c)
	if err != nil {
		fail(c, err)
		return
	}
	lastBackup, err := s.Backup.Latest()
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{
		"app_count": len(cfg.Apps), "today_downloads": downloads, "today_update_checks": updates,
		"oss_provider_count": providers, "oss_download_ratio": ratio, "doc_count": docCount,
		"cache_bytes": total, "cache_max_bytes": cfg.StoragePolicy.LocalCacheMaxMB * config.MiB,
		"recent_jobs": jobs, "config_error": validation, "github_auth_failed": failed,
		"last_backup": lastBackup,
	})
}

func (s *Server) authFailures(c *gin.Context) (bool, error) {
	var failed bool
	err := s.DB.Read.QueryRowContext(c.Request.Context(), `SELECT EXISTS(SELECT 1 FROM sync_jobs j
		WHERE j.status='failed' AND instr(j.error_message,'GITHUB_AUTH_FAILED')>0
		AND NOT EXISTS(SELECT 1 FROM sync_jobs n WHERE n.id>j.id AND n.target_id=j.target_id
			AND n.status='success' AND (n.job_type=j.job_type OR n.job_type='full')))`).Scan(&failed)
	return failed, err
}

func (s *Server) configYAML(c *gin.Context) {
	yaml, problem := s.Config.YAML()
	Success(c, http.StatusOK, gin.H{"yaml": yaml, "valid": problem == "", "error": problem})
}

func (s *Server) docProjects(c *gin.Context) {
	projects, err := s.Docs.Projects(c.Request.Context(), true)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, projects)
}

func (s *Server) docSearch(c *gin.Context) {
	limit, ok := intQuery(c, "limit", 20, 100)
	if !ok {
		return
	}
	items, err := s.Docs.Search(c.Request.Context(), c.Query("q"), c.Query("project_id"), c.Query("path_prefix"), limit)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, items)
}

func (s *Server) docContent(c *gin.Context) {
	doc, err := s.Docs.Read(c.Request.Context(), c.Query("project_id"), c.Query("path"), 0, 0, false)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, doc)
}

func Tasks(cfg *config.Config, target, kind, trigger string) []scheduler.Task {
	tasks := []scheduler.Task{}
	add := func(id string) {
		if target == "all" || target == id {
			tasks = append(tasks, scheduler.Task{Target: id, Kind: kind, Trigger: trigger})
		}
	}
	for _, app := range cfg.Apps {
		if app.Active() && (kind == "full" || kind == "release" && app.Modules.Updates ||
			kind == "docs" && app.Modules.Docs || kind == "store_assets" && app.Modules.Store && app.AssetsRepo != "") {
			add(app.ID)
		}
	}
	if cfg.GlobalDocs.Enabled && (kind == "full" || kind == "docs") {
		add("global")
	}
	if cfg.SharedAssetsRepo.Enabled && (kind == "full" || kind == "store_assets") {
		add("shared_assets")
	}
	return tasks
}

func (s *Server) triggerSync(c *gin.Context) {
	input := struct {
		Kind string `json:"job_type"`
	}{Kind: "full"}
	if !decode(c, &input, 8<<10, true) {
		return
	}
	if err := scheduler.ValidateKind(input.Kind); err != nil {
		invalid(c, err.Error())
		return
	}
	target := c.Param("target_id")
	tasks := Tasks(s.Config.Get(), target, input.Kind, "manual")
	if target != "all" && len(tasks) == 0 {
		fail(c, sql.ErrNoRows)
		return
	}
	ids, err := s.Jobs.Enqueue(c.Request.Context(), tasks, nil)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusAccepted, gin.H{"job_ids": ids})
}

func (s *Server) syncJobs(c *gin.Context) {
	page, size, ok := pageQuery(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	items, total, err := s.Jobs.Jobs(ctx, strings.TrimSpace(c.Query("target_id")), size, (page-1)*size)
	if err != nil {
		fail(c, err)
		return
	}
	webhooks, err := s.Jobs.Webhooks(ctx, size, (page-1)*size)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"items": items, "total": total, "page": page, "page_size": size, "webhooks": webhooks})
}
