package monitor

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"shiphub/internal/config"
)

type ProbeRecord struct {
	ID           int64     `json:"id"`
	ProviderID   string    `json:"provider_id"`
	OK           bool      `json:"ok"`
	LatencyMs    int64     `json:"latency_ms"`
	ErrorMessage string    `json:"error_message,omitempty"`
	CheckedAt    time.Time `json:"checked_at"`
}

type ProbeSummary struct {
	ProviderID      string    `json:"provider_id"`
	LastOK          bool      `json:"last_ok"`
	LastLatencyMs   int64     `json:"last_latency_ms"`
	LastError       string    `json:"last_error,omitempty"`
	LastCheckedAt   time.Time `json:"last_checked_at"`
	OK24h           int       `json:"ok_24h"`
	Total24h        int       `json:"total_24h"`
	AvailabilityPct float64   `json:"availability_pct"`
}

func (s *Service) RecordProbe(ctx context.Context, providerID string, ok bool, latencyMs int64, errMsg string) {
	if s == nil || s.DB == nil {
		return
	}
	flag := 0
	if ok {
		flag = 1
	}
	if len(errMsg) > 500 {
		errMsg = errMsg[:500]
	}
	_, _ = s.DB.Write.ExecContext(ctx, `INSERT INTO probe_history(provider_id, ok, latency_ms, error_message) VALUES(?,?,?,?)`,
		providerID, flag, latencyMs, errMsg)
	if !ok {
		s.Notify(ctx, "cdn_probe_failed", providerID,
			fmt.Sprintf("存储/CDN 探活失败：%s", providerID),
			fmt.Sprintf("驱动 %s 定时探针异常：%s", providerID, errMsg))
	}
}

func (s *Service) RecentProbes(ctx context.Context, limit int) ([]ProbeRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT id, provider_id, ok, latency_ms, error_message, checked_at
		FROM probe_history ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProbeRecord{}
	for rows.Next() {
		var r ProbeRecord
		var ok int
		if err := rows.Scan(&r.ID, &r.ProviderID, &ok, &r.LatencyMs, &r.ErrorMessage, &r.CheckedAt); err != nil {
			return nil, err
		}
		r.OK = ok != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) PruneProbes(ctx context.Context) {
	if s == nil || s.DB == nil {
		return
	}
	_, _ = s.DB.Write.ExecContext(ctx, `DELETE FROM probe_history WHERE checked_at < datetime('now', '-7 days')`)
}

func (s *Service) ProviderProbeSummaries(ctx context.Context) ([]ProbeSummary, error) {
	if s == nil || s.DB == nil {
		return []ProbeSummary{}, nil
	}
	// Latest record per provider + 24h availability stats.
	rows, err := s.DB.Read.QueryContext(ctx, `
		SELECT p.provider_id, p.ok, p.latency_ms, p.error_message, p.checked_at,
			coalesce(s24.ok_cnt, 0), coalesce(s24.total_cnt, 0)
		FROM probe_history p
		JOIN (
			SELECT provider_id, max(id) AS max_id
			FROM probe_history
			GROUP BY provider_id
		) latest ON latest.max_id = p.id
		LEFT JOIN (
			SELECT provider_id,
				sum(CASE WHEN ok = 1 THEN 1 ELSE 0 END) AS ok_cnt,
				count(*) AS total_cnt
			FROM probe_history
			WHERE checked_at >= datetime('now', '-24 hours')
			GROUP BY provider_id
		) s24 ON s24.provider_id = p.provider_id
		ORDER BY p.provider_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProbeSummary{}
	for rows.Next() {
		var item ProbeSummary
		var ok int
		if err := rows.Scan(&item.ProviderID, &ok, &item.LastLatencyMs, &item.LastError, &item.LastCheckedAt, &item.OK24h, &item.Total24h); err != nil {
			return nil, err
		}
		item.LastOK = ok != 0
		if item.Total24h > 0 {
			item.AvailabilityPct = float64(item.OK24h) * 100 / float64(item.Total24h)
		} else if item.LastOK {
			item.AvailabilityPct = 100
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// CachedSSL returns cached SSL statuses without blocking HTTP requests.
// If the cache is stale or empty and targets exist, it triggers a single
// background refresh goroutine.
func (s *Service) CachedSSL(publicURL string, cfg *config.Config) []SSLStatus {
	if s == nil {
		return []SSLStatus{}
	}
	targets := CollectHTTPSHosts(publicURL, cfg)
	if len(targets) == 0 {
		s.mu.Lock()
		s.sslCache = nil
		s.sslAt = time.Now()
		s.mu.Unlock()
		return []SSLStatus{}
	}

	s.mu.Lock()
	cached := make([]SSLStatus, len(s.sslCache))
	copy(cached, s.sslCache)
	stale := s.sslAt.IsZero() || time.Since(s.sslAt) >= 15*time.Minute || len(s.sslCache) == 0
	shouldRefresh := stale && !s.sslChecking
	if shouldRefresh {
		s.sslChecking = true
	}
	s.mu.Unlock()

	if shouldRefresh {
		go func() {
			defer func() {
				s.mu.Lock()
				s.sslChecking = false
				s.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			s.CheckAllSSL(ctx, publicURL, cfg, true)
		}()
	}
	return cached
}

func (s *Service) CheckAllSSL(ctx context.Context, publicURL string, cfg *config.Config, force bool) []SSLStatus {
	s.mu.Lock()
	if !force && !s.sslAt.IsZero() && time.Since(s.sslAt) < 15*time.Minute && len(s.sslCache) > 0 {
		cached := make([]SSLStatus, len(s.sslCache))
		copy(cached, s.sslCache)
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()

	targets := CollectHTTPSHosts(publicURL, cfg)
	results := make([]SSLStatus, len(targets))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, t := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, host, source string) {
			defer wg.Done()
			defer func() { <-sem }()
			res := CheckSSLCert(ctx, host, source)
			results[idx] = res
			if res.Status == "warning" || res.Status == "critical" || res.Status == "expired" {
				s.Notify(ctx, "ssl_expiring", res.Host,
					fmt.Sprintf("SSL 证书即将过期：%s", res.Host),
					fmt.Sprintf("域名 %s 的 TLS 证书仅剩 %d 天到期（到期时间 %s），请及时续签并更新。", res.Host, res.DaysLeft, res.NotAfter))
			}
		}(i, t.Host, t.Source)
	}
	wg.Wait()
	sort.SliceStable(results, func(i, j int) bool { return results[i].Host < results[j].Host })

	s.mu.Lock()
	s.sslCache = results
	s.sslAt = time.Now()
	s.mu.Unlock()
	return results
}
