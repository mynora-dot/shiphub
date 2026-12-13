package api

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"time"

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
	Success(c, http.StatusOK, gin.H{
		"storage_policy": cfg.StoragePolicy, "storage_providers": cfg.StorageProviders,
		"cache": gin.H{"size_bytes": total, "max_bytes": cfg.StoragePolicy.LocalCacheMaxMB * config.MiB, "files": files},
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
	}
	if !decode(c, &body, 16<<10, false) {
		return
	}
	err := s.Config.Edit(func(cfg *config.Config) error {
		cfg.StorageProviders[body.ID] = body.Provider
		return nil
	})
	if err != nil {
		s.configError(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"id": body.ID, "provider": s.Config.Get().StorageProviders[body.ID]})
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
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	latency, err := p.HealthCheck(ctx)
	var message string
	if err != nil {
		message = err.Error()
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
