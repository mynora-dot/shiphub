package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestDownloadLimitEnforcesMinuteHourAndAllowsHead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	perMin, perHour := 2, 3
	r.GET("/dl", downloadLimit(func() (int, int) { return perMin, perHour }, nil, nil), func(c *gin.Context) {
		c.Status(http.StatusFound)
	})
	r.HEAD("/dl", downloadLimit(func() (int, int) { return perMin, perHour }, nil, nil), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	do := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/dl", nil)
		req.RemoteAddr = "198.51.100.10:12345"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// HEAD probes should not consume download quota.
	for i := 0; i < 5; i++ {
		if got := do(http.MethodHead).Code; got != http.StatusOK {
			t.Fatalf("HEAD #%d: got %d, want 200", i, got)
		}
	}
	// First 2 GETs allowed.
	for i := 0; i < 2; i++ {
		if got := do(http.MethodGet).Code; got != http.StatusFound {
			t.Fatalf("GET #%d: got %d, want 302", i, got)
		}
	}
	// 3rd GET within the minute is rate limited.
	w := do(http.MethodGet)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d (%q)", w.Code, w.Header().Get("Retry-After"))
	}
}
