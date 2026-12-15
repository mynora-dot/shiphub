package api

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type bucket struct {
	start time.Time
	count int
}

func limit(perMinute int) gin.HandlerFunc {
	var mu sync.Mutex
	clients := make(map[string]bucket)
	lastCleanup := time.Now()
	return func(c *gin.Context) {
		now := time.Now()
		ip := c.ClientIP()
		mu.Lock()
		if now.Sub(lastCleanup) >= time.Minute {
			for key, value := range clients {
				if now.Sub(value.start) >= time.Minute {
					delete(clients, key)
				}
			}
			lastCleanup = now
		}
		entry := clients[ip]
		if now.Sub(entry.start) >= time.Minute {
			entry = bucket{start: now}
		}
		allowed := entry.count < perMinute && (clients[ip].count > 0 || len(clients) < 16384)
		if allowed {
			entry.count++
			clients[ip] = entry
		}
		mu.Unlock()
		if !allowed {
			c.Header("Retry-After", strconv.Itoa(max(1, 60-int(now.Sub(entry.start).Seconds()))))
			Failure(c, http.StatusTooManyRequests, Limited, "rate limit exceeded")
			c.Abort()
			return
		}
		c.Next()
	}
}

type downloadBucket struct {
	minStart  time.Time
	minCount  int
	hourStart time.Time
	hourCount int
}

// downloadLimit enforces IP blacklist blocking and dynamic per-minute/per-hour IP rate limits on download signing
// to prevent CDN traffic abuse while keeping HEAD probes (used by resume-capable clients) lightweight.
func downloadLimit(limits func() (perMinute, perHour int), isBlocked func(string) bool, onLimited func(string)) gin.HandlerFunc {
	var mu sync.Mutex
	clients := make(map[string]downloadBucket)
	lastCleanup := time.Now()
	return func(c *gin.Context) {
		ip := c.ClientIP()
		if isBlocked != nil && isBlocked(ip) {
			Failure(c, http.StatusForbidden, Forbidden, "ip address is blocked")
			c.Abort()
			return
		}
		if c.Request.Method == http.MethodHead {
			c.Next()
			return
		}
		perMinute, perHour := 20, 60
		if limits != nil {
			m, h := limits()
			if m > 0 {
				perMinute = m
			}
			if h > 0 {
				perHour = h
			}
		}
		now := time.Now()
		mu.Lock()
		if now.Sub(lastCleanup) >= 5*time.Minute {
			for key, value := range clients {
				if now.Sub(value.hourStart) >= time.Hour && now.Sub(value.minStart) >= time.Minute {
					delete(clients, key)
				}
			}
			lastCleanup = now
		}
		entry := clients[ip]
		if now.Sub(entry.minStart) >= time.Minute {
			entry.minStart = now
			entry.minCount = 0
		}
		if now.Sub(entry.hourStart) >= time.Hour {
			entry.hourStart = now
			entry.hourCount = 0
		}
		known := entry.minCount > 0 || entry.hourCount > 0
		var retryAfter int
		allowed := (known || len(clients) < 16384) && entry.minCount < perMinute && entry.hourCount < perHour
		if allowed {
			entry.minCount++
			entry.hourCount++
			clients[ip] = entry
		} else if entry.hourCount >= perHour {
			retryAfter = max(1, 3600-int(now.Sub(entry.hourStart).Seconds()))
		} else {
			retryAfter = max(1, 60-int(now.Sub(entry.minStart).Seconds()))
		}
		mu.Unlock()
		if !allowed {
			if onLimited != nil {
				onLimited(ip)
			}
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			Failure(c, http.StatusTooManyRequests, Limited, "download rate limit exceeded")
			c.Abort()
			return
		}
		c.Next()
	}
}
