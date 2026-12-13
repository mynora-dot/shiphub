package config

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"gopkg.in/yaml.v3"
)

var ErrFileChanged = errors.New("apps.yaml changed on disk; wait for reload and retry")

type snapshot struct {
	cfg *Config
	raw string
	sum [32]byte
}

type Manager struct {
	path     string
	cacheMax int64
	apply    func(*Config) error
	changed  func(previous, current *Config)
	writeMu  sync.Mutex
	current  atomic.Pointer[snapshot]
	lastErr  atomic.Pointer[string]
}

func Open(path string, cacheMax int64, apply func(*Config) error, changed func(previous, current *Config)) (*Manager, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	m := &Manager{path: absolute, cacheMax: cacheMax, apply: apply, changed: changed}
	if err := m.Reload(); err != nil {
		return nil, err
	}
	return m, nil
}

// Get returns the current immutable configuration. Callers must not modify it.
func (m *Manager) Get() *Config { return m.current.Load().cfg }

func (m *Manager) YAML() (raw, validationError string) {
	raw = m.current.Load().raw
	if err := m.lastErr.Load(); err != nil {
		validationError = *err
	}
	return raw, validationError
}

func (m *Manager) fail(err error) error {
	text := err.Error()
	m.lastErr.Store(&text)
	return err
}

func (m *Manager) publish(previous *snapshot, cfg *Config, raw []byte) {
	m.current.Store(&snapshot{cfg: cfg, raw: string(raw), sum: sha256.Sum256(raw)})
	m.lastErr.Store(nil)
	if m.changed != nil && previous != nil {
		m.changed(previous.cfg, cfg)
	}
}

func (m *Manager) Reload() error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	raw, err := readYAML(m.path)
	if err != nil {
		return m.fail(err)
	}
	previous := m.current.Load()
	if previous != nil && previous.sum == sha256.Sum256(raw) {
		m.lastErr.Store(nil)
		return nil
	}
	cfg, err := Parse(raw, m.cacheMax)
	if err != nil {
		return m.fail(err)
	}
	if m.apply != nil {
		if err := m.apply(cfg); err != nil {
			return m.fail(err)
		}
	}
	m.publish(previous, cfg, raw)
	return nil
}

func (m *Manager) Edit(edit func(*Config) error) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	previous := m.current.Load()
	onDisk, err := readYAML(m.path)
	if err != nil {
		return err
	}
	if sha256.Sum256(onDisk) != previous.sum {
		return ErrFileChanged
	}
	cfg, err := Parse(onDisk, m.cacheMax)
	if err != nil {
		return err
	}
	if err := edit(cfg); err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	var buffer yamlBuffer
	enc := yaml.NewEncoder(&buffer)
	enc.SetIndent(2)
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if _, err := Parse(buffer.bytes, m.cacheMax); err != nil {
		return err
	}
	if err := atomicWrite(m.path, buffer.bytes, &previous.sum); err != nil {
		return err
	}
	if m.apply != nil {
		if err := m.apply(cfg); err != nil {
			written := sha256.Sum256(buffer.bytes)
			if restore := atomicWrite(m.path, onDisk, &written); restore != nil {
				return m.fail(errors.Join(err, fmt.Errorf("restore apps.yaml: %w", restore)))
			}
			return err
		}
	}
	m.publish(previous, cfg, buffer.bytes)
	return nil
}

type yamlBuffer struct{ bytes []byte }

func (b *yamlBuffer) Write(p []byte) (int, error) {
	b.bytes = append(b.bytes, p...)
	return len(p), nil
}

func (m *Manager) Watch(ctx context.Context, report func(error)) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	if err := w.Add(filepath.Dir(m.path)); err != nil {
		w.Close()
		return err
	}
	// Reconcile any write between startup and the directory watch becoming active.
	if err := m.Reload(); err != nil {
		report(err)
	}
	go func() {
		defer w.Close()
		var timer *time.Timer
		var tick <-chan time.Time
		defer func() {
			if timer != nil {
				timer.Stop()
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case event, ok := <-w.Events:
				if !ok {
					return
				}
				if event.Name != m.path || !event.Has(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) {
					continue
				}
				if timer == nil {
					timer = time.NewTimer(300 * time.Millisecond)
				} else {
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(300 * time.Millisecond)
				}
				tick = timer.C
			case <-tick:
				tick = nil
				if err := m.Reload(); err != nil {
					report(err)
				}
			case err, ok := <-w.Errors:
				if !ok {
					return
				}
				report(err)
				if err := m.Reload(); err != nil {
					report(err)
				}
			}
		}
	}()
	return nil
}

func readYAML(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, MaxYAML+1))
}

func InitFile(path string, cacheMax int64) error {
	info, err := os.Stat(path)
	if err == nil && !info.IsDir() {
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("config path is not a file: %s", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := yaml.Marshal(Default(cacheMax))
	if err != nil {
		return err
	}
	return atomicWrite(path, raw, nil)
}

func atomicWrite(path string, raw []byte, expected *[32]byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".apps-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(raw); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if expected != nil {
		current, err := readYAML(path)
		if err != nil {
			return err
		}
		if sha256.Sum256(current) != *expected {
			return ErrFileChanged
		}
	}
	return os.Rename(file.Name(), path)
}
