package storage

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeliveryRetryAndRejection(t *testing.T) {
	for _, tc := range []struct {
		status int
		retry  bool
	}{
		{408, true}, {503, true}, {403, false}, {404, false}, {206, false}, {200, false},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			var reads atomic.Int32
			edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Range") != "bytes=0-0" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("expected a one-byte delivery check")
				}
				if reads.Add(1) == 2 {
					// The first call primes the cache. The next check gets a
					// transient status or a definitive rejection / wrong size.
					w.Header().Set("Content-Range", "bytes 1-1/4")
					w.WriteHeader(tc.status)
					fmt.Fprint(w, "x")
					return
				}
				http.ServeContent(w, r, "app.exe", time.Time{}, strings.NewReader("test"))
			}))
			defer edge.Close()
			var health deliveryHealth
			req := httptest.NewRequest(http.MethodGet, "/download", nil)
			if !health.CanRedirect(req, "file", edge.URL, 4) {
				t.Fatal("could not prime delivery check")
			}
			req.Method = http.MethodHead
			if health.CanRedirect(req, "file", edge.URL, 4) != tc.retry {
				t.Fatal("unexpected forced check result")
			}
			if !tc.retry && reads.Load() != 2 {
				t.Fatal("retried a definitive rejection")
			}
			req.Method = http.MethodGet
			if !health.CanRedirect(req, "file", edge.URL, 4) || reads.Load() != 3 {
				t.Fatal("expected successful retry to be cached and rejected checks to be evicted")
			}
			if health.CanRedirect(req, "file", edge.URL, 7) || reads.Load() != 4 {
				t.Fatal("reused delivery evidence for another object size")
			}
		})
	}
}

func TestDeliveryTimeoutGrace(t *testing.T) {
	for _, tc := range []struct {
		name   string
		age    time.Duration
		method string
		ranges bool
		want   bool
	}{
		{"recent", 2 * time.Minute, "GET", true, true},
		{"expired", 11 * time.Minute, "GET", true, false},
		{"forced", 2 * time.Minute, "HEAD", true, false},
		{"no range support", 2 * time.Minute, "GET", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var reads atomic.Int32
			edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if reads.Add(1) == 1 {
					if tc.ranges {
						http.ServeContent(w, r, "app.exe", time.Time{}, strings.NewReader("test"))
					} else {
						fmt.Fprint(w, "test")
					}
					return
				}
				<-r.Context().Done()
			}))
			defer edge.Close()
			var health deliveryHealth
			req := httptest.NewRequest(http.MethodGet, "/download", nil)
			if !health.CanRedirect(req, "file", edge.URL, 4) {
				t.Fatal("expected first probe to succeed")
			}
			health.mu.Lock()
			for key, check := range health.checked {
				check.until = check.until.Add(-tc.age)
				check.staleUntil = check.staleUntil.Add(-tc.age)
				health.checked[key] = check
			}
			health.mu.Unlock()
			req.Method = tc.method
			req.Header.Set("Range", "bytes=2-")
			if got := health.CanRedirect(req, "file", edge.URL, 4); got != tc.want || reads.Load() != 3 {
				t.Fatalf("redirect=%v, reads=%d", got, reads.Load())
			}
			health.recordRead(false)
			if health.CanRedirect(req, "file", edge.URL, 4) {
				t.Fatal("driver marked down must not use stale results")
			}
		})
	}
}
