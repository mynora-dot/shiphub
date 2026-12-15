package crash

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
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

type Group struct {
	Fingerprint string    `json:"fingerprint"`
	AppID       string    `json:"app_id"`
	AppVersion  string    `json:"app_version"`
	Platform    string    `json:"platform"`
	Message     string    `json:"error_message"`
	SampleStack string    `json:"sample_stack"`
	Count       int       `json:"count"`
	FirstSeen   time.Time `json:"first_seen"`
	LastSeen    time.Time `json:"last_seen"`
	Status      string    `json:"status"` // open | resolved | ignored
}

type Service struct{ DB *db.DB }

func Fingerprint(appID, version, platform, message string) string {
	line := strings.TrimSpace(message)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	sum := sha256.Sum256([]byte(appID + "\x00" + version + "\x00" + platform + "\x00" + line))
	return hex.EncodeToString(sum[:16])
}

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

func (s Service) ListGroups(ctx context.Context, appID, statusFilter string) ([]Group, error) {
	statuses := map[string]string{}
	sRows, err := s.DB.Read.QueryContext(ctx, `SELECT fingerprint, status FROM crash_group_status WHERE (?='' OR app_id=?)`, appID, appID)
	if err == nil {
		for sRows.Next() {
			var fp, st string
			if sRows.Scan(&fp, &st) == nil {
				statuses[fp] = st
			}
		}
		sRows.Close()
	}

	rows, err := s.DB.Read.QueryContext(ctx, `SELECT app_id,app_version,platform,error_message,stack_trace,created_at
		FROM crash_reports WHERE (?='' OR app_id=?) ORDER BY created_at DESC, id DESC LIMIT 2000`, appID, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	groups := map[string]*Group{}
	for rows.Next() {
		var aID, ver, plat, msg, stack string
		var created time.Time
		if err := rows.Scan(&aID, &ver, &plat, &msg, &stack, &created); err != nil {
			return nil, err
		}
		fp := Fingerprint(aID, ver, plat, msg)
		g, ok := groups[fp]
		if !ok {
			st := statuses[fp]
			if st == "" {
				st = "open"
			}
			g = &Group{
				Fingerprint: fp,
				AppID:       aID,
				AppVersion:  ver,
				Platform:    plat,
				Message:     msg,
				SampleStack: stack,
				Count:       0,
				FirstSeen:   created,
				LastSeen:    created,
				Status:      st,
			}
			groups[fp] = g
		}
		g.Count++
		if created.Before(g.FirstSeen) {
			g.FirstSeen = created
		}
		if created.After(g.LastSeen) {
			g.LastSeen = created
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]Group, 0, len(groups))
	for _, g := range groups {
		if statusFilter != "" && g.Status != statusFilter {
			continue
		}
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].Count > out[j].Count
		}
		return out[i].LastSeen.After(out[j].LastSeen)
	})
	return out, nil
}

func (s Service) SetGroupStatus(ctx context.Context, fingerprint, appID, status string) error {
	if len(fingerprint) != 32 || (status != "open" && status != "resolved" && status != "ignored") {
		return ErrInvalid
	}
	_, err := s.DB.Write.ExecContext(ctx, `INSERT INTO crash_group_status(fingerprint, app_id, status, updated_at)
		VALUES(?,?,?,CURRENT_TIMESTAMP)
		ON CONFLICT(fingerprint) DO UPDATE SET status=excluded.status, updated_at=CURRENT_TIMESTAMP`,
		fingerprint, appID, status)
	return err
}

func (s Service) Prune(ctx context.Context) error {
	_, err := s.DB.Write.ExecContext(ctx, `DELETE FROM crash_reports WHERE created_at < datetime('now','-30 days')`)
	return err
}
