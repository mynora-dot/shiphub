package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"shiphub/internal/backup"
	"shiphub/internal/config"
	"shiphub/internal/crash"
	"shiphub/internal/remoteconfig"
	"shiphub/internal/update"
)

func (s *Server) publicConfig(c *gin.Context) {
	app, ok := s.app(c, true, func(m *config.Modules) bool { return m.RemoteConfig })
	if !ok {
		return
	}
	item, err := s.RemoteConfig.Get(c.Request.Context(), app.ID)
	if err != nil {
		fail(c, err)
		return
	}
	c.Header("ETag", item.ETag)
	c.Header("Cache-Control", "private, no-cache, no-transform")
	if remoteconfig.Matches(c.GetHeader("If-None-Match"), item.ETag) {
		c.Status(http.StatusNotModified)
		return
	}
	Success(c, http.StatusOK, item.Data)
}

func (s *Server) adminConfig(c *gin.Context) {
	app, ok := s.app(c, false, nil)
	if !ok {
		return
	}
	item, err := s.RemoteConfig.Get(c.Request.Context(), app.ID)
	respondConfig(c, item, err)
}

func (s *Server) setConfig(c *gin.Context) {
	app, ok := s.app(c, false, nil)
	if !ok {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, remoteconfig.MaxBytes))
	if err != nil {
		Failure(c, http.StatusRequestEntityTooLarge, Invalid, remoteconfig.ErrInvalid.Error())
		return
	}
	item, err := s.RemoteConfig.Put(c.Request.Context(), app.ID, raw)
	respondConfig(c, item, err)
}

func respondConfig(c *gin.Context, item remoteconfig.Item, err error) {
	if errors.Is(err, remoteconfig.ErrInvalid) {
		invalid(c, err.Error())
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	c.Header("ETag", item.ETag)
	Success(c, http.StatusOK, item)
}

func (s *Server) whitelist(c *gin.Context) {
	app, ok := s.app(c, false, nil)
	if !ok {
		return
	}
	items, err := s.Updates.Whitelist(c.Request.Context(), app.ID)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, items)
}

func (s *Server) whitelistAdd(c *gin.Context) {
	app, ok := s.app(c, false, nil)
	if !ok {
		return
	}
	var input struct {
		ID   string `json:"device_id"`
		Note string `json:"note"`
	}
	if !decode(c, &input, 8<<10, false) {
		return
	}
	item, err := s.Updates.AllowDevice(c.Request.Context(), app.ID, input.ID, input.Note)
	if err != nil {
		deviceError(c, err)
		return
	}
	Success(c, http.StatusOK, item)
}

func (s *Server) whitelistRemove(c *gin.Context) {
	app, ok := s.app(c, false, nil)
	if !ok {
		return
	}
	var input struct {
		ID string `json:"device_id"`
	}
	if input.ID = c.Query("device_id"); input.ID == "" && !decode(c, &input, 8<<10, false) {
		return
	}
	if err := s.Updates.RemoveDevice(c.Request.Context(), app.ID, input.ID); err != nil {
		deviceError(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"device_id": input.ID})
}

func deviceError(c *gin.Context, err error) {
	if errors.Is(err, update.ErrDevice) {
		invalid(c, err.Error())
		return
	}
	fail(c, err)
}

func (s *Server) addCrash(c *gin.Context) {
	app, ok := s.app(c, true, func(m *config.Modules) bool { return m.CrashReport })
	if !ok {
		return
	}
	if c.Request.ContentLength > crash.MaxBody {
		Failure(c, http.StatusRequestEntityTooLarge, Invalid, "crash report exceeds 32 KiB")
		return
	}
	var item crash.Report
	if err := decodeBody(c, &item, crash.MaxBody, false); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			Failure(c, http.StatusRequestEntityTooLarge, Invalid, "crash report exceeds 32 KiB")
			return
		}
		invalid(c, "invalid crash report JSON")
		return
	}
	id, err := s.Crashes.Add(c.Request.Context(), app.ID, item)
	if errors.Is(err, crash.ErrInvalid) {
		invalid(c, err.Error())
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusAccepted, gin.H{"id": id})
}

func (s *Server) createBackup(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Minute)
	defer cancel()
	result, err := s.Backup.Create(ctx)
	switch {
	case errors.Is(err, backup.ErrPassphrase):
		Failure(c, http.StatusServiceUnavailable, Internal, "encrypted backup is not configured")
	case errors.Is(err, backup.ErrBusy), errors.Is(err, config.ErrFileChanged):
		Failure(c, http.StatusConflict, Invalid, err.Error())
	case result.Status == "upload_failed":
		Failure(c, http.StatusBadGateway, Upstream, "local encrypted backup saved but OSS upload failed")
	case err != nil:
		fail(c, err)
	default:
		Success(c, http.StatusCreated, result)
	}
}

func (s *Server) crashes(c *gin.Context) {
	page, size, ok := pageQuery(c)
	if !ok {
		return
	}
	app := c.Query("app_id")
	if app != "" && !config.ID(app) {
		invalid(c, "invalid app_id format")
		return
	}
	items, count, err := s.Crashes.List(c.Request.Context(), app, size, (page-1)*size)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"items": items, "total": count, "page": page, "page_size": size})
}

func (s *Server) crashGroups(c *gin.Context) {
	app := c.Query("app_id")
	if app != "" && !config.ID(app) {
		invalid(c, "invalid app_id format")
		return
	}
	status := c.Query("status")
	if status != "" && status != "open" && status != "resolved" && status != "ignored" {
		invalid(c, "invalid status filter")
		return
	}
	groups, err := s.Crashes.ListGroups(c.Request.Context(), app, status)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, groups)
}

func (s *Server) updateCrashGroupStatus(c *gin.Context) {
	fp := c.Param("fingerprint")
	var in struct {
		AppID  string `json:"app_id"`
		Status string `json:"status"`
	}
	if !decode(c, &in, 4<<10, false) {
		return
	}
	if err := s.Crashes.SetGroupStatus(c.Request.Context(), fp, in.AppID, in.Status); err != nil {
		if errors.Is(err, crash.ErrInvalid) {
			invalid(c, err.Error())
			return
		}
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"fingerprint": fp, "status": in.Status})
}
