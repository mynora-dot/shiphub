package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/gin-gonic/gin"
	"shiphub/internal/config"
	"shiphub/internal/monitor"
	"shiphub/internal/version"
)

type versionCheckResult struct {
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	HasUpdate      bool   `json:"has_update"`
	ReleaseURL     string `json:"release_url,omitempty"`
	PublishedAt    string `json:"published_at,omitempty"`
	Notes          string `json:"notes,omitempty"`
	CheckedAt      string `json:"checked_at"`
	Error          string `json:"error,omitempty"`
}

var versionCheckCache struct {
	mu        sync.Mutex
	checkedAt time.Time
	result    versionCheckResult
}

func (s *Server) systemMonitor(c *gin.Context) {
	ctx := c.Request.Context()
	cfg := s.Config.Get()

	// Database health & latency
	dbStart := time.Now()
	dbErr := s.DB.Read.PingContext(ctx)
	dbLatencyMs := time.Since(dbStart).Milliseconds()
	dbStatus := "ok"
	if dbErr != nil {
		dbStatus = "error"
	}

	var dbSize, walSize int64
	dbPath := filepath.Join(s.Env.DataDir, "shiphub.db")
	if info, err := os.Stat(dbPath); err == nil {
		dbSize = info.Size()
	}
	if info, err := os.Stat(dbPath + "-wal"); err == nil {
		walSize = info.Size()
	}

	// Cache usage
	var cacheBytes int64
	if local, err := s.Storage.Local(cfg); err == nil {
		if _, total, err := local.Entries(); err == nil {
			cacheBytes = total
		}
	}

	// Sync job stats (last 24h)
	var queued, running, success24h, failed24h int
	var lastJobAt string
	cutoff := time.Now().UTC().Add(-24 * time.Hour).Format("2006-01-02 15:04:05")
	_ = s.DB.Read.QueryRowContext(ctx, `SELECT
		coalesce(sum(CASE WHEN status='queued' THEN 1 ELSE 0 END), 0),
		coalesce(sum(CASE WHEN status='running' THEN 1 ELSE 0 END), 0),
		coalesce(sum(CASE WHEN status='success' AND created_at >= ? THEN 1 ELSE 0 END), 0),
		coalesce(sum(CASE WHEN status='failed' AND created_at >= ? THEN 1 ELSE 0 END), 0),
		coalesce(max(created_at), '')
		FROM sync_jobs`, cutoff, cutoff).Scan(&queued, &running, &success24h, &failed24h, &lastJobAt)

	// Storage providers summary
	type providerSummary struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		Enabled     bool   `json:"enabled"`
		Domain      string `json:"domain,omitempty"`
		CDNAuthMode string `json:"cdn_auth_mode,omitempty"`
	}
	providers := make([]providerSummary, 0, len(cfg.StorageProviders))
	for id, p := range cfg.StorageProviders {
		providers = append(providers, providerSummary{
			ID:          id,
			Type:        p.Type,
			Enabled:     p.Enabled,
			Domain:      p.Domain,
			CDNAuthMode: p.CDNAuthMode,
		})
	}
	sort.Slice(providers, func(i, j int) bool { return providers[i].ID < providers[j].ID })

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	now := time.Now().UTC()

	// 30-day daily metrics trend
	type dayPoint struct {
		Day          string `json:"day"`
		Downloads    int64  `json:"downloads"`
		OSSDownloads int64  `json:"oss_downloads"`
		Updates      int64  `json:"updates"`
	}
	days := 30
	if q := c.Query("days"); q == "7" {
		days = 7
	}
	dayMap := make(map[string]*dayPoint, days)
	trends := make([]dayPoint, 0, days)
	for i := days - 1; i >= 0; i-- {
		d := now.AddDate(0, 0, -i).Format(time.DateOnly)
		p := dayPoint{Day: d}
		trends = append(trends, p)
	}
	for i := range trends {
		dayMap[trends[i].Day] = &trends[i]
	}
	startDay := trends[0].Day
	if mRows, err := s.DB.Read.QueryContext(ctx, `SELECT day, metric, count FROM daily_metrics WHERE day >= ?`, startDay); err == nil {
		for mRows.Next() {
			var day, metric string
			var cnt int64
			if mRows.Scan(&day, &metric, &cnt) == nil {
				if pt, ok := dayMap[day]; ok {
					switch metric {
					case "downloads":
						pt.Downloads = cnt
					case "oss_downloads":
						pt.OSSDownloads = cnt
					case "updates":
						pt.Updates = cnt
					}
				}
			}
		}
		mRows.Close()
	}

	// Top downloaded release assets
	type topAsset struct {
		AppID     string `json:"app_id"`
		FileName  string `json:"file_name"`
		Platform  string `json:"platform"`
		Arch      string `json:"arch"`
		Storage   string `json:"storage_provider"`
		Downloads int64  `json:"download_count"`
	}
	topAssets := []topAsset{}
	if tRows, err := s.DB.Read.QueryContext(ctx, `SELECT a.app_id, a.file_name, a.platform, a.arch, a.storage_provider, a.download_count
		FROM release_assets a JOIN releases r ON r.id=a.release_id
		WHERE r.retention_pruned=0 AND a.download_count > 0
		ORDER BY a.download_count DESC LIMIT 10`); err == nil {
		for tRows.Next() {
			var item topAsset
			if tRows.Scan(&item.AppID, &item.FileName, &item.Platform, &item.Arch, &item.Storage, &item.Downloads) == nil {
				topAssets = append(topAssets, item)
			}
		}
		tRows.Close()
	}

	var sslStatuses []monitor.SSLStatus
	var recentProbes []monitor.ProbeRecord
	var rateTotal int
	var rateTop []monitor.RateLimitIPStat
	var blacklist []monitor.BlacklistEntry
	if s.Monitor != nil {
		sslStatuses = s.Monitor.CheckAllSSL(ctx, s.Env.PublicURL, cfg, false)
		recentProbes, _ = s.Monitor.RecentProbes(ctx, 30)
		rateTotal, rateTop = s.Monitor.RateLimitSummary()
		blacklist, _ = s.Monitor.ListBlacklist(ctx)
	}
	if sslStatuses == nil {
		sslStatuses = []monitor.SSLStatus{}
	}
	if recentProbes == nil {
		recentProbes = []monitor.ProbeRecord{}
	}
	if rateTop == nil {
		rateTop = []monitor.RateLimitIPStat{}
	}
	if blacklist == nil {
		blacklist = []monitor.BlacklistEntry{}
	}

	Success(c, http.StatusOK, gin.H{
		"version": gin.H{
			"current":        version.Version,
			"commit":         version.Commit,
			"build_time":     version.BuildTime,
			"repo":           version.Repo,
			"go_version":     runtime.Version(),
			"os":             runtime.GOOS,
			"arch":           runtime.GOARCH,
			"started_at":     version.StartedAt.Format(time.RFC3339),
			"uptime_seconds": int64(now.Sub(version.StartedAt).Seconds()),
		},
		"runtime": gin.H{
			"goroutines":       runtime.NumGoroutine(),
			"mem_alloc_bytes":  mem.Alloc,
			"mem_sys_bytes":    mem.Sys,
			"heap_inuse_bytes": mem.HeapInuse,
			"num_gc":           mem.NumGC,
		},
		"database": gin.H{
			"status":         dbStatus,
			"latency_ms":     dbLatencyMs,
			"size_bytes":     dbSize,
			"wal_size_bytes": walSize,
		},
		"cache": gin.H{
			"bytes":     cacheBytes,
			"max_bytes": cfg.StoragePolicy.LocalCacheMaxMB * config.MiB,
		},
		"sync": gin.H{
			"queued":      queued,
			"running":     running,
			"success_24h": success24h,
			"failed_24h":  failed24h,
			"last_job_at": lastJobAt,
		},
		"storage_providers": providers,
		"trends":            trends,
		"top_assets":        topAssets,
		"ssl":               sslStatuses,
		"probes":            recentProbes,
		"security": gin.H{
			"rate_limited_24h": rateTotal,
			"rate_limited_ips": rateTop,
			"blacklist_count":  len(blacklist),
		},
		"checked_at": now.Format(time.RFC3339),
	})
}

func (s *Server) systemSSLCheck(c *gin.Context) {
	if s.Monitor == nil {
		Success(c, http.StatusOK, []monitor.SSLStatus{})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	results := s.Monitor.CheckAllSSL(ctx, s.Env.PublicURL, s.Config.Get(), true)
	Success(c, http.StatusOK, results)
}

func (s *Server) systemProbeAll(c *gin.Context) {
	cfg := s.Config.Get()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	results := s.ProbeRemoteProviders(ctx, cfg)
	Success(c, http.StatusOK, results)
}

func (s *Server) ProbeRemoteProviders(ctx context.Context, cfg *config.Config) []monitor.ProbeRecord {
	out := []monitor.ProbeRecord{}
	ids := make([]string, 0, len(cfg.StorageProviders))
	for id, p := range cfg.StorageProviders {
		if p.Enabled && p.Type != "local" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		p, err := s.Storage.Get(cfg, id)
		if err != nil {
			if s.Monitor != nil {
				s.Monitor.RecordProbe(ctx, id, false, 0, err.Error())
			}
			out = append(out, monitor.ProbeRecord{ProviderID: id, OK: false, ErrorMessage: err.Error(), CheckedAt: time.Now().UTC()})
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		latency, perr := p.HealthCheck(pctx)
		cancel()
		errMsg := ""
		if perr != nil {
			errMsg = perr.Error()
		}
		if s.Monitor != nil {
			s.Monitor.RecordProbe(ctx, id, perr == nil, latency.Milliseconds(), errMsg)
		}
		out = append(out, monitor.ProbeRecord{
			ProviderID: id, OK: perr == nil, LatencyMs: latency.Milliseconds(), ErrorMessage: errMsg, CheckedAt: time.Now().UTC(),
		})
	}
	return out
}

func (s *Server) alertChannels(c *gin.Context) {
	if s.Monitor == nil {
		Success(c, http.StatusOK, []monitor.AlertChannel{})
		return
	}
	items, err := s.Monitor.ListChannels(c.Request.Context())
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, items)
}

func (s *Server) createAlertChannel(c *gin.Context) {
	var in struct {
		Name       string   `json:"name"`
		Kind       string   `json:"kind"`
		WebhookURL string   `json:"webhook_url"`
		Events     []string `json:"events"`
		Enabled    *bool    `json:"enabled"`
	}
	if !decode(c, &in, 8<<10, false) {
		return
	}
	enabled := in.Enabled == nil || *in.Enabled
	item, err := s.Monitor.CreateChannel(c.Request.Context(), in.Name, in.Kind, in.WebhookURL, in.Events, enabled)
	if err != nil {
		invalid(c, err.Error())
		return
	}
	Success(c, http.StatusCreated, item)
}

func (s *Server) updateAlertChannel(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		invalid(c, "invalid alert channel id")
		return
	}
	var in struct {
		Name       string   `json:"name"`
		Kind       string   `json:"kind"`
		WebhookURL string   `json:"webhook_url"`
		Events     []string `json:"events"`
		Enabled    *bool    `json:"enabled"`
	}
	if !decode(c, &in, 8<<10, false) {
		return
	}
	enabled := in.Enabled == nil || *in.Enabled
	if err := s.Monitor.UpdateChannel(c.Request.Context(), id, in.Name, in.Kind, in.WebhookURL, in.Events, enabled); err != nil {
		invalid(c, err.Error())
		return
	}
	Success(c, http.StatusOK, gin.H{"id": id})
}

func (s *Server) deleteAlertChannel(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		invalid(c, "invalid alert channel id")
		return
	}
	if err := s.Monitor.DeleteChannel(c.Request.Context(), id); err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"deleted": id})
}

func (s *Server) testAlertChannel(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		invalid(c, "invalid alert channel id")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	if err := s.Monitor.TestChannel(ctx, id); err != nil {
		Success(c, http.StatusOK, gin.H{"ok": false, "error": err.Error()})
		return
	}
	Success(c, http.StatusOK, gin.H{"ok": true, "error": ""})
}

func (s *Server) ipBlacklist(c *gin.Context) {
	if s.Monitor == nil {
		Success(c, http.StatusOK, []monitor.BlacklistEntry{})
		return
	}
	items, err := s.Monitor.ListBlacklist(c.Request.Context())
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, items)
}

func (s *Server) blockIP(c *gin.Context) {
	var in struct {
		IP       string `json:"ip"`
		Reason   string `json:"reason"`
		TTLHours int    `json:"ttl_hours"`
	}
	if !decode(c, &in, 4<<10, false) {
		return
	}
	entry, err := s.Monitor.BlockIP(c.Request.Context(), in.IP, in.Reason, in.TTLHours)
	if err != nil {
		invalid(c, err.Error())
		return
	}
	Success(c, http.StatusOK, entry)
}

func (s *Server) unblockIP(c *gin.Context) {
	ip := strings.TrimSpace(c.Query("ip"))
	if ip == "" {
		var in struct {
			IP string `json:"ip"`
		}
		if !decode(c, &in, 4<<10, false) {
			return
		}
		ip = strings.TrimSpace(in.IP)
	}
	if ip == "" {
		invalid(c, "ip is required")
		return
	}
	if err := s.Monitor.UnblockIP(c.Request.Context(), ip); err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"unblocked": ip})
}

func (s *Server) systemVersionCheck(c *gin.Context) {
	force := c.Query("force") == "1" || c.Query("force") == "true"

	versionCheckCache.mu.Lock()
	if !force && !versionCheckCache.checkedAt.IsZero() && time.Since(versionCheckCache.checkedAt) < 10*time.Minute {
		cached := versionCheckCache.result
		versionCheckCache.mu.Unlock()
		Success(c, http.StatusOK, cached)
		return
	}
	versionCheckCache.mu.Unlock()

	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()

	res := fetchLatestShipHubVersion(ctx, version.Repo, version.Version, s.Env.GitHubToken)

	versionCheckCache.mu.Lock()
	versionCheckCache.checkedAt = time.Now()
	versionCheckCache.result = res
	versionCheckCache.mu.Unlock()

	Success(c, http.StatusOK, res)
}

func fetchLatestShipHubVersion(ctx context.Context, repo, current, token string) versionCheckResult {
	now := time.Now().UTC().Format(time.RFC3339)
	res := versionCheckResult{
		CurrentVersion: current,
		CheckedAt:      now,
	}
	if repo == "" {
		res.Error = "未配置上游仓库"
		return res
	}
	client := &http.Client{Timeout: 8 * time.Second}
	doGet := func(endpoint string) ([]byte, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "ShipHub-VersionCheck")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		return body, resp.StatusCode, err
	}

	// 1. Try GitHub latest release first.
	body, status, err := doGet(fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo))
	if err == nil && status == http.StatusOK {
		var rel struct {
			TagName     string `json:"tag_name"`
			HTMLURL     string `json:"html_url"`
			PublishedAt string `json:"published_at"`
			Body        string `json:"body"`
		}
		if json.Unmarshal(body, &rel) == nil && rel.TagName != "" {
			res.LatestVersion = rel.TagName
			res.ReleaseURL = rel.HTMLURL
			res.PublishedAt = rel.PublishedAt
			if len(rel.Body) > 600 {
				res.Notes = rel.Body[:600] + "…"
			} else {
				res.Notes = rel.Body
			}
			res.HasUpdate = isNewerVersion(current, rel.TagName)
			return res
		}
	}

	// 2. Fallback to GitHub tags (when releases are not created and only tags trigger Docker publish).
	body, status, err = doGet(fmt.Sprintf("https://api.github.com/repos/%s/tags?per_page=20", repo))
	if err != nil {
		res.Error = "无法连接到 GitHub 检查更新"
		return res
	}
	if status != http.StatusOK {
		res.Error = fmt.Sprintf("GitHub 返回 HTTP %d", status)
		return res
	}
	var tags []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &tags); err != nil {
		res.Error = "解析上游标签失败"
		return res
	}
	var bestVer *semver.Version
	var bestTag string
	for _, t := range tags {
		v, err := semver.NewVersion(strings.TrimPrefix(strings.TrimSpace(t.Name), "v"))
		if err != nil {
			continue
		}
		if bestVer == nil || v.GreaterThan(bestVer) {
			bestVer = v
			bestTag = t.Name
		}
	}
	if bestTag == "" {
		res.Error = "未找到可用的 SemVer 版本标签"
		return res
	}
	res.LatestVersion = bestTag
	res.ReleaseURL = fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, bestTag)
	res.HasUpdate = isNewerVersion(current, bestTag)
	return res
}

func isNewerVersion(current, latest string) bool {
	if latest == "" {
		return false
	}
	lv, err := semver.NewVersion(strings.TrimPrefix(strings.TrimSpace(latest), "v"))
	if err != nil {
		return false
	}
	cv, err := semver.NewVersion(strings.TrimPrefix(strings.TrimSpace(current), "v"))
	if err != nil {
		// e.g. "dev" build: do not report false update unless user compares manually, or treat as non-semver.
		return false
	}
	return lv.GreaterThan(cv)
}
