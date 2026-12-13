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
