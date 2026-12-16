package monitor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"
)

type BlacklistEntry struct {
	IP        string     `json:"ip"`
	Reason    string     `json:"reason"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type RateLimitIPStat struct {
	IP      string `json:"ip"`
	Count   int    `json:"count"`
	LastAt  string `json:"last_at"`
	Blocked bool   `json:"blocked"`
}

type rateHit struct {
	count  int
	lastAt time.Time
}

func (s *Service) LoadBlacklist(ctx context.Context) error {
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT ip, expires_at FROM ip_blacklist`)
	if err != nil {
		return err
	}
	defer rows.Close()
	next := make(map[string]*time.Time)
	now := time.Now().UTC()
	for rows.Next() {
		var ip string
		var exp *time.Time
		if err := rows.Scan(&ip, &exp); err != nil {
			return err
		}
		if exp != nil && now.After(*exp) {
			continue
		}
		next[ip] = exp
	}
	s.secMu.Lock()
	s.blockedIPs = next
	s.secMu.Unlock()
	return rows.Err()
}

func (s *Service) IsBlocked(ip string) bool {
	if s == nil || ip == "" {
		return false
	}
	s.secMu.RLock()
	exp, ok := s.blockedIPs[ip]
	s.secMu.RUnlock()
	if !ok {
		return false
	}
	if exp != nil && time.Now().UTC().After(*exp) {
		return false
	}
	return true
}

func (s *Service) ListBlacklist(ctx context.Context) ([]BlacklistEntry, error) {
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT ip, reason, expires_at, created_at FROM ip_blacklist
		WHERE expires_at IS NULL OR expires_at > CURRENT_TIMESTAMP
		ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := []BlacklistEntry{}
	for rows.Next() {
		var e BlacklistEntry
		if err := rows.Scan(&e.IP, &e.Reason, &e.ExpiresAt, &e.CreatedAt); err != nil {
			return nil, err
		}
		if e.ExpiresAt != nil && now.After(*e.ExpiresAt) {
			continue
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// PruneSecurity removes expired blacklist rows and stale in-memory rate-limit/cooldown entries.
func (s *Service) PruneSecurity(ctx context.Context) {
	if s == nil {
		return
	}
	now := time.Now().UTC()
	if s.DB != nil {
		_, _ = s.DB.Write.ExecContext(ctx, `DELETE FROM ip_blacklist WHERE expires_at IS NOT NULL AND expires_at <= ?`, now)
	}
	s.secMu.Lock()
	for ip, exp := range s.blockedIPs {
		if exp != nil && now.After(*exp) {
			delete(s.blockedIPs, ip)
		}
	}
	for ip, hit := range s.rateHits {
		if now.Sub(hit.lastAt) > 24*time.Hour {
			delete(s.rateHits, ip)
		}
	}
	s.secMu.Unlock()

	s.mu.Lock()
	for k, t := range s.cooldowns {
		if time.Since(t) > 2*time.Hour {
			delete(s.cooldowns, k)
		}
	}
	s.mu.Unlock()
	s.PruneIPTraffic(ctx)
}

func (s *Service) BlockIP(ctx context.Context, rawIP, reason string, ttlHours int) (BlacklistEntry, error) {
	ip := strings.TrimSpace(rawIP)
	if net.ParseIP(ip) == nil {
		return BlacklistEntry{}, errors.New("invalid IP address")
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 256 {
		reason = reason[:256]
	}
	var exp *time.Time
	if ttlHours > 0 {
		t := time.Now().UTC().Add(time.Duration(ttlHours) * time.Hour)
		exp = &t
	}
	_, err := s.DB.Write.ExecContext(ctx, `INSERT INTO ip_blacklist(ip, reason, expires_at) VALUES(?,?,?)
		ON CONFLICT(ip) DO UPDATE SET reason=excluded.reason, expires_at=excluded.expires_at, created_at=CURRENT_TIMESTAMP`,
		ip, reason, exp)
	if err != nil {
		return BlacklistEntry{}, err
	}
	s.secMu.Lock()
	s.blockedIPs[ip] = exp
	s.secMu.Unlock()
	return BlacklistEntry{IP: ip, Reason: reason, ExpiresAt: exp, CreatedAt: time.Now().UTC()}, nil
}

func (s *Service) UnblockIP(ctx context.Context, rawIP string) error {
	ip := strings.TrimSpace(rawIP)
	_, err := s.DB.Write.ExecContext(ctx, `DELETE FROM ip_blacklist WHERE ip=?`, ip)
	if err != nil {
		return err
	}
	s.secMu.Lock()
	delete(s.blockedIPs, ip)
	s.secMu.Unlock()
	return nil
}

func (s *Service) RecordRateLimit(ip string) {
	if s == nil || ip == "" {
		return
	}
	now := time.Now().UTC()
	s.secMu.Lock()
	if len(s.rateHits) > 4096 {
		for k, v := range s.rateHits {
			if now.Sub(v.lastAt) > 24*time.Hour {
				delete(s.rateHits, k)
			}
		}
	}
	entry := s.rateHits[ip]
	if entry == nil || now.Sub(entry.lastAt) > 24*time.Hour {
		entry = &rateHit{}
		s.rateHits[ip] = entry
	}
	entry.count++
	entry.lastAt = now
	hits := entry.count
	s.secMu.Unlock()

	if hits == 5 || hits == 25 || hits == 100 {
		s.Notify(context.Background(), "rate_limit", ip,
			"触发下载防刷限流告警",
			fmt.Sprintf("客户端 IP %s 近 24 小时已触发 %d 次下载限流（HTTP 429），可在监控中心一键拉黑。", ip, hits))
	}
}

func (s *Service) RateLimitSummary() (total24h int, top []RateLimitIPStat) {
	if s == nil {
		return 0, nil
	}
	now := time.Now().UTC()
	s.secMu.RLock()
	defer s.secMu.RUnlock()
	top = make([]RateLimitIPStat, 0, len(s.rateHits))
	for ip, hit := range s.rateHits {
		if now.Sub(hit.lastAt) > 24*time.Hour {
			continue
		}
		total24h += hit.count
		exp, blocked := s.blockedIPs[ip]
		if blocked && exp != nil && now.After(*exp) {
			blocked = false
		}
		top = append(top, RateLimitIPStat{
			IP:      ip,
			Count:   hit.count,
			LastAt:  hit.lastAt.Format(time.RFC3339),
			Blocked: blocked,
		})
	}
	sort.Slice(top, func(i, j int) bool { return top[i].Count > top[j].Count })
	if len(top) > 15 {
		top = top[:15]
	}
	return total24h, top
}
