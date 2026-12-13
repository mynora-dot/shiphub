package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"shiphub/internal/config"
	"shiphub/internal/store"
	"shiphub/internal/update"
)

func storeQuery(c *gin.Context, app string, admin bool) (store.Query, bool) {
	page, size, ok := pageQuery(c)
	if !ok {
		return store.Query{}, false
	}
	shared := true
	if raw, exists := c.GetQuery("include_shared"); exists {
		var err error
		shared, err = strconv.ParseBool(raw)
		if err != nil {
			invalid(c, "include_shared must be boolean")
			return store.Query{}, false
		}
	}
	return store.Query{App: app, Shared: shared, Admin: admin, Page: page, Size: size, Scope: c.Query("scope"),
		Category: c.Query("category"), Platform: c.Query("platform"), Version: c.Query("app_version"), Tag: c.Query("tag"),
		Text: c.Query("q"), Sort: c.Query("sort"), Status: c.Query("status")}, true
}

func (s *Server) assets(c *gin.Context) {
	app, ok := s.app(c, true, func(m *config.Modules) bool { return m.Store })
	if ok {
		s.storeList(c, app.ID, false)
	}
}

func (s *Server) adminAssets(c *gin.Context) { s.storeList(c, c.Query("app_id"), true) }

func (s *Server) storeList(c *gin.Context, app string, admin bool) {
	q, ok := storeQuery(c, app, admin)
	if !ok {
		return
	}
	items, err := s.Store.List(c.Request.Context(), q)
	if err != nil {
		storeError(c, err)
		return
	}
	Success(c, http.StatusOK, items)
}

func (s *Server) asset(c *gin.Context) {
	app, ok := s.app(c, true, func(m *config.Modules) bool { return m.Store })
	if !ok {
		return
	}
	q, ok := storeQuery(c, app.ID, false)
	if !ok {
		return
	}
	item, err := s.Store.Detail(c.Request.Context(), app.ID, c.Param("category"), c.Param("asset_id"), q)
	if err != nil {
		storeError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	Success(c, http.StatusOK, item)
}

func storeError(c *gin.Context, err error) {
	if errors.Is(err, store.ErrQuery) {
		invalid(c, err.Error())
		return
	}
	fail(c, err)
}

func (s *Server) media(c *gin.Context) {
	w := &fileResponse{ResponseWriter: c.Writer}
	if !s.Store.ServeMedia(w, c.Request, c.Param("filepath")) {
		fail(c, sql.ErrNoRows)
		return
	}
	w.finish(c)
}

func (s *Server) adapter(c *gin.Context, kind string) (config.App, bool) {
	app, ok := s.app(c, true, func(m *config.Modules) bool { return m.Updates })
	if !ok {
		return app, false
	}
	enabled := map[string]bool{"tauri": app.UpdaterAdapters.Tauri, "electron": app.UpdaterAdapters.Electron,
		"sparkle": app.UpdaterAdapters.Sparkle}
	if !enabled[kind] {
		fail(c, sql.ErrNoRows)
		return app, false
	}
	c.Header("Cache-Control", "no-store")
	return app, true
}

func (s *Server) tauri(c *gin.Context) {
	app, ok := s.adapter(c, "tauri")
	if !ok {
		return
	}
	q := update.Query{Platform: update.TauriTarget(c.Param("target")), Arch: update.DesktopArch(c.Param("arch")),
		Channel: normalizeChannel(c.Query("channel")), Current: c.Param("current_version"), Device: c.Query("device_id"), Adapter: "tauri"}
	if q.Arch == "" {
		invalid(c, "unsupported Tauri architecture")
		return
	}
	if !updateQuery(c, q) {
		return
	}
	r, err := s.Updates.Latest(c.Request.Context(), app, q)
	if err != nil {
		fail(c, err)
		return
	}
	s.Metrics.Count("updates", 0)
	if !r.HasUpdate {
		c.Status(http.StatusNoContent)
		return
	}
	c.JSON(http.StatusOK, update.Tauri(r))
}

func (s *Server) electron(c *gin.Context) {
	app, ok := s.adapter(c, "electron")
	if !ok {
		return
	}
	q := update.Query{Platform: update.ElectronPlatform(c.Param("filename")), Arch: update.DesktopArch(c.DefaultQuery("arch", "x64")),
		Channel: c.Param("channel"), Device: c.Query("device_id"), Adapter: "electron"}
	if q.Platform == "" {
		fail(c, sql.ErrNoRows)
		return
	}
	if q.Arch == "" {
		invalid(c, "unsupported Electron architecture")
		return
	}
	if !updateQuery(c, q) {
		return
	}
	r, err := s.Updates.Latest(c.Request.Context(), app, q)
	if err != nil {
		fail(c, err)
		return
	}
	s.Metrics.Count("updates", 0)
	if r.Asset == nil {
		fail(c, sql.ErrNoRows)
		return
	}
	body, err := update.Electron(r)
	if err != nil {
		fail(c, err)
		return
	}
	c.Data(http.StatusOK, "application/yaml; charset=utf-8", body)
}

func (s *Server) sparkle(c *gin.Context) {
	app, ok := s.adapter(c, "sparkle")
	if !ok {
		return
	}
	q := update.Query{Platform: "macos", Arch: update.DesktopArch(c.DefaultQuery("arch", "universal")),
		Channel: normalizeChannel(c.Query("channel")), Device: c.Query("device_id"), Adapter: "sparkle"}
	if q.Arch == "" {
		invalid(c, "unsupported Sparkle architecture")
		return
	}
	if !updateQuery(c, q) {
		return
	}
	r, err := s.Updates.Latest(c.Request.Context(), app, q)
	if err != nil {
		fail(c, err)
		return
	}
	s.Metrics.Count("updates", 0)
	body, err := update.Sparkle(app.Name, r)
	if err != nil {
		fail(c, err)
		return
	}
	c.Data(http.StatusOK, "application/rss+xml; charset=utf-8", body)
}
