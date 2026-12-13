package crash

import (
	"context"
	"errors"
	"strings"
	"time"

	"shiphub/internal/config"
	"shiphub/internal/db"
)

const MaxBody = 32 << 10

var ErrInvalid = errors.New("invalid crash fields")

type Report struct {
	AppVersion string `json:"app_version"`
	Platform   string `json:"platform"`
	OSVersion  string `json:"os_version"`
	Message    string `json:"error_message"`
	Stack      string `json:"stack_trace"`
}

type Item struct {
	Report
	ID        int64     `json:"id"`
	AppID     string    `json:"app_id"`
	CreatedAt time.Time `json:"created_at"`
}

type Service struct{ DB *db.DB }

func (s Service) Add(ctx context.Context, id string, in Report) (int64, error) {
	if _, err := config.Version(in.AppVersion); err != nil || len(in.AppVersion) > 100 ||
		!config.Platform(in.Platform) || len(in.OSVersion) > 256 || len(in.Message) > 4096 ||
		strings.TrimSpace(in.Message) == "" || strings.TrimSpace(in.Stack) == "" {
		return 0, ErrInvalid
	}
	var row int64
	err := s.DB.Write.QueryRowContext(ctx, `INSERT INTO crash_reports(app_id,app_version,platform,os_version,error_message,stack_trace)
		VALUES (?,?,?,?,?,?) RETURNING id`, id, in.AppVersion, in.Platform, in.OSVersion, in.Message, in.Stack).Scan(&row)
	return row, err
}

func (s Service) List(ctx context.Context, id string, limit, offset int) ([]Item, int, error) {
	var count int
	const where = ` FROM crash_reports WHERE (?='' OR app_id=?)`
	if err := s.DB.Read.QueryRowContext(ctx, `SELECT count(*)`+where, id, id).Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT id,app_id,app_version,platform,os_version,error_message,stack_trace,created_at`+
		where+` ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`, id, id, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var x Item
		if err := rows.Scan(&x.ID, &x.AppID, &x.AppVersion, &x.Platform, &x.OSVersion, &x.Message, &x.Stack, &x.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, x)
	}
	return out, count, rows.Err()
}

func (s Service) Prune(ctx context.Context) error {
	_, err := s.DB.Write.ExecContext(ctx, `DELETE FROM crash_reports WHERE created_at < datetime('now','-30 days')`)
	return err
}
