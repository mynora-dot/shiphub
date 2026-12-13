package remoteconfig

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"shiphub/internal/db"
)

const MaxBytes = 256 << 10

var ErrInvalid = errors.New("remote config must be a JSON object within 256 KiB")

type Service struct{ DB *db.DB }

type Item struct {
	AppID     string          `json:"app_id"`
	Version   int64           `json:"version"`
	ETag      string          `json:"etag"`
	UpdatedAt time.Time       `json:"updated_at"`
	Data      json.RawMessage `json:"data"`
}

func (s Service) Get(ctx context.Context, id string) (Item, error) {
	item := Item{AppID: id}
	var data string
	err := s.DB.Read.QueryRowContext(ctx, `SELECT config_json,etag,version,updated_at FROM remote_configs WHERE app_id=?`, id).
		Scan(&data, &item.ETag, &item.Version, &item.UpdatedAt)
	item.Data = json.RawMessage(data)
	return item, err
}

func parse(raw []byte) ([]byte, string, error) {
	if len(raw) > MaxBytes || !json.Valid(raw) {
		return nil, "", ErrInvalid
	}
	var data map[string]any
	parser := json.NewDecoder(bytes.NewReader(raw))
	parser.UseNumber()
	if err := parser.Decode(&data); err != nil || data == nil {
		return nil, "", ErrInvalid
	}
	body, err := json.Marshal(data)
	if err != nil || len(body) > MaxBytes {
		return nil, "", ErrInvalid
	}
	return body, fmt.Sprintf(`"%x"`, sha256.Sum256(body)), nil
}

func (s Service) Put(ctx context.Context, id string, raw []byte) (Item, error) {
	body, etag, err := parse(raw)
	if err != nil {
		return Item{}, err
	}
	item := Item{AppID: id, ETag: etag, Data: body}
	err = s.DB.Write.QueryRowContext(ctx, `UPDATE remote_configs SET config_json=?,etag=?,version=version+1,
		updated_at=CURRENT_TIMESTAMP WHERE app_id=? RETURNING version,updated_at`, string(body), etag, id).
		Scan(&item.Version, &item.UpdatedAt)
	return item, err
}

func Matches(header, etag string) bool {
	for _, value := range strings.Split(header, ",") {
		value = strings.TrimPrefix(strings.TrimSpace(value), "W/")
		if value == "*" || value == etag {
			return true
		}
	}
	return false
}
