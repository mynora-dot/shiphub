package monitor

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"shiphub/internal/db"
)

type AlertChannel struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"` // feishu | dingtalk | wecom | bark | webhook
	WebhookURL string     `json:"webhook_url"`
	Events     []string   `json:"events"`
	Enabled    bool       `json:"enabled"`
	LastSentAt *time.Time `json:"last_sent_at,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

var validKinds = []string{"feishu", "dingtalk", "wecom", "bark", "webhook"}
var validEvents = []string{"sync_failed", "ssl_expiring", "cdn_probe_failed", "rate_limit"}

type Service struct {
	DB *db.DB

	mu          sync.Mutex
	cooldowns   map[string]time.Time
	sslCache    []SSLStatus
	sslAt       time.Time
	sslChecking bool

	secMu      sync.RWMutex
	blockedIPs map[string]*time.Time
	rateHits   map[string]*rateHit

	trafficMu  sync.Mutex
	trafficBuf map[ipTrafficKey]*ipTrafficDelta
}

func New(database *db.DB) *Service {
	return &Service{
		DB:         database,
		cooldowns:  make(map[string]time.Time),
		blockedIPs: make(map[string]*time.Time),
		rateHits:   make(map[string]*rateHit),
		trafficBuf: make(map[ipTrafficKey]*ipTrafficDelta),
	}
}

func validateChannel(name, kind, rawURL string, events []string) ([]string, error) {
	if strings.TrimSpace(name) == "" || len(name) > 100 {
		return nil, errors.New("channel name must be 1–100 characters")
	}
	if !slices.Contains(validKinds, kind) {
		return nil, errors.New("unsupported alert channel kind")
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil, errors.New("invalid webhook_url")
	}
	if len(events) == 0 {
		events = slices.Clone(validEvents)
	}
	for _, ev := range events {
		if !slices.Contains(validEvents, ev) {
			return nil, fmt.Errorf("unsupported alert event: %s", ev)
		}
	}
	return events, nil
}

func (s *Service) ListChannels(ctx context.Context) ([]AlertChannel, error) {
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT id,name,kind,webhook_url,events_json,enabled,last_sent_at,last_error,created_at FROM alert_channels ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertChannel{}
	for rows.Next() {
		var ch AlertChannel
		var evJSON string
		var enabled int
		if err := rows.Scan(&ch.ID, &ch.Name, &ch.Kind, &ch.WebhookURL, &evJSON, &enabled, &ch.LastSentAt, &ch.LastError, &ch.CreatedAt); err != nil {
			return nil, err
		}
		ch.Enabled = enabled != 0
		_ = json.Unmarshal([]byte(evJSON), &ch.Events)
		if ch.Events == nil {
			ch.Events = []string{}
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

func (s *Service) CreateChannel(ctx context.Context, name, kind, rawURL string, events []string, enabled bool) (AlertChannel, error) {
	events, err := validateChannel(name, kind, rawURL, events)
	if err != nil {
		return AlertChannel{}, err
	}
	evJSON, _ := json.Marshal(events)
	var id int64
	en := 0
	if enabled {
		en = 1
	}
	err = s.DB.Write.QueryRowContext(ctx, `INSERT INTO alert_channels(name,kind,webhook_url,events_json,enabled) VALUES(?,?,?,?,?) RETURNING id`,
		strings.TrimSpace(name), kind, strings.TrimSpace(rawURL), string(evJSON), en).Scan(&id)
	if err != nil {
		return AlertChannel{}, err
	}
	return AlertChannel{ID: id, Name: strings.TrimSpace(name), Kind: kind, WebhookURL: strings.TrimSpace(rawURL), Events: events, Enabled: enabled, CreatedAt: time.Now().UTC()}, nil
}

func (s *Service) UpdateChannel(ctx context.Context, id int64, name, kind, rawURL string, events []string, enabled bool) error {
	events, err := validateChannel(name, kind, rawURL, events)
	if err != nil {
		return err
	}
	evJSON, _ := json.Marshal(events)
	en := 0
	if enabled {
		en = 1
	}
	res, err := s.DB.Write.ExecContext(ctx, `UPDATE alert_channels SET name=?,kind=?,webhook_url=?,events_json=?,enabled=?,updated_at=CURRENT_TIMESTAMP WHERE id=?`,
		strings.TrimSpace(name), kind, strings.TrimSpace(rawURL), string(evJSON), en, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Service) DeleteChannel(ctx context.Context, id int64) error {
	res, err := s.DB.Write.ExecContext(ctx, `DELETE FROM alert_channels WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Service) TestChannel(ctx context.Context, id int64) error {
	var ch AlertChannel
	var evJSON string
	var enabled int
	err := s.DB.Read.QueryRowContext(ctx, `SELECT id,name,kind,webhook_url,events_json,enabled FROM alert_channels WHERE id=?`, id).
		Scan(&ch.ID, &ch.Name, &ch.Kind, &ch.WebhookURL, &evJSON, &enabled)
	if err != nil {
		return err
	}
	err = sendAlert(ctx, ch, "test", "ShipHub 告警通道测试", fmt.Sprintf("通道「%s」连通性测试成功（%s）。", ch.Name, time.Now().Format("2006-01-02 15:04:05")))
	s.recordDelivery(ctx, ch.ID, err)
	return err
}

func (s *Service) Notify(ctx context.Context, event, dedupeKey, title, body string) {
	if s == nil || s.DB == nil {
		return
	}
	key := event + ":" + dedupeKey
	s.mu.Lock()
	if last, ok := s.cooldowns[key]; ok && time.Since(last) < time.Hour {
		s.mu.Unlock()
		return
	}
	s.cooldowns[key] = time.Now()
	s.mu.Unlock()

	channels, err := s.ListChannels(ctx)
	if err != nil {
		return
	}
	for _, ch := range channels {
		if !ch.Enabled || !slices.Contains(ch.Events, event) {
			continue
		}
		go func(target AlertChannel) {
			sendCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			err := sendAlert(sendCtx, target, event, title, body)
			s.recordDelivery(sendCtx, target.ID, err)
		}(ch)
	}
}

func (s *Service) recordDelivery(ctx context.Context, id int64, sendErr error) {
	msg := ""
	if sendErr != nil {
		msg = sendErr.Error()
		if len(msg) > 400 {
			msg = msg[:400]
		}
	}
	_, _ = s.DB.Write.ExecContext(ctx, `UPDATE alert_channels SET last_sent_at=CURRENT_TIMESTAMP, last_error=? WHERE id=?`, msg, id)
}

func sendAlert(ctx context.Context, ch AlertChannel, event, title, body string) error {
	text := fmt.Sprintf("[ShipHub] %s\n%s", title, body)
	var payload any
	switch ch.Kind {
	case "feishu":
		payload = map[string]any{"msg_type": "text", "content": map[string]string{"text": text}}
	case "dingtalk":
		payload = map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}
	case "wecom":
		payload = map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}
	case "bark":
		payload = map[string]any{"title": "[ShipHub] " + title, "body": body, "group": "ShipHub"}
	default:
		payload = map[string]any{"event": event, "title": title, "body": body, "timestamp": time.Now().UTC().Format(time.RFC3339)}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ch.WebhookURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ShipHub-Alert")
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if err := checkWebhookBody(ch.Kind, respBody); err != nil {
		return err
	}
	return nil
}

// checkWebhookBody detects application-level errors returned with HTTP 200
// by Feishu, DingTalk, WeCom, and Bark webhooks.
func checkWebhookBody(kind string, body []byte) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var payload map[string]any
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil
	}
	intField := func(key string) (int, bool) {
		v, ok := payload[key]
		if !ok {
			return 0, false
		}
		if f, ok := v.(float64); ok {
			return int(f), true
		}
		return 0, false
	}
	strField := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := payload[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	switch kind {
	case "feishu":
		if code, ok := intField("code"); ok && code != 0 {
			return fmt.Errorf("飞书返回错误(%d): %s", code, strField("msg", "message"))
		}
		if code, ok := intField("StatusCode"); ok && code != 0 {
			return fmt.Errorf("飞书返回错误(%d): %s", code, strField("StatusMessage", "msg"))
		}
	case "dingtalk":
		if code, ok := intField("errcode"); ok && code != 0 {
			return fmt.Errorf("钉钉返回错误(%d): %s", code, strField("errmsg", "msg"))
		}
	case "wecom":
		if code, ok := intField("errcode"); ok && code != 0 {
			return fmt.Errorf("企业微信返回错误(%d): %s", code, strField("errmsg", "msg"))
		}
	case "bark":
		if code, ok := intField("code"); ok && code != 200 {
			return fmt.Errorf("Bark 返回错误(%d): %s", code, strField("message", "msg"))
		}
	}
	return nil
}
