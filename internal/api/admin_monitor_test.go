package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestVersionCheckRejectedToken(t *testing.T) {
	for _, tc := range []struct {
		name          string
		rejectAt      string
		releaseStatus int
		wantRequests  int32
	}{
		{"public release", "/releases/latest", 200, 2},
		{"public tags after rejected release", "/releases/latest", 404, 3},
		{"token rejected by tags", "/tags", 404, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			var rejected atomic.Bool
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				endpoint := strings.TrimPrefix(r.URL.Path, "/repos/test/shiphub")
				auth := r.Header.Get("Authorization")
				if rejected.Load() && auth != "" {
					t.Error("reused rejected token")
				}
				if auth != "" && endpoint == tc.rejectAt {
					rejected.Store(true)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				switch endpoint {
				case "/releases/latest":
					w.WriteHeader(tc.releaseStatus)
					if tc.releaseStatus == http.StatusOK {
						fmt.Fprint(w, `{"tag_name":"v1.2.0"}`)
					}
				case "/tags":
					fmt.Fprint(w, `[{"name":"v1.1.0"},{"name":"v1.2.0"}]`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			got := fetchLatestShipHubVersion(context.Background(), upstream.URL, "test/shiphub", "v1.0.0", "stale")
			if got.Error != "" || got.LatestVersion != "v1.2.0" || !got.HasUpdate || !rejected.Load() || requests.Load() != tc.wantRequests {
				t.Fatalf("got %+v after %d requests", got, requests.Load())
			}
		})
	}
}

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		current, latest string
		want            bool
	}{
		{"v0.0.6", "v0.0.7", true},
		{"0.0.6", "v0.0.7", true},
		{"v0.0.7", "v0.0.7", false},
		{"v0.0.8", "v0.0.7", false},
		{"dev", "v0.0.7", false},
		{"v0.0.6", "", false},
	}
	for _, tc := range cases {
		if got := isNewerVersion(tc.current, tc.latest); got != tc.want {
			t.Errorf("isNewerVersion(%q, %q) = %v, want %v", tc.current, tc.latest, got, tc.want)
		}
	}
}
