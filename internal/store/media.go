package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"path"
	"strings"

	"golang.org/x/image/webp"
	"shiphub/internal/config"
	"shiphub/internal/github"
	"shiphub/internal/storage"
)

var ErrMedia = errors.New("expected a valid WebP or PNG image of at most 100 KiB")

func PutMedia(ctx context.Context, local *storage.Local, app, extension string, raw []byte) (string, error) {
	if (app != "shared" && !config.ID(app)) || len(raw) == 0 || len(raw) > MaxPreview {
		return "", ErrMedia
	}
	var info image.Config
	var err error
	switch extension {
	case ".webp":
		if len(raw) < 20 || uint64(binary.LittleEndian.Uint32(raw[4:8]))+8 != uint64(len(raw)) {
			return "", ErrMedia
		}
		info, err = webp.DecodeConfig(bytes.NewReader(raw))
	case ".png":
		info, err = png.DecodeConfig(bytes.NewReader(raw))
	default:
		return "", ErrMedia
	}
	if err != nil || info.Width <= 0 || info.Height <= 0 || info.Width > 4096 || info.Height > 4096 {
		return "", ErrMedia
	}
	key := fmt.Sprintf("media/%s/%x%s", app, sha256.Sum256(raw), extension)
	if err := local.PutObject(ctx, key, bytes.NewReader(raw), int64(len(raw)), ""); err != nil {
		return "", err
	}
	return "/api/v1/" + key, nil
}

func (s *Service) ServeMedia(w http.ResponseWriter, r *http.Request, name string) bool {
	app, file, ok := strings.Cut(strings.TrimPrefix(name, "/"), "/")
	if !ok || app != "shared" && !config.ID(app) {
		return false
	}
	extension := path.Ext(file)
	if (extension != ".webp" && extension != ".png") || github.SHA256(strings.TrimSuffix(file, extension)) == "" {
		return false
	}
	local, err := s.Storage.Local(s.Config())
	if err != nil {
		return false
	}
	f, info, err := local.Open("media/" + app + "/" + file)
	if err != nil {
		return false
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/"+strings.TrimPrefix(extension, "."))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("ETag", `"`+strings.TrimSuffix(file, extension)+`"`)
	http.ServeContent(w, r, file, info.ModTime(), f)
	return true
}
