package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"shiphub/internal/config"
)

func TestReleaseRetryAfterUploadDeadline(t *testing.T) {
	const body = "release data"
	var firstDownloads, secondDownloads, uploads atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/test/app/releases/1":
			fmt.Fprintf(w, `{"id":1,"tag_name":"v1.0.0","assets":[
				{"id":21,"name":"app-universal.apk","size":%d,"digest":"sha256:%x"},
				{"id":22,"name":"app-x64.exe","size":%d}]}`, len(body), sha256.Sum256([]byte(body)), len(body))
		case "/repos/test/app/releases/assets/21":
			firstDownloads.Add(1)
			fmt.Fprint(w, body)
		case "/repos/test/app/releases/assets/22":
			secondDownloads.Add(1)
			fmt.Fprint(w, body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || string(raw) != body {
			t.Errorf("invalid upload: %q, %v", raw, err)
		}
		if uploads.Add(1) == 1 {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
				t.Error("upload did not stop on timeout")
			}
		}
	}))
	defer origin.Close()
	runtime, _ := testRuntime(t, gh.URL)
	t.Setenv("TEST_OSS_ACCESS_KEY_ID", "test-key")
	t.Setenv("TEST_OSS_ACCESS_KEY_SECRET", "test-secret")
	cfg := config.Default(128)
	cfg.StorageProviders["oss"] = config.Provider{Type: "aliyun-oss", Enabled: true,
		Endpoint: origin.URL, Region: "cn-hangzhou", Bucket: "shiphub", SecretRef: "TEST_OSS"}
	app := config.App{ID: "test", Name: "Test", Repo: "test/app", Storage: "oss"}
	cfg.Apps = []config.App{app}
	if err := runtime.DB.ReconcileApps(context.Background(), &cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := runtime.updates.Sync(ctx, &cfg, app, 1, "published")
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "asset 21") ||
		strings.Count(err.Error(), "deadline exceeded") != 1 || secondDownloads.Load() != 0 {
		t.Fatalf("expected only the first upload to time out: %v", err)
	}
	if _, err := runtime.updates.Sync(context.Background(), &cfg, app, 1, "published"); err != nil {
		t.Fatal(err)
	}
	var synced int
	if err := runtime.DB.Read.QueryRow(`SELECT count(*) FROM release_assets WHERE sync_status='synced'`).Scan(&synced); err != nil {
		t.Fatal(err)
	}
	if firstDownloads.Load() != 1 || secondDownloads.Load() != 1 || uploads.Load() != 3 || synced != 2 {
		t.Fatalf("downloads %d/%d, uploads %d, synced %d", firstDownloads.Load(), secondDownloads.Load(), uploads.Load(), synced)
	}
}
