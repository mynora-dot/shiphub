package monitor

import (
	"context"
	"fmt"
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
	results := make([]SSLStatus, 0, len(targets))
	for _, t := range targets {
		res := CheckSSLCert(ctx, t.Host, t.Source)
		results = append(results, res)
		if res.Status == "warning" || res.Status == "critical" || res.Status == "expired" {
			s.Notify(ctx, "ssl_expiring", res.Host,
				fmt.Sprintf("SSL 证书即将过期：%s", res.Host),
				fmt.Sprintf("域名 %s 的 TLS 证书仅剩 %d 天到期（到期时间 %s），请及时续签并更新。", res.Host, res.DaysLeft, res.NotAfter))
		}
	}

	s.mu.Lock()
	s.sslCache = results
	s.sslAt = time.Now()
	s.mu.Unlock()
	return results
}
