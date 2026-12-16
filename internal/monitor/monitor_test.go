package monitor

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"shiphub/internal/db"
)

func TestCheckWebhookBody(t *testing.T) {
	cases := []struct {
		kind    string
		body    string
		wantErr bool
	}{
		{"feishu", `{"code":0,"msg":"success"}`, false},
		{"feishu", `{"StatusCode":0,"StatusMessage":"success"}`, false},
		{"feishu", `{"code":19024,"msg":"Key Words Not Found"}`, true},
		{"feishu", `{"StatusCode":19021,"StatusMessage":"sign match fail"}`, true},
		{"dingtalk", `{"errcode":0,"errmsg":"ok"}`, false},
		{"dingtalk", `{"errcode":310000,"errmsg":"keywords not in content"}`, true},
		{"wecom", `{"errcode":0,"errmsg":"ok"}`, false},
		{"wecom", `{"errcode":93000,"errmsg":"invalid webhook url"}`, true},
		{"bark", `{"code":200,"message":"success"}`, false},
		{"bark", `{"code":400,"message":"failed to get device token"}`, true},
		{"webhook", `{"code":500,"msg":"ignored for generic webhook"}`, false},
		{"feishu", `ok`, false},
	}
	for _, tc := range cases {
		err := checkWebhookBody(tc.kind, []byte(tc.body))
		if (err != nil) != tc.wantErr {
			t.Errorf("checkWebhookBody(%q, %q) err=%v, wantErr=%v", tc.kind, tc.body, err, tc.wantErr)
		}
	}
}

func TestBlacklistExpiryAndPrune(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()

	svc := New(database)
	// Insert an already expired entry and an active permanent entry.
	past := time.Now().UTC().Add(-2 * time.Hour)
	if _, err := database.Write.ExecContext(ctx, `INSERT INTO ip_blacklist(ip, reason, expires_at) VALUES(?,?,?)`, "10.0.0.1", "expired", past); err != nil {
		t.Fatalf("insert expired: %v", err)
	}
	if _, err := svc.BlockIP(ctx, "10.0.0.2", "active", 0); err != nil {
		t.Fatalf("block active: %v", err)
	}

	items, err := svc.ListBlacklist(ctx)
	if err != nil {
		t.Fatalf("list blacklist: %v", err)
	}
	if len(items) != 1 || items[0].IP != "10.0.0.2" {
		t.Fatalf("expected only active ip 10.0.0.2, got %+v", items)
	}

	svc.PruneSecurity(ctx)
	var count int
	if err := database.Read.QueryRowContext(ctx, `SELECT count(*) FROM ip_blacklist`).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected expired row pruned, remaining rows=%d", count)
	}
}

func TestProviderProbeSummaries(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()

	svc := New(database)
	svc.RecordProbe(ctx, "aliyun-oss", true, 42, "")
	svc.RecordProbe(ctx, "aliyun-oss", false, 0, "timeout")
	svc.RecordProbe(ctx, "r2", true, 18, "")

	summaries, err := svc.ProviderProbeSummaries(ctx)
	if err != nil {
		t.Fatalf("summaries: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("expected 2 summaries, got %d", len(summaries))
	}
	if summaries[0].ProviderID != "aliyun-oss" || summaries[0].LastOK || summaries[0].Total24h != 2 || summaries[0].OK24h != 1 || summaries[0].AvailabilityPct != 50 {
		t.Fatalf("unexpected aliyun-oss summary: %+v", summaries[0])
	}
	if summaries[1].ProviderID != "r2" || !summaries[1].LastOK || summaries[1].AvailabilityPct != 100 {
		t.Fatalf("unexpected r2 summary: %+v", summaries[1])
	}
}

func TestIPTrafficSummary(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()

	svc := New(database)
	svc.RecordIPTraffic("203.0.113.10", "demo", "app-1.0.dmg", 50<<20, true)
	svc.RecordIPTraffic("203.0.113.10", "demo", "app-1.0.exe", 10<<20, false)
	svc.RecordIPTraffic("198.51.100.7", "demo", "app-1.0.zip", 5<<20, false)
	if err := svc.FlushIPTraffic(ctx); err != nil {
		t.Fatalf("flush ip traffic: %v", err)
	}
	if _, err := svc.BlockIP(ctx, "203.0.113.10", "test", 24); err != nil {
		t.Fatalf("block ip: %v", err)
	}

	top, err := svc.TopIPTraffic(ctx, 7, 10)
	if err != nil {
		t.Fatalf("top ip traffic: %v", err)
	}
	if len(top) != 2 {
		t.Fatalf("expected 2 ips, got %d", len(top))
	}
	if top[0].IP != "203.0.113.10" || top[0].Downloads != 2 || top[0].TotalBytes != 60<<20 || top[0].OSSBytes != 50<<20 || top[0].LocalBytes != 10<<20 || !top[0].Blocked || top[0].LastFile != "app-1.0.exe" {
		t.Fatalf("unexpected top[0]: %+v", top[0])
	}
	if top[1].IP != "198.51.100.7" || top[1].Downloads != 1 || top[1].TotalBytes != 5<<20 || top[1].Blocked {
		t.Fatalf("unexpected top[1]: %+v", top[1])
	}
}
