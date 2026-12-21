package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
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
	until, staleUntil time.Time
	ranges            bool
}

func (h *deliveryHealth) recordRead(ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !ok {
		h.checked = nil
	}
	h.down = !ok
}

// Never cache a signed URL. The caller signs each redirect separately.
func (h *deliveryHealth) CanRedirect(r *http.Request, key, location string, size int64) bool {
	needsRange := r.Header.Get("Range") != ""
	key = fmt.Sprintf("%d:%s", size, key)
	h.mu.Lock()
	down, recent := h.down, h.checked[key]
	h.mu.Unlock()
	if down || r.Context().Err() != nil {
		return false
	}
	if r.Method != http.MethodHead && time.Now().Before(recent.until) {
		return !needsRange || recent.ranges
	}
	// A disconnected caller must not cancel the shared check for other downloads.
	done := h.checks.DoChan(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 8*time.Second)
		defer cancel()
		check, err := probeDelivery(ctx, location, size)
		if err != nil && ctx.Err() == nil {
			check, err = probeDelivery(ctx, location, size)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.down {
			return deliveryCheck{}, nil
		}
		// A slow path from the gateway to the edge need not affect the client.
		// Only a timeout may reuse a previous success, never a rejection or bad range.
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() && time.Now().Before(h.checked[key].staleUntil) {
			return h.checked[key], nil
		}
		if check.until.IsZero() {
			delete(h.checked, key)
			return deliveryCheck{}, nil
		}
		if h.checked == nil || len(h.checked) >= 2048 {
			h.checked = make(map[string]deliveryCheck)
		}
		h.checked[key] = check
		return check, nil
	})
	select {
	case <-r.Context().Done():
		return false
	case result := <-done:
		check := result.Val.(deliveryCheck)
		if r.Method == http.MethodHead && !time.Now().Before(check.until) {
			return false
		}
		return !check.until.IsZero() && (!needsRange || check.ranges)
	}
}

// Only transient failures return an error for retry. A definitive response
// invalidates previous evidence immediately, including on a forced HEAD check.
func probeDelivery(ctx context.Context, location string, size int64) (deliveryCheck, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return deliveryCheck{}, nil
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return deliveryCheck{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500 {
		return deliveryCheck{}, fmt.Errorf("delivery probe HTTP %d", resp.StatusCode)
	}
	ranges := resp.StatusCode == http.StatusPartialContent && resp.Header.Get("Content-Range") == fmt.Sprintf("bytes 0-0/%d", size) &&
		(resp.ContentLength == 1 || resp.ContentLength == -1)
	if !ranges && !(resp.StatusCode == http.StatusOK && resp.ContentLength == size) {
		return deliveryCheck{}, nil
	}
	var first [1]byte
	if _, err = io.ReadFull(resp.Body, first[:]); err != nil {
		return deliveryCheck{}, err
	}
	now := time.Now()
	return deliveryCheck{until: now.Add(time.Minute), staleUntil: now.Add(10 * time.Minute), ranges: ranges}, nil
}
