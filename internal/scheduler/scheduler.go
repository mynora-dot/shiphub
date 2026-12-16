package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"shiphub/internal/db"
)

type Task struct {
	Target    string
	Kind      string
	Trigger   string
	ReleaseID int64  `json:"release_id,omitempty"`
	Action    string `json:"action,omitempty"`
	Repo      string `json:"repo,omitempty"`
}

type Receipt struct {
	Delivery string
	Event    string
	Repo     string
	Action   string
}

type Scheduler struct {
	DB         *db.DB
	Run        func(context.Context, Task) (string, error)
	Report     *slog.Logger
	JobTimeout time.Duration
	wake       chan struct{}
	wg         sync.WaitGroup

	progressMu sync.RWMutex
	progress   map[int64]Progress
}

func New(database *db.DB, report *slog.Logger) *Scheduler {
	return &Scheduler{
		DB:       database,
		Report:   report,
		wake:     make(chan struct{}, 1),
		progress: make(map[int64]Progress),
	}
}

func (s *Scheduler) setProgress(id int64, p Progress) {
	s.progressMu.Lock()
	if s.progress == nil {
		s.progress = make(map[int64]Progress)
	}
	s.progress[id] = p
	s.progressMu.Unlock()
}

func (s *Scheduler) clearProgress(id int64) {
	s.progressMu.Lock()
	delete(s.progress, id)
	s.progressMu.Unlock()
}

func (s *Scheduler) getProgress(id int64) *Progress {
	s.progressMu.RLock()
	p, ok := s.progress[id]
	s.progressMu.RUnlock()
	if !ok {
		return nil
	}
	cp := p
	return &cp
}

func (s *Scheduler) Start(ctx context.Context, workers int) error {
	if s.JobTimeout <= 0 {
		s.JobTimeout = 2 * time.Hour
	}
	if _, err := s.DB.Write.ExecContext(ctx, `UPDATE sync_jobs SET status='queued',started_at=NULL
		WHERE status='running'`); err != nil {
		return err
	}
	for range workers {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.work(ctx)
		}()
	}
	return nil
}

func (s *Scheduler) Wait() { s.wg.Wait() }

func (s *Scheduler) wakeWorker() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Scheduler) Enqueue(ctx context.Context, tasks []Task, receipt *Receipt) ([]int64, error) {
	ids := []int64{}
	if len(tasks) == 0 && receipt == nil {
		return ids, nil
	}
	tx, err := s.DB.Write.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if receipt != nil {
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO webhook_receipts(delivery,event,repository,action,jobs)
			VALUES(?,?,?,?,?)`, receipt.Delivery, receipt.Event, receipt.Repo, receipt.Action, len(tasks))
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return ids, err
		}
	}
	for _, task := range tasks {
		event, err := json.Marshal(task)
		if err != nil {
			return nil, err
		}
		var id int64
		err = tx.QueryRowContext(ctx, `SELECT id FROM sync_jobs WHERE status='queued' AND target_id=?
			AND job_type=? AND event_json=?`, task.Target, task.Kind, string(event)).Scan(&id)
		if err == sql.ErrNoRows {
			err = tx.QueryRowContext(ctx, `INSERT INTO sync_jobs(target_id,job_type,trigger_source,event_json,status)
				VALUES (?,?,?,?,'queued') RETURNING id`, task.Target, task.Kind, task.Trigger, string(event)).Scan(&id)
		}
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.wakeWorker()
	return ids, nil
}

func (s *Scheduler) work(ctx context.Context) {
	timer := time.NewTicker(1500 * time.Millisecond)
	defer timer.Stop()
	for ctx.Err() == nil {
		// Let the short UPDATE RETURNING finish before shutdown. Interrupting a
		// statement while the SQLite driver creates its rows can retain its
		// file handle. SQLite's busy timeout bounds lock contention.
		id, task, err := s.claim(context.WithoutCancel(ctx))
		if err == nil {
			if err := ctx.Err(); err != nil {
				s.finish(ctx, id, "", err)
				return
			}
			s.wakeWorker()
			jobCtx, cancel := context.WithTimeout(ctx, s.JobTimeout)
			jobCtx = WithProgress(jobCtx, func(p Progress) {
				s.setProgress(id, p)
			})
			s.setProgress(id, Progress{
				Stage:     "准备同步",
				UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			})
			summary, err := s.run(jobCtx, task)
			if jobCtx.Err() == context.DeadlineExceeded && err != nil {
				err = fmt.Errorf("sync timeout after %s: %w", s.JobTimeout, err)
			}
			cancel()
			s.clearProgress(id)
			s.finish(ctx, id, summary, err)
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			s.Report.Error("claim sync job failed", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-timer.C:
		}
	}
}

func (s *Scheduler) claim(ctx context.Context) (int64, Task, error) {
	var id int64
	var task Task
	var data string
	err := s.DB.Write.QueryRowContext(ctx, `UPDATE sync_jobs SET status='running', started_at=CURRENT_TIMESTAMP WHERE id=(
		SELECT pending.id FROM sync_jobs pending WHERE pending.status='queued'
		AND NOT EXISTS (SELECT 1 FROM sync_jobs current WHERE current.status='running' AND current.target_id=pending.target_id)
		ORDER BY pending.id LIMIT 1) RETURNING id,event_json,target_id,job_type,trigger_source`).
		Scan(&id, &data, &task.Target, &task.Kind, &task.Trigger)
	if err == nil {
		if decodeErr := json.Unmarshal([]byte(data), &task); decodeErr != nil {
			s.finish(ctx, id, "", errors.New("invalid queued event"))
			return 0, Task{}, decodeErr
		}
	}
	return id, task, err
}

func (s *Scheduler) run(ctx context.Context, task Task) (summary string, result error) {
	defer func() {
		if recover() != nil {
			result = errors.New("synchronization worker panic")
		}
	}()
	return s.Run(ctx, task)
}

func (s *Scheduler) finish(parent context.Context, id int64, summary string, failure error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	status, message := "success", ""
	if failure != nil {
		status, message = "failed", failure.Error()
		runes := []rune(message)
		if len(runes) > 1000 {
			message = string(runes[:1000])
		}
	}
	if parent.Err() != nil && errors.Is(failure, context.Canceled) {
		status = "queued"
	}
	if _, err := s.DB.Write.ExecContext(ctx, `UPDATE sync_jobs SET finished_at=CURRENT_TIMESTAMP,
		status=?,summary=?,error_message=? WHERE id=?`, status, summary, message, id); err != nil {
		s.Report.Error("finish sync job failed", "job_id", id, "error", err)
	}
}

type Job struct {
	ID       int64      `json:"id"`
	Target   string     `json:"target_id"`
	Kind     string     `json:"job_type"`
	Trigger  string     `json:"trigger_source"`
	Status   string     `json:"status"`
	Summary  string     `json:"summary"`
	Error    string     `json:"error_message"`
	Progress *Progress  `json:"progress,omitempty"`
	Created  time.Time  `json:"created_at"`
	Started  *time.Time `json:"started_at"`
	Finished *time.Time `json:"finished_at"`
}

func (s *Scheduler) Jobs(ctx context.Context, target string, limit, offset int) ([]Job, int, error) {
	const condition = ` FROM sync_jobs WHERE (?='' OR target_id=?)`
	var total int
	if err := s.DB.Read.QueryRowContext(ctx, `SELECT count(*)`+condition, target, target).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT id,target_id,job_type,trigger_source,status,summary,error_message,
		created_at,started_at,finished_at`+condition+` ORDER BY id DESC LIMIT ? OFFSET ?`, target, target, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	result := []Job{}
	for rows.Next() {
		var job Job
		if err := rows.Scan(&job.ID, &job.Target, &job.Kind, &job.Trigger, &job.Status, &job.Summary, &job.Error,
			&job.Created, &job.Started, &job.Finished); err != nil {
			return nil, 0, err
		}
		if job.Status == "running" {
			job.Progress = s.getProgress(job.ID)
		}
		result = append(result, job)
	}
	return result, total, rows.Err()
}

type Webhook struct {
	Delivery string    `json:"delivery"`
	Event    string    `json:"event"`
	Repo     string    `json:"repository"`
	Action   string    `json:"action"`
	Jobs     int       `json:"jobs"`
	Created  time.Time `json:"created_at"`
}

func (s *Scheduler) Webhooks(ctx context.Context, limit, offset int) ([]Webhook, error) {
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT delivery,event,repository,action,jobs,created_at FROM webhook_receipts
		ORDER BY rowid DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Webhook{}
	for rows.Next() {
		var event Webhook
		if err := rows.Scan(&event.Delivery, &event.Event, &event.Repo, &event.Action, &event.Jobs, &event.Created); err != nil {
			return nil, err
		}
		result = append(result, event)
	}
	return result, rows.Err()
}

func ValidateKind(kind string) error {
	switch kind {
	case "full", "release", "store_assets", "docs":
		return nil
	default:
		return fmt.Errorf("invalid job_type")
	}
}

func Summaries(values []string) string { return strings.Join(values, "; ") }
