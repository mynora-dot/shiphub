package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"shiphub/internal/config"
	"shiphub/internal/storage"
)

const Retention = 14 * 24 * time.Hour

var ErrBusy = errors.New("backup already running")
var archiveName = regexp.MustCompile(`^shiphub-[0-9]{8}T[0-9]{6}Z-[a-zA-Z0-9]+\.tar\.gz\.enc$`)

type Service struct {
	Directory  string
	Passphrase string
	Config     func() *config.Config
	YAML       func() (string, string)
	Snapshot   func(context.Context, string) error
	Storage    *storage.Manager
	Remote     string
	mu         sync.Mutex
}

type Result struct {
	Filename  string    `json:"file_name"`
	Size      int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
	Target    string    `json:"target"`
	Status    string    `json:"status"`
}

func (s *Service) Create(ctx context.Context) (Result, error) {
	if len(s.Passphrase) < 16 {
		return Result{}, ErrPassphrase
	}
	if !s.mu.TryLock() {
		return Result{}, ErrBusy
	}
	defer s.mu.Unlock()
	cfg := s.Config()
	local, err := s.Storage.Local(cfg)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(s.Directory, 0700); err != nil {
		return Result{}, err
	}
	stage, err := os.MkdirTemp(s.Directory, ".backup-stage-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(stage)
	activeYAML, validation := s.YAML()
	if activeYAML == "" {
		return Result{}, fmt.Errorf("apps.yaml snapshot unavailable: %s", validation)
	}
	sqlitePath := filepath.Join(stage, "shiphub.db")
	if err := s.Snapshot(ctx, sqlitePath); err != nil {
		return Result{}, err
	}
	// Retry later if apps.yaml changed while the SQLite snapshot was taken.
	if currentYAML, _ := s.YAML(); currentYAML != activeYAML || s.Config() != cfg {
		return Result{}, config.ErrFileChanged
	}
	now := time.Now().UTC()
	result := Result{CreatedAt: now, Status: "ok", Target: "local"}
	part, err := os.CreateTemp(s.Directory, ".encrypted-*.part")
	if err != nil {
		return Result{}, err
	}
	defer os.Remove(part.Name())
	defer part.Close()
	if err := s.archive(ctx, part, sqlitePath, activeYAML, local); err != nil {
		return Result{}, err
	}
	if err := part.Sync(); err != nil {
		return Result{}, err
	}
	info, err := part.Stat()
	if err != nil {
		return Result{}, err
	}
	result.Filename = "shiphub-" + now.Format("20060102T150405Z") + "-" +
		strings.TrimSuffix(strings.TrimPrefix(filepath.Base(part.Name()), ".encrypted-"), ".part") + ".tar.gz.enc"
	result.Size = info.Size()
	if err := part.Close(); err != nil {
		return Result{}, err
	}
	output := filepath.Join(s.Directory, result.Filename)
	if err := os.Rename(part.Name(), output); err != nil {
		return Result{}, err
	}
	var uploadErr error
	if s.Remote != "" {
		result.Target = s.Remote
		if uploadErr = s.upload(ctx, cfg, output, result); uploadErr != nil {
			result.Status = "upload_failed"
		}
	}
	return result, errors.Join(uploadErr, s.saveResult(output, result), s.prune(now))
}

func (s *Service) saveResult(archive string, result Result) error {
	file, err := os.CreateTemp(s.Directory, ".backup-result-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := json.NewEncoder(file).Encode(result); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), archive+".json")
}

func (s *Service) archive(ctx context.Context, dst io.Writer, database, yaml string, local *storage.Local) error {
	encryption, err := startEncryption(dst, s.Passphrase)
	if err != nil {
		return err
	}
	compressor := gzip.NewWriter(encryption)
	archive := tar.NewWriter(compressor)
	appendFile := func(name string, src io.Reader, size int64) error {
		if err := archive.WriteHeader(&tar.Header{Name: name, Size: size, Mode: 0600}); err != nil {
			return err
		}
		_, err := io.Copy(archive, storage.ContextReader{Context: ctx, Reader: src})
		return err
	}
	file, err := os.Open(database)
	if err != nil {
		return err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	if err := appendFile("shiphub.db", file, stat.Size()); err != nil {
		return err
	}
	if err := appendFile("apps.yaml", strings.NewReader(yaml), int64(len(yaml))); err != nil {
		return err
	}
	entries, _, err := local.Entries()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Key, "media/") || entry.SizeBytes > 100<<10 {
			continue
		}
		f, info, err := local.Open(entry.Key)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		err = appendFile(entry.Key, f, info.Size())
		f.Close()
		if err != nil {
			return err
		}
	}
	return errors.Join(archive.Close(), compressor.Close(), encryption.Close())
}

func (s *Service) upload(ctx context.Context, cfg *config.Config, file string, result Result) error {
	provider, err := s.Storage.Get(cfg, s.Remote)
	if err != nil {
		return err
	}
	if !provider.IsRemote() {
		return errors.New("SHIPHUB_BACKUP_PROVIDER must be a remote storage driver")
	}
	body, err := os.Open(file)
	if err != nil {
		return err
	}
	defer body.Close()
	return provider.PutObject(ctx, path.Join("backups", result.Filename), body, result.Size, "application/octet-stream")
}

func (s *Service) prune(now time.Time) error {
	files, err := os.ReadDir(s.Directory)
	if err != nil {
		return err
	}
	var result error
	for _, file := range files {
		if !archiveName.MatchString(file.Name()) {
			continue
		}
		info, err := file.Info()
		if err == nil && info.Mode().IsRegular() && info.ModTime().Before(now.Add(-Retention)) {
			archive := filepath.Join(s.Directory, file.Name())
			err = os.Remove(archive)
			if err == nil || errors.Is(err, os.ErrNotExist) {
				err = os.Remove(archive + ".json")
			}
		}
		if !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}
	return result
}

func (s *Service) Latest() (*Result, error) {
	files, err := os.ReadDir(s.Directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var latest *Result
	for _, entry := range files {
		if !archiveName.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || latest != nil && !info.ModTime().After(latest.CreatedAt) {
			continue
		}
		latest = &Result{Filename: entry.Name(), Size: info.Size(), CreatedAt: info.ModTime().UTC(), Target: "local", Status: "ok"}
	}
	if latest == nil {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(s.Directory, latest.Filename+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return latest, nil
	}
	if err != nil {
		return nil, err
	}
	var result Result
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func DecryptFile(input, output, secret string) error {
	if _, err := os.Lstat(output); err == nil {
		return fmt.Errorf("restore output already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	source, err := os.Open(input)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.CreateTemp(filepath.Dir(output), ".restore-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(target.Name())
	defer target.Close()
	if err := decrypt(target, source, secret); err != nil {
		return err
	}
	if err := target.Sync(); err != nil {
		return err
	}
	if err := target.Close(); err != nil {
		return err
	}
	// Linking publishes a complete archive and will fail if output now exists.
	return os.Link(target.Name(), output)
}
