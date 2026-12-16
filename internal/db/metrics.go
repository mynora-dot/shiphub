package db

import (
	"context"
	"sync"
	"time"
)

type Metrics struct {
	db     *DB
	mu     sync.Mutex
	counts map[metric]int64
}

type metric struct {
	day  string
	kind string
	id   int64
}

func NewMetrics(db *DB) *Metrics {
	return &Metrics{db: db, counts: make(map[metric]int64)}
}

func (m *Metrics) Count(kind string, id int64) {
	m.Add(kind, id, 1)
}

func (m *Metrics) Add(kind string, id int64, delta int64) {
	if delta <= 0 {
		return
	}
	m.mu.Lock()
	m.counts[metric{time.Now().UTC().Format(time.DateOnly), kind, id}] += delta
	m.mu.Unlock()
}

func (m *Metrics) Flush(ctx context.Context) error {
	m.mu.Lock()
	counts := m.counts
	m.counts = make(map[metric]int64)
	m.mu.Unlock()
	if len(counts) == 0 {
		return nil
	}
	err := m.write(ctx, counts)
	if err != nil {
		m.mu.Lock()
		for entry, count := range counts {
			m.counts[entry] += count
		}
		m.mu.Unlock()
	}
	return err
}

func (m *Metrics) write(ctx context.Context, counts map[metric]int64) error {
	tx, err := m.db.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	daily := make(map[metric]int64)
	for entry, count := range counts {
		var sql string
		switch entry.kind {
		case "release":
			sql = `UPDATE release_assets SET download_count=download_count+? WHERE id=?`
		case "store":
			sql = `UPDATE store_assets SET download_count=download_count+? WHERE id=?`
		}
		if sql != "" {
			if _, err := tx.ExecContext(ctx, sql, count, entry.id); err != nil {
				return err
			}
			daily[metric{day: entry.day, kind: "downloads"}] += count
		}
		if entry.kind == "updates" || entry.kind == "oss_downloads" || entry.kind == "download_bytes" || entry.kind == "oss_download_bytes" {
			daily[metric{day: entry.day, kind: entry.kind}] += count
		}
	}
	for entry, count := range daily {
		if _, err := tx.ExecContext(ctx, `INSERT INTO daily_metrics(day,metric,count) VALUES (?,?,?)
			ON CONFLICT(day,metric) DO UPDATE SET count=count+excluded.count`, entry.day, entry.kind, count); err != nil {
			return err
		}
	}
	return tx.Commit()
}
