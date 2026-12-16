package storage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// A failed signed read disables redirects on this driver. Writes and probe
// cleanup have independent permissions and must not disable healthy downloads.
type RemoteReader interface {
	StorageProvider
	CanRedirect(r *http.Request, key, location string, size int64) bool
	OpenObject(ctx context.Context, key string) (io.ReadCloser, error)
}

type deliveryHealth struct {
	mu      sync.Mutex
	down    bool
	checked map[string]deliveryCheck
	checks  singleflight.Group
}

type deliveryCheck struct {
	until  time.Time
	ranges bool
}

func (h *deliveryHealth) recordRead(ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.down = !ok
	h.checked = nil
}

// Probe with a real, signed GET: some delivery gateways only accept GET.
// Check each object once per minute, and on explicit HEAD requests.
func (h *deliveryHealth) CanRedirect(r *http.Request, key, location string, size int64) bool {
	needsRange := r.Header.Get("Range") != ""
	h.mu.Lock()
	down, recent := h.down, h.checked[key]
	h.mu.Unlock()
	if down {
		return false
	}
	if r.Method != http.MethodHead && time.Now().Before(recent.until) {
		return !needsRange || recent.ranges
	}
	result, _, _ := h.checks.Do(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
		if err != nil {
			return deliveryCheck{}, nil
		}
		req.Header.Set("Range", "bytes=0-0")
		req.Header.Set("Accept-Encoding", "identity")
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			return deliveryCheck{}, nil
		}
		defer resp.Body.Close()
		ranges := resp.StatusCode == http.StatusPartialContent && resp.Header.Get("Content-Range") == fmt.Sprintf("bytes 0-0/%d", size) &&
			(resp.ContentLength == 1 || resp.ContentLength == -1)
		valid := ranges || resp.StatusCode == http.StatusOK && resp.ContentLength == size
		if valid {
			var first [1]byte
			_, err = io.ReadFull(resp.Body, first[:])
			valid = err == nil
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if !valid || h.down {
			delete(h.checked, key)
			return deliveryCheck{}, nil
		}
		if h.checked == nil || len(h.checked) >= 2048 {
			h.checked = make(map[string]deliveryCheck)
		}
		check := deliveryCheck{until: time.Now().Add(time.Minute), ranges: ranges}
		h.checked[key] = check
		return check, nil
	})
	check := result.(deliveryCheck)
	return !check.until.IsZero() && (!needsRange || check.ranges)
}
