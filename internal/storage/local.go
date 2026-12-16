package storage

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"shiphub/internal/config"
)

type Local struct {
	root     string
	mu       sync.Mutex
	verified map[string]verifiedFile
}

func NewLocal(root string) (*Local, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	return &Local{root: root}, nil
}

func (l *Local) Name() string   { return "local" }
func (l *Local) Type() string   { return "local" }
func (l *Local) IsRemote() bool { return false }

func ValidKey(key string) bool {
	if !config.Path(key) || strings.ContainsAny(key, `<>|*"`) {
		return false
	}
	for _, segment := range strings.Split(key, "/") {
		if strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") || !filepath.IsLocal(filepath.FromSlash(segment)) {
			return false
		}
	}
	return true
}

func (l *Local) file(key string) (string, error) {
	if !ValidKey(key) {
		return "", errors.New("invalid storage object key")
	}
	// Only ShipHub may write to the cache directory. Reject existing symlink components.
	current := l.root
	for _, segment := range strings.Split(key, "/") {
		current = filepath.Join(current, segment)
		info, err := os.Lstat(current)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("symlink in cache path")
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	return current, nil
}

func (l *Local) Write(key string, write func(io.Writer) error) error {
	path, err := l.file(key)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	part, err := os.CreateTemp(dir, ".object-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(part.Name())
	defer part.Close()
	if err := write(part); err != nil {
		return err
	}
	if err := part.Sync(); err != nil {
		return err
	}
	if err := part.Close(); err != nil {
		return err
	}
	return os.Rename(part.Name(), path)
}

type ContextReader struct {
	Context context.Context
	Reader  io.Reader
}

func (r ContextReader) Read(p []byte) (int, error) {
	if err := r.Context.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func (l *Local) PutObject(ctx context.Context, key string, body io.Reader, size int64, _ string) error {
	return l.Write(key, func(w io.Writer) error {
		n, err := io.CopyBuffer(w, io.LimitReader(ContextReader{ctx, body}, size+1), make([]byte, 64<<10))
		if err == nil && n != size {
			err = errors.New("storage object size mismatch")
		}
		return err
	})
}

func (l *Local) Open(key string) (*os.File, fs.FileInfo, error) {
	path, err := l.file(key)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		if err == nil {
			err = fs.ErrNotExist
		}
		return nil, nil, err
	}
	now := time.Now()
	// Keep Last-Modified stable for Range validators while recording use for eviction.
	_ = os.Chtimes(path, now, info.ModTime())
	return f, info, nil
}

func (l *Local) StatObject(_ context.Context, key string) (*ObjectMeta, error) {
	path, err := l.file(key)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	return &ObjectMeta{Key: key, SizeBytes: info.Size()}, nil
}

func (l *Local) PresignGetURL(context.Context, string, string, time.Duration) (string, error) {
	return "", errors.New("local downloads use gateway tokens")
}

func (l *Local) DeleteObject(_ context.Context, key string) error {
	path, err := l.file(key)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular cache object")
	}
	return os.Remove(path)
}

func (l *Local) HealthCheck(_ context.Context) (time.Duration, error) {
	start := time.Now()
	f, err := os.CreateTemp(l.root, ".probe-*.part")
	if err != nil {
		return time.Since(start), err
	}
	err = errors.Join(f.Close(), os.Remove(f.Name()))
	return time.Since(start), err
}

type CacheEntry struct {
	ObjectMeta
	LastUsed time.Time `json:"last_used_at"`
}

func (l *Local) Entries() ([]CacheEntry, int64, error) {
	entries := []CacheEntry{}
	var total int64
	err := filepath.WalkDir(l.root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || strings.HasSuffix(entry.Name(), ".part") {
			return nil
		}
		rel, err := filepath.Rel(l.root, path)
		if err != nil {
			return err
		}
		entries = append(entries, CacheEntry{ObjectMeta: ObjectMeta{Key: filepath.ToSlash(rel), SizeBytes: info.Size()}, LastUsed: accessTime(info)})
		total += info.Size()
		return nil
	})
	slices.SortFunc(entries, func(left, right CacheEntry) int {
		if order := left.LastUsed.Compare(right.LastUsed); order != 0 {
			return order
		}
		return strings.Compare(left.Key, right.Key)
	})
	return entries, total, err
}

// Purge evicts the oldest recoverable objects. Media have stable public URLs.
func (l *Local) Purge(ctx context.Context, limit int64, force bool, pinned func(string) bool) (int, error) {
	entries, total, err := l.Entries()
	if err != nil || (!force && total <= limit) {
		return 0, err
	}
	target := limit / 5 * 4
	var removed int
	var failures error
	for _, entry := range entries {
		if (!force && total <= target) || ctx.Err() != nil {
			break
		}
		if strings.HasPrefix(entry.Key, "media/") || (pinned != nil && pinned(entry.Key)) {
			continue
		}
		if err := l.DeleteObject(ctx, entry.Key); err != nil {
			failures = errors.Join(failures, err)
		} else {
			total -= entry.SizeBytes
			removed++
		}
	}
	return removed, errors.Join(failures, ctx.Err())
}
