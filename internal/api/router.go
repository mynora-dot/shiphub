package api

import (
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"shiphub/web"
)

type Options struct {
	Dev            bool
	TrustedProxies []string
	Logger         *slog.Logger
	Health         func(*http.Request) error
}

func BaseRouter(opts Options) (*gin.Engine, error) {
	r := gin.New()
	r.RedirectTrailingSlash = false
	r.HandleMethodNotAllowed = true
	r.ForwardedByClientIP = len(opts.TrustedProxies) != 0
	r.RemoteIPHeaders = []string{"X-Forwarded-For"}
	if err := r.SetTrustedProxies(opts.TrustedProxies); err != nil {
		return nil, err
	}

	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	r.Use(requestLog(logger), recovery(logger))
	if opts.Dev {
		r.Use(devCORS)
	}
	r.GET("/healthz", func(c *gin.Context) {
		if opts.Health != nil && opts.Health(c.Request) != nil {
			Failure(c, http.StatusServiceUnavailable, Internal, "service unavailable")
			return
		}
		Success(c, http.StatusOK, gin.H{"status": "ok"})
	})
	r.NoMethod(func(c *gin.Context) {
		Failure(c, http.StatusMethodNotAllowed, Invalid, "method not allowed")
	})
	dist, err := fs.Sub(web.DistFS, "dist")
	if err != nil {
		return nil, err
	}
	serve := http.FileServer(http.FS(dist))
	r.NoRoute(func(c *gin.Context) {
		p := c.Request.URL.Path
		if c.Request.Method == http.MethodGet && (p == "/admin" || strings.HasPrefix(p, "/admin/")) &&
			p != "/admin/api" && !strings.HasPrefix(p, "/admin/api/") {
			relative := strings.TrimPrefix(strings.TrimPrefix(p, "/admin"), "/")
			if relative != "" && fs.ValidPath(relative) {
				if info, err := fs.Stat(dist, relative); err == nil && !info.IsDir() && relative != "index.html" {
					http.StripPrefix("/admin", serve).ServeHTTP(c.Writer, c.Request)
					return
				}
			}
			if relative == "" || relative == "index.html" || path.Ext(relative) == "" {
				if index, err := fs.ReadFile(dist, "index.html"); err == nil {
					c.Header("Cache-Control", "no-cache")
					c.Data(http.StatusOK, "text/html; charset=utf-8", index)
					return
				}
			}
		}
		Failure(c, http.StatusNotFound, Missing, "not found")
	})
	return r, nil
}

func requestLog(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		var id [16]byte
		_, _ = rand.Read(id[:])
		requestID := "req_" + hex.EncodeToString(id[:])
		c.Set("request_id", requestID)
		c.Header("X-Request-ID", requestID)
		start := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "(unmatched)"
		}
		logger.Info("http request", "request_id", requestID, "method", c.Request.Method,
			"path", route, "status", c.Writer.Status(), "latency_ms", time.Since(start).Milliseconds(), "client_ip", c.ClientIP())
	}
}

func recovery(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if panicValue := recover(); panicValue != nil {
				if panicValue == http.ErrAbortHandler {
					panic(panicValue)
				}
				logger.Error("handler panic", "request_id", c.GetString("request_id"), "path", c.FullPath())
				if !c.Writer.Written() {
					Failure(c, http.StatusInternalServerError, Internal, "internal error")
				}
				c.Abort()
			}
		}()
		c.Next()
	}
}

func devCORS(c *gin.Context) {
	origin := c.GetHeader("Origin")
	switch origin {
	case "http://localhost:5173", "http://127.0.0.1:5173":
		c.Header("Access-Control-Allow-Origin", origin)
		c.Header("Access-Control-Allow-Credentials", "true")
		c.Header("Access-Control-Expose-Headers", "ETag, X-Request-ID, Content-Range, Content-Disposition, Retry-After")
		c.Header("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Admin-Key, If-None-Match, Range, MCP-Protocol-Version")
		c.Writer.Header().Add("Vary", "Origin")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
	}
	c.Next()
}
