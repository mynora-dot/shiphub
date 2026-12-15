package update

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"time"

	"shiphub/internal/github"
	"shiphub/internal/storage"
)

var ErrUnavailable = errors.New("artifact source is unavailable")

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
	if r.Method == http.MethodHead {
		setDownloadHeaders(w, asset)
		w.Header().Set("Content-Length", strconv.FormatInt(asset.Size, 10))
		w.WriteHeader(http.StatusOK)
		return nil
	}
	storageRevision := storage.Fingerprint(cfg.StorageProviders[asset.Storage])
	if asset.Storage != "local" && asset.Status == "synced" && asset.ProviderRevision == storageRevision {
		if provider, err := s.Storage.Get(cfg, asset.Storage); err == nil {
			var maxTTL time.Duration
			if cfg.StoragePolicy.MaxSignTTLSeconds > 0 {
				maxTTL = time.Duration(cfg.StoragePolicy.MaxSignTTLSeconds) * time.Second
			}
			location, err := provider.PresignGetURL(r.Context(), asset.Key, asset.Filename, maxTTL)
			if err == nil {
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Referrer-Policy", "no-referrer")
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
				if r.Method == http.MethodGet && s.Metrics != nil {
					s.Metrics.Count(claims.Kind, claims.ID)
					s.Metrics.Count("oss_downloads", 0)
				}
				return nil
			}
		}
	}
	local, err := s.Storage.Local(cfg)
	if err != nil {
		return err
	}
	if err := serveCache(w, r, local, asset); err == nil {
		s.countDownload(r, claims.Kind, claims.ID)
		return nil
	}
	if asset.Open == nil {
		return ErrUnavailable
	}

	var stream *mirror
	if r.Method == http.MethodGet && r.Header.Get("Range") == "" && r.Header.Get("If-None-Match") == "" &&
		r.Header.Get("If-Match") == "" && r.Header.Get("If-Modified-Since") == "" && r.Header.Get("If-Unmodified-Since") == "" {
		stream = &mirror{dst: w, request: r, asset: asset, remaining: asset.Size}
	}
	_, err, _ = s.flights.Do(asset.Key, func() (any, error) {
		if meta, err := local.StatObject(r.Context(), asset.Key); err == nil && meta.SizeBytes == asset.Size {
			return nil, nil
		}
		parent := s.Context
		if parent == nil {
			parent = context.WithoutCancel(r.Context())
		}
		ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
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
		src, err := asset.Open(ctx)
		if err != nil {
			return nil, err
		}
		defer src.Close()
		var target io.Writer
		if stream != nil {
			target = stream
		}
		hashes, err := storage.Receive(ctx, local, asset.Key, src, asset.Size, asset.SHA256, target)
		if err == nil && claims.Kind == "release" {
			result, writeErr := s.DB.Write.ExecContext(ctx, `UPDATE release_assets SET sha512=?,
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
	if stream != nil && stream.started {
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		s.countDownload(r, claims.Kind, claims.ID)
		return nil
	}
	if err != nil {
		return ErrUnavailable
	}
	if err := serveCache(w, r, local, asset); err != nil {
		return ErrUnavailable
	}
	s.countDownload(r, claims.Kind, claims.ID)
	return nil
}

func (s *Service) countDownload(r *http.Request, kind string, id int64) {
	if r.Method == http.MethodGet && s.Metrics != nil {
		s.Metrics.Count(kind, id)
	}
}

func setDownloadHeaders(w http.ResponseWriter, asset Download) {
	w.Header().Set("Content-Disposition", storage.Disposition(asset.Filename))
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"`+asset.SHA256+`"`)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Accept-Ranges", "bytes")
}

func serveCache(w http.ResponseWriter, r *http.Request, local *storage.Local, asset Download) error {
	f, info, err := local.Open(asset.Key)
	if err != nil {
		return err
	}
	defer f.Close()
	if info.Size() != asset.Size {
		return fs.ErrInvalid
	}
	setDownloadHeaders(w, asset)
	http.ServeContent(w, r, asset.Filename, info.ModTime(), f)
	return nil
}

type mirror struct {
	dst       http.ResponseWriter
	request   *http.Request
	asset     Download
	remaining int64
	started   bool
	failed    bool
}

func (m *mirror) Write(buf []byte) (int, error) {
	if m.failed || m.request.Context().Err() != nil || m.remaining == 0 {
		return len(buf), nil
	}
	chunk := buf
	if int64(len(chunk)) > m.remaining {
		chunk = chunk[:m.remaining]
	}
	if !m.started {
		setDownloadHeaders(m.dst, m.asset)
		m.dst.Header().Set("Content-Length", strconv.FormatInt(m.asset.Size, 10))
		m.dst.WriteHeader(http.StatusOK)
		m.started = true
	}
	controller := http.NewResponseController(m.dst)
	_ = controller.SetWriteDeadline(time.Now().Add(20 * time.Second))
	if _, err := m.dst.Write(chunk); err != nil {
		m.failed = true
	} else if err := controller.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		m.failed = true
	}
	_ = controller.SetWriteDeadline(time.Time{})
	m.remaining -= int64(len(chunk))
	// A client disconnect does not invalidate the verified cache for other requests.
	return len(buf), nil
}
