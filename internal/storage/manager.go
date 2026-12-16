package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"shiphub/internal/config"
)

type Manager struct {
	dataDir            string
	ResolveCredentials CredentialResolver
	ResolveCDNKey      CDNKeyResolver
	mu                 sync.Mutex
	entries            map[driverKey]StorageProvider
}

func (m *Manager) Invalidate(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.entries {
		if k.name == name {
			delete(m.entries, k)
		}
	}
}

type driverKey struct {
	name string
	cfg  config.Provider
}

func NewManager(dataDir string) (*Manager, error) {
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	return &Manager{dataDir: root, entries: make(map[driverKey]StorageProvider)}, nil
}

func (m *Manager) Prepare(cfg *config.Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := make(map[driverKey]StorageProvider)
	for name, settings := range cfg.StorageProviders {
		if !settings.Enabled {
			continue
		}
		key := driverKey{name, settings}
		provider, err := m.provider(key)
		if err != nil {
			return err
		}
		next[key] = provider
	}
	m.entries = next
	return nil
}

func (m *Manager) Get(cfg *config.Config, name string) (StorageProvider, error) {
	settings, ok := cfg.StorageProviders[name]
	if !ok || !settings.Enabled {
		return nil, fmt.Errorf("storage provider %q is disabled or missing", name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := driverKey{name, settings}
	p, err := m.provider(key)
	if err == nil {
		m.entries[key] = p
	}
	return p, err
}

func (m *Manager) provider(key driverKey) (StorageProvider, error) {
	if provider := m.entries[key]; provider != nil {
		return provider, nil
	}
	if key.cfg.Type == "aliyun-oss" {
		return newAliOSS(key.name, key.cfg, m.ResolveCredentials, m.ResolveCDNKey)
	}
	if key.cfg.Type != "local" {
		return newS3(key.name, key.cfg, m.ResolveCredentials, m.ResolveCDNKey)
	}
	root := filepath.Join(m.dataDir, "cache")
	if key.cfg.Bucket != "" {
		root = key.cfg.Bucket
		if !filepath.IsAbs(root) {
			root = filepath.Join(m.dataDir, root)
		}
	}
	rel, err := filepath.Rel(m.dataDir, root)
	first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	if err != nil || rel == "." || !filepath.IsLocal(rel) || strings.EqualFold(first, "backups") {
		return nil, fmt.Errorf("storage_providers.local.bucket must be a directory under SHIPHUB_DATA_DIR")
	}
	root = filepath.Join(m.dataDir, rel)
	for candidate := root; candidate != m.dataDir; candidate = filepath.Dir(candidate) {
		if info, err := os.Lstat(candidate); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("storage_providers.local.bucket cannot contain symlinks")
		}
	}
	return NewLocal(root)
}

func (m *Manager) Local(cfg *config.Config) (*Local, error) {
	provider, err := m.Get(cfg, "local")
	if err != nil {
		return nil, err
	}
	return provider.(*Local), nil
}
