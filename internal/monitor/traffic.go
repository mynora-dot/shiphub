package monitor

import (
	"context"
	"strings"
	"time"
)

type IPTrafficStat struct {
	IP         string `json:"ip"`
	Downloads  int64  `json:"downloads"`
	TotalBytes int64  `json:"total_bytes"`
	OSSBytes   int64  `json:"oss_bytes"`
	LocalBytes int64  `json:"local_bytes"`
	LastAppID  string `json:"last_app_id,omitempty"`
	LastFile   string `json:"last_file,omitempty"`
	LastAt     string `json:"last_at"`
	Blocked    bool   `json:"blocked"`
}

type ipTrafficKey struct {
	day string
	ip  string
}

type ipTrafficDelta struct {
	downloads  int64
	totalBytes int64
	ossBytes   int64
	lastAppID  string
	lastFile   string
	lastAt     time.Time
}

// RecordIPTraffic buffers per-IP download traffic in memory for periodic batch flush to SQLite.
func (s *Service) RecordIPTraffic(ip, appID, fileName string, bytes int64, offloaded bool) {
	if s == nil {
		return
	}
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return
	}
	if bytes < 0 {
		bytes = 0
	}
	now := time.Now().UTC()
	key := ipTrafficKey{day: now.Format(time.DateOnly), ip: ip}

	s.trafficMu.Lock()
	if s.trafficBuf == nil {
		s.trafficBuf = make(map[ipTrafficKey]*ipTrafficDelta)
	}
	d := s.trafficBuf[key]
	if d == nil {
		d = &ipTrafficDelta{}
		s.trafficBuf[key] = d
	}
	d.downloads++
	d.totalBytes += bytes
	if offloaded {
		d.ossBytes += bytes
	}
	if appID != "" {
		d.lastAppID = appID
	}
	if fileName != "" {
		d.lastFile = fileName
	}
	d.lastAt = now
	s.trafficMu.Unlock()
}

// FlushIPTraffic persists buffered per-IP traffic deltas into SQLite.
func (s *Service) FlushIPTraffic(ctx context.Context) error {
	if s == nil || s.DB == nil {
		return nil
	}
	s.trafficMu.Lock()
	if len(s.trafficBuf) == 0 {
		s.trafficMu.Unlock()
		return nil
	}
	batch := s.trafficBuf
	s.trafficBuf = make(map[ipTrafficKey]*ipTrafficDelta)
	s.trafficMu.Unlock()

	tx, err := s.DB.Write.BeginTx(ctx, nil)
	if err != nil {
		s.requeueTraffic(batch)
		return err
	}
	defer tx.Rollback()

	for key, d := range batch {
		_, err := tx.ExecContext(ctx, `INSERT INTO ip_traffic_daily(day, ip, downloads, total_bytes, oss_bytes, last_app_id, last_file, last_at)
			VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(day, ip) DO UPDATE SET
				downloads = downloads + excluded.downloads,
				total_bytes = total_bytes + excluded.total_bytes,
				oss_bytes = oss_bytes + excluded.oss_bytes,
				last_app_id = CASE WHEN excluded.last_app_id != '' THEN excluded.last_app_id ELSE last_app_id END,
				last_file = CASE WHEN excluded.last_file != '' THEN excluded.last_file ELSE last_file END,
				last_at = CASE WHEN excluded.last_at > last_at THEN excluded.last_at ELSE last_at END`,
			key.day, key.ip, d.downloads, d.totalBytes, d.ossBytes, d.lastAppID, d.lastFile, d.lastAt.UTC().Format(time.RFC3339))
		if err != nil {
			s.requeueTraffic(batch)
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		s.requeueTraffic(batch)
		return err
	}
	return nil
}

func (s *Service) requeueTraffic(batch map[ipTrafficKey]*ipTrafficDelta) {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()
	if s.trafficBuf == nil {
		s.trafficBuf = make(map[ipTrafficKey]*ipTrafficDelta, len(batch))
	}
	for key, d := range batch {
		cur := s.trafficBuf[key]
		if cur == nil {
			s.trafficBuf[key] = d
			continue
		}
		cur.downloads += d.downloads
		cur.totalBytes += d.totalBytes
		cur.ossBytes += d.ossBytes
		if d.lastAt.After(cur.lastAt) {
			cur.lastAt = d.lastAt
			if d.lastAppID != "" {
				cur.lastAppID = d.lastAppID
			}
			if d.lastFile != "" {
				cur.lastFile = d.lastFile
			}
		}
	}
}

// TopIPTraffic returns the top downloading IPs aggregated over the last `days` days (1, 7, 30, etc.).
func (s *Service) TopIPTraffic(ctx context.Context, days, limit int) ([]IPTrafficStat, error) {
	if s == nil || s.DB == nil {
		return []IPTrafficStat{}, nil
	}
	if days <= 0 {
		days = 7
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	startDay := time.Now().UTC().AddDate(0, 0, -(days - 1)).Format(time.DateOnly)
	rows, err := s.DB.Read.QueryContext(ctx, `
		SELECT agg.ip, agg.downloads, agg.total_bytes, agg.oss_bytes,
			coalesce(latest.last_app_id, ''), coalesce(latest.last_file, ''), agg.last_at
		FROM (
			SELECT ip,
				sum(downloads) AS downloads,
				sum(total_bytes) AS total_bytes,
				sum(oss_bytes) AS oss_bytes,
				max(last_at) AS last_at
			FROM ip_traffic_daily
			WHERE day >= ?
			GROUP BY ip
			ORDER BY total_bytes DESC, downloads DESC
			LIMIT ?
		) agg
		LEFT JOIN ip_traffic_daily latest
			ON latest.ip = agg.ip AND latest.last_at = agg.last_at AND latest.day >= ?
		GROUP BY agg.ip
		ORDER BY agg.total_bytes DESC, agg.downloads DESC`, startDay, limit, startDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []IPTrafficStat{}
	for rows.Next() {
		var item IPTrafficStat
		if err := rows.Scan(&item.IP, &item.Downloads, &item.TotalBytes, &item.OSSBytes, &item.LastAppID, &item.LastFile, &item.LastAt); err != nil {
			return nil, err
		}
		if item.TotalBytes >= item.OSSBytes {
			item.LocalBytes = item.TotalBytes - item.OSSBytes
		}
		item.Blocked = s.IsBlocked(item.IP)
		out = append(out, item)
	}
	return out, rows.Err()
}

// PruneIPTraffic deletes IP traffic rows older than 35 days.
func (s *Service) PruneIPTraffic(ctx context.Context) {
	if s == nil || s.DB == nil {
		return
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -35).Format(time.DateOnly)
	_, _ = s.DB.Write.ExecContext(ctx, `DELETE FROM ip_traffic_daily WHERE day < ?`, cutoff)
}
