package update

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"shiphub/internal/github"
	"shiphub/internal/storage"
)

var ErrUnavailable = errors.New("artifact source is unavailable")
var ErrWarming = errors.New("artifact verification in progress, retry shortly")

type clientIPKey struct{}

// WithClientIP attaches the resolved client IP to the request context for traffic attribution.
func WithClientIP(ctx context.Context, ip string) context.Context {
	if ip == "" {
		return ctx
	}
	return context.WithValue(ctx, clientIPKey{}, ip)
}

func clientIPFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(clientIPKey{}).(string); ok {
		return v
	}
	return ""
}

// Serve returns an error only when the response has not started.
func (s *Service) Serve(w http.ResponseWriter, r *http.Request, signed string) error {
	claims, err := s.Signer.Verify(signed)
	if err != nil {
		return err
	}
	var asset Download
	switch claims.Kind {
	case "release":
		asset, err = s.releaseDownload(r.Context(), claims.ID)
	case "store":
		if s.StoreDownload == nil {
			return sql.ErrNoRows
		}
		asset, err = s.StoreDownload(r.Context(), claims.ID)
	}
	if err != nil {
		return err
	}
	if asset.Revision != claims.Revision || validateAsset(asset) != nil {
		return sql.ErrNoRows
	}
	cfg := s.Config()
	var origin storage.RemoteReader
	storageRevision := storage.Fingerprint(cfg.StorageProviders[asset.Storage])
	if asset.Storage != "local" && asset.Status == "synced" && asset.ProviderRevision == storageRevision {
		if provider, err := s.Storage.Get(cfg, asset.Storage); err == nil {
			origin, _ = provider.(storage.RemoteReader)
			var maxTTL time.Duration
			if cfg.StoragePolicy.MaxSignTTLSeconds > 0 {
				maxTTL = time.Duration(cfg.StoragePolicy.MaxSignTTLSeconds) * time.Second
			}
			location, err := provider.PresignGetURL(r.Context(), asset.Key, asset.Filename, maxTTL)
			if err == nil && origin != nil && origin.CanRedirect(r, asset.Key, location, asset.Size) {
				if r.Method == http.MethodHead {
					setDownloadHeaders(w, asset)
					w.Header().Set("Content-Length", strconv.FormatInt(asset.Size, 10))
					w.WriteHeader(http.StatusOK)
					return nil
				}
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Referrer-Policy", "no-referrer")
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
				if r.Method == http.MethodGet {
					if s.Metrics != nil {
						s.Metrics.Count(claims.Kind, claims.ID)
						s.Metrics.Count("oss_downloads", 0)
						if asset.Size > 0 {
							s.Metrics.Add("download_bytes", 0, asset.Size)
							s.Metrics.Add("oss_download_bytes", 0, asset.Size)
						}
					}
					if s.OnDownload != nil {
						s.OnDownload(clientIPFromContext(r.Context()), asset.AppID, asset.Filename, asset.Size, true)
					}
				}
				return nil
			}
		}
	}
	local, err := s.Storage.Local(cfg)
	if err != nil {
		return err
	}
	if written, err := serveCache(w, r, local, asset); err == nil {
		s.countDownload(r, claims.Kind, claims.ID, asset, written)
		return nil
	}
	if asset.Open == nil {
		return ErrUnavailable
	}

	parent := s.Context
	if parent == nil {
		parent = context.WithoutCancel(r.Context())
	}
	result := s.flights.DoChan(asset.Key, func() (any, error) {
		timeout := s.TransferTimeout
		if timeout <= 0 {
			timeout = 2 * time.Hour
		}
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		if s.ResolveToken != nil {
			var tokenID string
			if asset.AppID == "*" {
				tokenID = cfg.SharedAssetsRepo.GitHubTokenID
			} else if app, ok := cfg.App(asset.AppID); ok {
				tokenID = app.GitHubTokenID
			}
			if tok, err := s.ResolveToken(ctx, tokenID); err == nil && tok != "" {
				ctx = github.WithToken(ctx, tok)
			}
		}
		var hashes storage.Digests
		var err error
		if origin != nil {
			hashes, err = local.Stage(ctx, asset.Key, asset.Size, asset.SHA256, func(ctx context.Context) (io.ReadCloser, error) {
				return origin.OpenObject(ctx, asset.Key)
			})
		}
		if origin == nil || err != nil {
			hashes, err = local.Stage(ctx, asset.Key, asset.Size, asset.SHA256, asset.Open)
		}
		if err != nil && claims.Kind == "release" && ctx.Err() == nil {
			// Keep the expected digest so a previously issued link can recover.
			_, _ = s.DB.Write.ExecContext(ctx, `UPDATE release_assets SET sync_status='failed',sha512='',sync_error=?
				WHERE id=? AND source_revision=? AND sync_status=? AND provider_revision=?`,
				ErrUnavailable.Error(), claims.ID, claims.Revision, asset.Status, asset.ProviderRevision)
		}
		if err == nil && claims.Kind == "release" {
			result, writeErr := s.DB.Write.ExecContext(ctx, `UPDATE release_assets SET sha512=?,
				sync_error=CASE WHEN storage_provider='local' THEN '' ELSE sync_error END,
				sync_status=CASE WHEN storage_provider='local' THEN 'synced' ELSE sync_status END
				WHERE id=? AND source_revision=? AND EXISTS(SELECT 1 FROM releases r
					WHERE r.id=release_assets.release_id AND r.retention_pruned=0)`, hashes.SHA512, claims.ID, claims.Revision)
			if writeErr == nil {
				if changed, err := result.RowsAffected(); err == nil && changed == 0 {
					// A download already in progress can finish after its release was retired.
					var referenced bool
					if err := s.DB.Read.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM release_assets a
						JOIN releases r ON r.id=a.release_id WHERE r.app_id=? AND a.object_key=? AND r.retention_pruned=0)`,
						asset.AppID, asset.Key).Scan(&referenced); err == nil && !referenced {
						_ = local.DeleteObject(ctx, asset.Key)
					}
					return nil, nil
				}
			}
			if asset.Storage != "local" && asset.Status != "synced" && s.Retry != nil {
				s.Retry(asset.AppID)
			}
		}
		return nil, err
	})
	// An unverified prefix cannot be served safely. Let resume clients retry
	// while the same background fill continues, even if they disconnect.
	var wait <-chan time.Time
	if r.Header.Get("Range") != "" {
		wait = time.After(350 * time.Millisecond)
	}
	select {
	case completed := <-result:
		if completed.Err != nil {
			return ErrUnavailable
		}
	case <-wait:
		return ErrWarming
	case <-r.Context().Done():
		return r.Context().Err()
	}
	written, err := serveCache(w, r, local, asset)
	if err != nil {
		return ErrUnavailable
	}
	s.countDownload(r, claims.Kind, claims.ID, asset, written)
	return nil
}

func (s *Service) countDownload(r *http.Request, kind string, id int64, asset Download, bytes int64) {
	if r.Method != http.MethodGet {
		return
	}
	if s.Metrics != nil {
		s.Metrics.Count(kind, id)
		if bytes > 0 {
			s.Metrics.Add("download_bytes", 0, bytes)
		}
	}
	if s.OnDownload != nil {
		s.OnDownload(clientIPFromContext(r.Context()), asset.AppID, asset.Filename, bytes, false)
	}
}

type countingResponseWriter struct {
	http.ResponseWriter
	written int64
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.written += int64(n)
	return n, err
}

func (w *countingResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *countingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func setDownloadHeaders(w http.ResponseWriter, asset Download) {
	w.Header().Set("Content-Disposition", storage.Disposition(asset.Filename))
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"`+asset.SHA256+`"`)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Accept-Ranges", "bytes")
}

func serveCache(w http.ResponseWriter, r *http.Request, local *storage.Local, asset Download) (int64, error) {
	f, _, err := local.OpenVerified(r.Context(), asset.Key, asset.Size, asset.SHA256)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	setDownloadHeaders(w, asset)
	cw := &countingResponseWriter{ResponseWriter: w}
	http.ServeContent(cw, r, asset.Filename, info.ModTime(), f)
	return cw.written, nil
}
