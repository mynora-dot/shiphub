package update

import (
	"context"
	"errors"
	"strings"
	"time"
)

var ErrDevice = errors.New("device_id must contain 1–256 bytes or note is too long")

type Device struct {
	ID      int64     `json:"id"`
	AppID   string    `json:"app_id"`
	Device  string    `json:"device_id"`
	Note    string    `json:"note"`
	Created time.Time `json:"created_at"`
}

func validDevice(id string) bool {
	return len(id) > 0 && len(id) <= 256 && id == strings.TrimSpace(id) && !strings.ContainsAny(id, "\x00\r\n\t")
}

func (s *Service) Whitelist(ctx context.Context, id string) ([]Device, error) {
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT id,device_id,note,created_at FROM beta_whitelist WHERE app_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Device{}
	for rows.Next() {
		item := Device{AppID: id}
		if err := rows.Scan(&item.ID, &item.Device, &item.Note, &item.Created); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Service) AllowDevice(ctx context.Context, app, id, note string) (Device, error) {
	item := Device{AppID: app, Device: id, Note: note}
	if !validDevice(id) || len(note) > 1000 {
		return item, ErrDevice
	}
	err := s.DB.Write.QueryRowContext(ctx, `INSERT INTO beta_whitelist(app_id,device_id,note) VALUES(?,?,?)
		ON CONFLICT(app_id,device_id) DO UPDATE SET note=excluded.note RETURNING id,created_at`, app, id, note).
		Scan(&item.ID, &item.Created)
	return item, err
}

func (s *Service) RemoveDevice(ctx context.Context, app, id string) error {
	if !validDevice(id) {
		return ErrDevice
	}
	_, err := s.DB.Write.ExecContext(ctx, `DELETE FROM beta_whitelist WHERE app_id=? AND device_id=?`, app, id)
	return err
}
