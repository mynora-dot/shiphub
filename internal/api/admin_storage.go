package api

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"shiphub/internal/config"
	"shiphub/internal/db"
	"shiphub/internal/storage"
)

func (s *Server) storageList(c *gin.Context) {
	cfg := s.Config.Get()
	local, err := s.Storage.Local(cfg)
	if err != nil {
		fail(c, err)
		return
	}
	entries, total, err := local.Entries()
	if err != nil {
		fail(c, err)
		return
	}
	pinned, err := pinnedObjects(c.Request.Context(), s.DB)
	if err != nil {
		fail(c, err)
		return
	}
	type cacheFile struct {
		storage.CacheEntry
		Protected bool `json:"protected"`
	}
	files := make([]cacheFile, 0, len(entries))
	for _, entry := range entries {
		files = append(files, cacheFile{entry, strings.HasPrefix(entry.Key, "media/") || pinned[entry.Key]})
	}
	hints, err := s.DB.ListStorageCredentialHints(c.Request.Context())
	if err != nil {
		fail(c, err)
		return
	}
	cdnHints, err := s.DB.ListStorageCDNKeyHints(c.Request.Context())
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{
		"storage_policy": cfg.StoragePolicy, "storage_providers": cfg.StorageProviders,
		"credential_hints": hints,
		"cdn_key_hints":    cdnHints,
		"cache":            gin.H{"size_bytes": total, "max_bytes": cfg.StoragePolicy.LocalCacheMaxMB * config.MiB, "files": files},
	})
}

func (s *Server) storagePolicy(c *gin.Context) {
	err := s.Config.Edit(func(cfg *config.Config) error {
		return decodeBody(c, &cfg.StoragePolicy, 8<<10, false)
	})
	if err != nil {
		s.configError(c, err)
		return
	}
	Success(c, http.StatusOK, s.Config.Get().StoragePolicy)
}

func (s *Server) storageProvider(c *gin.Context) {
	var body struct {
		ID string `json:"id"`
		config.Provider
		AccessKeyID     string `json:"access_key_id"`
		AccessKeySecret string `json:"access_key_secret"`
		SessionToken    string `json:"session_token"`
		CDNAuthKey      string `json:"cdn_auth_key"`
	}
	if !decode(c, &body, 16<<10, false) {
		return
	}
	body.ID = strings.TrimSpace(body.ID)
	body.AccessKeyID = strings.TrimSpace(body.AccessKeyID)
	body.AccessKeySecret = strings.TrimSpace(body.AccessKeySecret)
	body.SessionToken = strings.TrimSpace(body.SessionToken)
	body.CDNAuthKey = strings.TrimSpace(body.CDNAuthKey)
	if !config.ID(body.ID) {
		invalid(c, "storage_providers: invalid provider name")
		return
	}
	hasNewCreds := body.AccessKeyID != "" || body.AccessKeySecret != ""
	hasNewCDNKey := body.CDNAuthKey != ""
	if hasNewCreds {
		if body.Provider.Type == "local" {
			invalid(c, "local storage provider does not accept OSS credentials")
			return
		}
		if body.AccessKeyID == "" || body.AccessKeySecret == "" {
			invalid(c, "access_key_id and access_key_secret must both be provided")
			return
		}
	}
	if hasNewCDNKey && body.Provider.Type == "local" {
		invalid(c, "local storage provider does not accept CDN auth key")
		return
	}
	_, existedBefore := s.Config.Get().StorageProviders[body.ID]
	var prevID, prevSec, prevSess, prevCDNKey string
	var hadPrevCreds, hadPrevCDNKey bool
	if hasNewCreds {
		if pid, psec, psess, err := s.DB.GetStorageCredentials(c.Request.Context(), s.Env.HMACSecret, body.ID); err == nil && pid != "" && psec != "" {
			prevID, prevSec, prevSess, hadPrevCreds = pid, psec, psess, true
		}
		if _, err := s.DB.UpsertStorageCredentials(c.Request.Context(), s.Env.HMACSecret, body.ID, body.AccessKeyID, body.AccessKeySecret, body.SessionToken); err != nil {
			invalid(c, err.Error())
			return
		}
		s.Storage.Invalidate(body.ID)
	}
	if hasNewCDNKey {
		if pkey, err := s.DB.GetStorageCDNKey(c.Request.Context(), s.Env.HMACSecret, body.ID); err == nil && pkey != "" {
			prevCDNKey, hadPrevCDNKey = pkey, true
		}
		if _, err := s.DB.UpsertStorageCDNKey(c.Request.Context(), s.Env.HMACSecret, body.ID, body.CDNAuthKey); err != nil {
			if hasNewCreds {
				if hadPrevCreds {
					_, _ = s.DB.UpsertStorageCredentials(c.Request.Context(), s.Env.HMACSecret, body.ID, prevID, prevSec, prevSess)
				} else if !existedBefore {
					_ = s.DB.DeleteStorageCredentials(c.Request.Context(), body.ID)
				}
				s.Storage.Invalidate(body.ID)
			}
			invalid(c, err.Error())
			return
		}
		s.Storage.Invalidate(body.ID)
	}
	err := s.Config.Edit(func(cfg *config.Config) error {
		cfg.StorageProviders[body.ID] = body.Provider
		return nil
	})
	if err != nil {
		if hasNewCreds {
			if hadPrevCreds {
				_, _ = s.DB.UpsertStorageCredentials(c.Request.Context(), s.Env.HMACSecret, body.ID, prevID, prevSec, prevSess)
			} else if !existedBefore {
				_ = s.DB.DeleteStorageCredentials(c.Request.Context(), body.ID)
			}
		}
		if hasNewCDNKey {
			if hadPrevCDNKey {
				_, _ = s.DB.UpsertStorageCDNKey(c.Request.Context(), s.Env.HMACSecret, body.ID, prevCDNKey)
			} else if existedBefore || hadPrevCreds {
				_, _ = s.DB.UpsertStorageCDNKey(c.Request.Context(), s.Env.HMACSecret, body.ID, "")
			} else {
				_ = s.DB.DeleteStorageCredentials(c.Request.Context(), body.ID)
			}
		}
		if hasNewCreds || hasNewCDNKey {
			s.Storage.Invalidate(body.ID)
		}
		s.configError(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"id": body.ID, "provider": s.Config.Get().StorageProviders[body.ID]})
}

func (s *Server) deleteStorageProvider(c *gin.Context) {
	id := strings.TrimSpace(c.Param("provider"))
	if id == "" || id == "local" {
		invalid(c, "local storage provider cannot be deleted")
		return
	}
	cfg := s.Config.Get()
	if cfg.StoragePolicy.DefaultLargeStorage == id {
		invalid(c, "storage provider is set as default_large_storage")
		return
	}
	if cfg.StoragePolicy.DocsStorage == id {
		invalid(c, "storage provider is set as docs_storage")
		return
	}
	if cfg.GlobalDocs.Storage == id {
		invalid(c, "storage provider is currently used by global_docs")
		return
	}
	for _, app := range cfg.Apps {
		if app.Storage == id {
			invalid(c, "storage provider is currently used by app "+app.ID)
			return
		}
	}
	err := s.Config.Edit(func(next *config.Config) error {
		if _, ok := next.StorageProviders[id]; !ok {
			return sql.ErrNoRows
		}
		delete(next.StorageProviders, id)
		return nil
	})
	if err != nil {
		s.configError(c, err)
		return
	}
	_ = s.DB.DeleteStorageCredentials(c.Request.Context(), id)
	s.Storage.Invalidate(id)
	Success(c, http.StatusOK, gin.H{"deleted": id})
}

func (s *Server) storageTest(c *gin.Context) {
	cfg := s.Config.Get()
	name := c.Param("provider")
	if provider, exists := cfg.StorageProviders[name]; !exists || !provider.Enabled {
		fail(c, sql.ErrNoRows)
		return
	}
	p, err := s.Storage.Get(cfg, name)
	if err != nil {
		fail(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), providerProbeTimeout)
	defer cancel()
	latency, err := p.HealthCheck(ctx)
	var message string
	if err != nil {
		message = err.Error()
	}
	if s.Monitor != nil && p.IsRemote() {
		s.Monitor.RecordProbe(c.Request.Context(), name, err == nil, latency.Milliseconds(), message)
	}
	Success(c, http.StatusOK, gin.H{"ok": err == nil, "latency_ms": latency.Milliseconds(), "error": message})
}

func pinnedObjects(ctx context.Context, database *db.DB) (map[string]bool, error) {
	rows, err := database.Read.QueryContext(ctx, `SELECT object_key FROM store_assets WHERE storage_provider='local' AND status='active'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := make(map[string]bool)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys[key] = true
	}
	return keys, rows.Err()
}

func (s *Server) CleanupCache(ctx context.Context) error {
	cfg := s.Config.Get()
	local, err := s.Storage.Local(cfg)
	if err != nil {
		return err
	}
	pinned, err := pinnedObjects(ctx, s.DB)
	if err != nil {
		return err
	}
	_, err = local.Purge(ctx, cfg.StoragePolicy.LocalCacheMaxMB*config.MiB, false, func(key string) bool { return pinned[key] })
	return err
}

func (s *Server) purgeCache(c *gin.Context) {
	var input struct {
		Key string `json:"object_key"`
	}
	if !decode(c, &input, 8<<10, true) {
		return
	}
	cfg, ctx := s.Config.Get(), c.Request.Context()
	local, err := s.Storage.Local(cfg)
	if err != nil {
		fail(c, err)
		return
	}
	pinned, err := pinnedObjects(ctx, s.DB)
	if err != nil {
		fail(c, err)
		return
	}
	var removed int
	if input.Key != "" {
		if strings.HasPrefix(input.Key, "media/") {
			invalid(c, "media cannot be purged")
			return
		}
		if pinned[input.Key] {
			invalid(c, "active local store packages cannot be purged individually")
			return
		}
		if _, err := local.StatObject(ctx, input.Key); err == nil {
			if err := local.DeleteObject(ctx, input.Key); err != nil {
				fail(c, err)
				return
			}
			removed = 1
		} else {
			fail(c, sql.ErrNoRows)
			return
		}
	} else {
		removed, err = local.Purge(ctx, cfg.StoragePolicy.LocalCacheMaxMB*config.MiB, true, func(k string) bool { return pinned[k] })
		if err != nil {
			fail(c, err)
			return
		}
	}
	Success(c, http.StatusOK, gin.H{"removed": removed})
}
