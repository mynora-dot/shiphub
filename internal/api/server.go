package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"shiphub/internal/backup"
	"shiphub/internal/config"
	"shiphub/internal/crash"
	"shiphub/internal/db"
	"shiphub/internal/docs"
	"shiphub/internal/github"
	"shiphub/internal/mcp"
	"shiphub/internal/monitor"
	"shiphub/internal/remoteconfig"
	"shiphub/internal/scheduler"
	"shiphub/internal/storage"
	"shiphub/internal/store"
	"shiphub/internal/token"
	"shiphub/internal/update"
)

type Server struct {
	Options      Options
	Env          config.Env
	Config       *config.Manager
	DB           *db.DB
	Storage      *storage.Manager
	Store        *store.Service
	RemoteConfig remoteconfig.Service
	Crashes      crash.Service
	Backup       *backup.Service
	Updates      *update.Service
	Docs         *docs.Service
	GitHub       *github.Client
	MCP          *mcp.Server
	Jobs         *scheduler.Scheduler
	Metrics      *db.Metrics
	Monitor      *monitor.Service
	auth         *sessions
}

func (s *Server) Router() (*gin.Engine, error) {
	router, err := BaseRouter(s.Options)
	if err != nil {
		return nil, err
	}
	s.auth = newSessions(s.Env, s.DB)
	public := router.Group("/api/v1")
	public.GET("/apps/:app_id/updates/latest", limit(60), s.latest)
	public.GET("/apps/:app_id/updates/tauri/:target/:arch/:current_version", limit(60), s.tauri)
	public.GET("/apps/:app_id/updates/electron/:channel/:filename", limit(60), s.electron)
	public.GET("/apps/:app_id/updates/sparkle/appcast.xml", limit(60), s.sparkle)
	public.GET("/apps/:app_id/assets", limit(60), s.assets)
	public.GET("/apps/:app_id/assets/:category/:asset_id", limit(60), s.asset)
	public.GET("/media/*filepath", s.media)
	public.HEAD("/media/*filepath", s.media)
	dlLimit := downloadLimit(
		func() (int, int) {
			p := s.Config.Get().StoragePolicy
			return p.DownloadRateLimitPerMin, p.DownloadBurstPerHour
		},
		func(ip string) bool { return s.Monitor != nil && s.Monitor.IsBlocked(ip) },
		func(ip string) {
			if s.Monitor != nil {
				s.Monitor.RecordRateLimit(ip)
			}
		},
	)
	public.GET("/dl/:token", dlLimit, s.download)
	public.HEAD("/dl/:token", dlLimit, s.download)
	public.GET("/apps/:app_id/download-info", limit(60), s.publicDownloadInfo)
	router.GET("/download/:app_id", limit(60), s.publicDownloadPage)
	public.POST("/webhooks/github", s.githubWebhook)
	public.GET("/apps/:app_id/config", limit(60), s.publicConfig)
	public.POST("/apps/:app_id/crashes", limit(5), s.addCrash)
	router.POST("/mcp", gin.WrapF(s.MCP.Streamable))
	router.GET("/mcp", gin.WrapF(s.MCP.Streamable))
	router.GET("/mcp/sse", gin.WrapF(s.MCP.SSE))
	router.POST("/mcp/messages", gin.WrapF(s.MCP.Messages))

	admin := router.Group("/admin/api")
	admin.POST("/auth/login", limit(10), s.auth.login)
	admin.POST("/auth/2fa/verify", limit(10), s.auth.verifyChallenge)
	admin.Use(s.auth.require)
	admin.POST("/auth/logout", s.auth.logout)
	admin.GET("/auth/me", s.auth.me)
	admin.POST("/auth/password", limit(10), s.auth.changePassword)
	admin.POST("/auth/2fa/setup", limit(10), s.auth.setupTOTP)
	admin.POST("/auth/2fa/enable", limit(10), s.auth.enableTOTP)
	admin.POST("/auth/2fa/disable", limit(10), s.auth.disableTOTP)
	admin.GET("/dashboard", s.dashboard)
	admin.GET("/apps", s.apps)
	admin.POST("/apps", s.addApp)
	admin.PUT("/apps/:app_id", s.editApp)
	admin.DELETE("/apps/:app_id", s.removeApp)
	admin.GET("/apps/:app_id/releases", s.releases)
	admin.PUT("/apps/:app_id/releases/:release_id", s.editRelease)
	admin.PUT("/apps/:app_id/min-version", s.minVersion)
	admin.GET("/apps/:app_id/config", s.adminConfig)
	admin.PUT("/apps/:app_id/config", s.setConfig)
	admin.GET("/apps/:app_id/whitelist", s.whitelist)
	admin.POST("/apps/:app_id/whitelist", s.whitelistAdd)
	admin.DELETE("/apps/:app_id/whitelist", s.whitelistRemove)
	admin.GET("/crashes", s.crashes)
	admin.GET("/crashes/groups", s.crashGroups)
	admin.PUT("/crashes/groups/:fingerprint", s.updateCrashGroupStatus)
	admin.GET("/store/assets", s.adminAssets)
	admin.GET("/store/shared-repo", s.getSharedRepo)
	admin.PUT("/store/shared-repo", s.updateSharedRepo)
	admin.POST("/store/shared-assets", s.publishSharedAsset)
	admin.GET("/storage", s.storageList)
	admin.POST("/storage/policy", s.storagePolicy)
	admin.POST("/storage/providers", s.storageProvider)
	admin.DELETE("/storage/providers/:provider", s.deleteStorageProvider)
	admin.POST("/storage/providers/:provider/test", s.storageTest)
	admin.POST("/storage/local/purge", s.purgeCache)
	admin.GET("/github-tokens", s.githubTokens)
	admin.POST("/github-tokens", s.createGitHubToken)
	admin.PUT("/github-tokens/:token_id", s.updateGitHubToken)
	admin.DELETE("/github-tokens/:token_id", s.deleteGitHubToken)
	admin.POST("/github-tokens/:token_id/test", s.testGitHubToken)
	admin.GET("/docs/projects", s.docProjects)
	admin.GET("/docs/search", s.docSearch)
	admin.GET("/docs/content", s.docContent)
	admin.POST("/sync/:target_id", s.triggerSync)
	admin.GET("/sync/jobs", s.syncJobs)
	admin.GET("/system/config-yaml", s.configYAML)
	admin.GET("/system/monitor", s.systemMonitor)
	admin.POST("/system/monitor/ssl-check", s.systemSSLCheck)
	admin.POST("/system/monitor/probe-all", s.systemProbeAll)
	admin.GET("/system/version-check", s.systemVersionCheck)
	admin.GET("/system/alerts", s.alertChannels)
	admin.POST("/system/alerts", s.createAlertChannel)
	admin.PUT("/system/alerts/:id", s.updateAlertChannel)
	admin.DELETE("/system/alerts/:id", s.deleteAlertChannel)
	admin.POST("/system/alerts/:id/test", s.testAlertChannel)
	admin.GET("/system/ip-blacklist", s.ipBlacklist)
	admin.POST("/system/ip-blacklist", s.blockIP)
	admin.DELETE("/system/ip-blacklist", s.unblockIP)
	admin.POST("/system/backup", s.createBackup)
	return router, nil
}

func decode(c *gin.Context, target any, maxBytes int64, empty bool) bool {
	if err := decodeBody(c, target, maxBytes, empty); err != nil {
		invalid(c, err.Error())
		return false
	}
	return true
}

func decodeBody(c *gin.Context, target any, maxBytes int64, empty bool) error {
	reader := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes))
	reader.DisallowUnknownFields()
	err := reader.Decode(target)
	if empty && errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := reader.Decode(new(any)); err != io.EOF {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return err
		}
		return errors.New("expected one JSON value within the body limit")
	}
	return nil
}

func invalid(c *gin.Context, message string) { Failure(c, http.StatusBadRequest, Invalid, message) }

func fail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		Failure(c, http.StatusNotFound, Missing, "resource not found")
	case errors.Is(err, token.ErrInvalid):
		Failure(c, http.StatusForbidden, Forbidden, err.Error())
	case errors.Is(err, token.ErrExpired):
		Failure(c, http.StatusGone, Expired, err.Error())
	case errors.Is(err, docs.ErrInvalid), errors.Is(err, update.ErrChannel):
		invalid(c, err.Error())
	case errors.Is(err, update.ErrUnavailable):
		Failure(c, http.StatusBadGateway, Upstream, err.Error())
	case errors.Is(err, update.ErrWarming):
		c.Header("Retry-After", "2")
		c.Header("Cache-Control", "no-store")
		Failure(c, http.StatusServiceUnavailable, Upstream, err.Error())
	default:
		Failure(c, http.StatusInternalServerError, Internal, "internal error")
	}
}

func (s *Server) app(c *gin.Context, public bool, module func(*config.Modules) bool) (config.App, bool) {
	id := c.Param("app_id")
	if !config.ID(id) {
		invalid(c, "invalid app_id format")
		return config.App{}, false
	}
	app, ok := s.Config.Get().App(id)
	if !ok || public && (!app.Active() || module != nil && !module(app.Modules)) {
		fail(c, sql.ErrNoRows)
		return config.App{}, false
	}
	return app, true
}

func intQuery(c *gin.Context, key string, fallback, maximum int) (int, bool) {
	raw := c.Query(key)
	if raw == "" {
		return fallback, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maximum {
		invalid(c, key+" is outside its allowed range")
		return 0, false
	}
	return n, true
}

func pageQuery(c *gin.Context) (int, int, bool) {
	page, ok := intQuery(c, "page", 1, 1000000)
	if !ok {
		return 0, 0, false
	}
	size, ok := intQuery(c, "page_size", 20, 100)
	return page, size, ok
}

func normalizeChannel(channel string) string {
	if channel == "" {
		return "stable"
	}
	return channel
}

func updateQuery(c *gin.Context, q update.Query) bool {
	q.Channel = normalizeChannel(q.Channel)
	switch {
	case !config.Platform(q.Platform):
		invalid(c, "platform must be android, ios, macos, windows or linux")
	case q.Arch != "" && !config.Arch(q.Arch):
		invalid(c, "invalid architecture")
	case q.Channel != "stable" && q.Channel != "beta":
		invalid(c, "channel must be stable or beta")
	case len(q.Device) > 256 || strings.ContainsRune(q.Device, 0):
		invalid(c, "invalid device_id")
	default:
		if q.Current != "" {
			if _, err := config.Version(q.Current); err != nil {
				invalid(c, "current_version must be SemVer")
				return false
			}
		}
		return true
	}
	return false
}

var updateFormats = regexp.MustCompile(`^[a-z0-9]{1,16}(,[a-z0-9]{1,16}){0,7}$`)

func (s *Server) latest(c *gin.Context) {
	app, ok := s.app(c, true, func(m *config.Modules) bool { return m.Updates })
	if !ok {
		return
	}
	q := update.Query{Platform: c.Query("platform"), Arch: c.Query("arch"),
		Channel: normalizeChannel(c.Query("channel")), Current: c.Query("current_version"), Device: c.Query("device_id")}
	if formats, supplied := c.GetQuery("formats"); supplied {
		if !updateFormats.MatchString(formats) {
			invalid(c, "formats must be a comma-separated list of up to 8 lowercase file extensions")
			return
		}
		q.Formats = strings.Split(formats, ",")
	}
	if !updateQuery(c, q) {
		return
	}
	result, err := s.Updates.Latest(c.Request.Context(), app, q)
	if err != nil {
		fail(c, err)
		return
	}
	s.Metrics.Count("updates", 0)
	c.Header("Cache-Control", "no-store")
	Success(c, http.StatusOK, result)
}

func (s *Server) download(c *gin.Context) {
	w := &fileResponse{ResponseWriter: c.Writer}
	req := c.Request.WithContext(update.WithClientIP(c.Request.Context(), c.ClientIP()))
	if err := s.Updates.Serve(w, req, c.Param("token")); err != nil {
		fail(c, err)
		return
	}
	w.finish(c)
}
