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

var cacheSizeCache struct {
	mu        sync.Mutex
	checkedAt time.Time
	bytes     int64
}

func (s *Server) cachedLocalBytes(cfg *config.Config) int64 {
	cacheSizeCache.mu.Lock()
	if !cacheSizeCache.checkedAt.IsZero() && time.Since(cacheSizeCache.checkedAt) < 15*time.Second {
		b := cacheSizeCache.bytes
		cacheSizeCache.mu.Unlock()
		return b
	}
	cacheSizeCache.mu.Unlock()

	var cacheBytes int64
	if local, err := s.Storage.Local(cfg); err == nil {
		if _, total, err := local.Entries(); err == nil {
			cacheBytes = total
		}
	}
	cacheSizeCache.mu.Lock()
	cacheSizeCache.bytes = cacheBytes
	cacheSizeCache.checkedAt = time.Now()
	cacheSizeCache.mu.Unlock()
	return cacheBytes
}

func (s *Server) systemMonitor(c *gin.Context) {
	ctx := c.Request.Context()
	if s.Metrics != nil {
		_ = s.Metrics.Flush(ctx)
	}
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

	// Cache usage (cached 15s to avoid repeated directory walks during polling)
	cacheBytes := s.cachedLocalBytes(cfg)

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

	// 7/30-day daily metrics trend (counts & traffic bytes)
	type dayPoint struct {
		Day                string `json:"day"`
		Downloads          int64  `json:"downloads"`
		OSSDownloads       int64  `json:"oss_downloads"`
		Updates            int64  `json:"updates"`
		DownloadBytes      int64  `json:"download_bytes"`
		OSSDownloadBytes   int64  `json:"oss_download_bytes"`
		LocalDownloadBytes int64  `json:"local_download_bytes"`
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
					case "download_bytes":
						pt.DownloadBytes = cnt
					case "oss_download_bytes":
						pt.OSSDownloadBytes = cnt
					}
				}
			}
		}
		mRows.Close()
	}

	var periodBytes, periodOSSBytes int64
	for i := range trends {
		if trends[i].DownloadBytes >= trends[i].OSSDownloadBytes {
			trends[i].LocalDownloadBytes = trends[i].DownloadBytes - trends[i].OSSDownloadBytes
		}
		periodBytes += trends[i].DownloadBytes
		periodOSSBytes += trends[i].OSSDownloadBytes
	}
	periodLocalBytes := max(int64(0), periodBytes-periodOSSBytes)

	var todayBytes, todayOSSBytes int64
	if last := trends[len(trends)-1]; last.Day == now.Format(time.DateOnly) {
		todayBytes = last.DownloadBytes
		todayOSSBytes = last.OSSDownloadBytes
	}
	todayLocalBytes := max(int64(0), todayBytes-todayOSSBytes)

	var totalBytes, totalOSSBytes int64
	_ = s.DB.Read.QueryRowContext(ctx, `SELECT
		coalesce(sum(CASE WHEN metric='download_bytes' THEN count ELSE 0 END), 0),
		coalesce(sum(CASE WHEN metric='oss_download_bytes' THEN count ELSE 0 END), 0)
		FROM daily_metrics`).Scan(&totalBytes, &totalOSSBytes)
	totalLocalBytes := max(int64(0), totalBytes-totalOSSBytes)

	// Top downloaded release assets
	type topAsset struct {
		AppID        string `json:"app_id"`
		FileName     string `json:"file_name"`
		Platform     string `json:"platform"`
		Arch         string `json:"arch"`
		Storage      string `json:"storage_provider"`
		SizeBytes    int64  `json:"size_bytes"`
		Downloads    int64  `json:"download_count"`
		TrafficBytes int64  `json:"traffic_bytes"`
	}
	topAssets := []topAsset{}
	if tRows, err := s.DB.Read.QueryContext(ctx, `SELECT a.app_id, a.file_name, a.platform, a.arch, a.storage_provider, a.size_bytes, a.download_count
		FROM release_assets a JOIN releases r ON r.id=a.release_id
		WHERE r.retention_pruned=0 AND a.download_count > 0
		ORDER BY a.download_count DESC LIMIT 10`); err == nil {
		for tRows.Next() {
			var item topAsset
			if tRows.Scan(&item.AppID, &item.FileName, &item.Platform, &item.Arch, &item.Storage, &item.SizeBytes, &item.Downloads) == nil {
				item.TrafficBytes = item.SizeBytes * item.Downloads
				topAssets = append(topAssets, item)
			}
		}
		tRows.Close()
	}

	var sslStatuses []monitor.SSLStatus
	var recentProbes []monitor.ProbeRecord
	var probeSummary []monitor.ProbeSummary
	var topIPs []monitor.IPTrafficStat
	var rateTotal int
	var rateTop []monitor.RateLimitIPStat
	var blacklist []monitor.BlacklistEntry
	if s.Monitor != nil {
		_ = s.Monitor.FlushIPTraffic(ctx)
		sslStatuses = s.Monitor.CachedSSL(s.Env.PublicURL, cfg)
		recentProbes, _ = s.Monitor.RecentProbes(ctx, 50)
		probeSummary, _ = s.Monitor.ProviderProbeSummaries(ctx)
		topIPs, _ = s.Monitor.TopIPTraffic(ctx, days, 20)
		rateTotal, rateTop = s.Monitor.RateLimitSummary()
		blacklist, _ = s.Monitor.ListBlacklist(ctx)
	}
	if sslStatuses == nil {
		sslStatuses = []monitor.SSLStatus{}
	}
	if recentProbes == nil {
		recentProbes = []monitor.ProbeRecord{}
	}
	if probeSummary == nil {
		probeSummary = []monitor.ProbeSummary{}
	}
	if topIPs == nil {
		topIPs = []monitor.IPTrafficStat{}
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
		"traffic": gin.H{
			"today_bytes":        todayBytes,
			"today_oss_bytes":    todayOSSBytes,
			"today_local_bytes":  todayLocalBytes,
			"period_bytes":       periodBytes,
			"period_oss_bytes":   periodOSSBytes,
			"period_local_bytes": periodLocalBytes,
			"total_bytes":        totalBytes,
			"total_oss_bytes":    totalOSSBytes,
			"total_local_bytes":  totalLocalBytes,
		},
		"storage_providers": providers,
		"trends":            trends,
		"top_assets":        topAssets,
		"top_ips":           topIPs,
		"ssl":               sslStatuses,
		"probes":            recentProbes,
		"probe_summary":     probeSummary,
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
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Minute)
	defer cancel()
	results := s.ProbeRemoteProviders(ctx, cfg)
	Success(c, http.StatusOK, results)
}

const providerProbeTimeout = 30 * time.Second

func (s *Server) ProbeRemoteProviders(ctx context.Context, cfg *config.Config) []monitor.ProbeRecord {
	ids := make([]string, 0, len(cfg.StorageProviders))
	for id, p := range cfg.StorageProviders {
		if p.Enabled && p.Type != "local" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := make([]monitor.ProbeRecord, len(ids))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, id := range ids {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return out[:i]
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			var latency time.Duration
			p, err := s.Storage.Get(cfg, id)
			if err == nil {
				pctx, cancel := context.WithTimeout(ctx, providerProbeTimeout)
				latency, err = p.HealthCheck(pctx)
				cancel()
			}
			record := monitor.ProbeRecord{ProviderID: id, OK: err == nil, LatencyMs: latency.Milliseconds(), CheckedAt: time.Now().UTC()}
			if err != nil {
				record.ErrorMessage = err.Error()
			}
			if s.Monitor != nil && ctx.Err() == nil {
				s.Monitor.RecordProbe(ctx, id, record.OK, record.LatencyMs, record.ErrorMessage)
			}
			out[i] = record
		}()
	}
	wg.Wait()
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

	res := fetchLatestShipHubVersion(ctx, "https://api.github.com", version.Repo, version.Version, s.Env.GitHubToken)

	if res.Error == "" {
		versionCheckCache.mu.Lock()
		versionCheckCache.checkedAt = time.Now()
		versionCheckCache.result = res
		versionCheckCache.mu.Unlock()
	}

	Success(c, http.StatusOK, res)
}

func fetchLatestShipHubVersion(ctx context.Context, base, repo, current, token string) versionCheckResult {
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
	token = strings.TrimSpace(token)
	get := func(endpoint string) ([]byte, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/repos/"+repo+endpoint, nil)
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
	// A token for managed repositories may be stale or scoped to another repo.
	// Retry public ShipHub metadata anonymously, including any subsequent tag lookup.
	doGet := func(endpoint string) ([]byte, int, error) {
		body, status, err := get(endpoint)
		if token != "" && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
			token = ""
			return get(endpoint)
		}
		return body, status, err
	}

	// 1. Try GitHub latest release first.
	body, status, err := doGet("/releases/latest")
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
	body, status, err = doGet("/tags?per_page=20")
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
