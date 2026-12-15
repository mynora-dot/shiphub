package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"os"
	"time"

	"shiphub/internal/config"
)

type ObjectMeta struct {
	Key         string `json:"object_key"`
	SizeBytes   int64  `json:"size_bytes"`
	ContentType string `json:"content_type,omitempty"`
	ETag        string `json:"etag,omitempty"`
}

type StorageProvider interface {
	Name() string
	Type() string
	IsRemote() bool
	PutObject(ctx context.Context, key string, body io.Reader, size int64, contentType string) error
	StatObject(ctx context.Context, key string) (*ObjectMeta, error)
	PresignGetURL(ctx context.Context, key, filename string, ttl time.Duration) (string, error)
	DeleteObject(ctx context.Context, key string) error
	HealthCheck(ctx context.Context) (time.Duration, error)
}

func Disposition(filename string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": filename})
}

func Fingerprint(provider config.Provider) string {
	provider.Domain, provider.SignTTL, provider.SecretRef = "", "", ""
	provider.CDNAuthMode, provider.CDNAuthParam = "", ""
	provider.Enabled = false
	body, _ := json.Marshal(provider)
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}

type CredentialResolver func(name string) (id, secret, session string, ok bool, err error)

type CDNKeyResolver func(name string) (key string, ok bool, err error)

func cdnAuthKeyFor(name string, cfg config.Provider, resolve CDNKeyResolver) (string, error) {
	if cfg.CDNAuthMode == "" || cfg.CDNAuthMode == "none" {
		return "", nil
	}
	if resolve != nil {
		key, ok, err := resolve(name)
		if err != nil {
			return "", fmt.Errorf("storage_providers.%s: %w", name, err)
		}
		if ok && key != "" {
			return key, nil
		}
	}
	if cfg.SecretRef != "" {
		if key := os.Getenv(cfg.SecretRef + "_CDN_AUTH_KEY"); key != "" {
			return key, nil
		}
	}
	return "", fmt.Errorf("storage_providers.%s: CDN auth key missing (configure in Admin UI or set %s_CDN_AUTH_KEY in .env)", name, cfg.SecretRef)
}

func credentialsFor(name string, cfg config.Provider, resolve CredentialResolver) (id, secret, session string, err error) {
	if resolve != nil {
		id, secret, session, ok, rerr := resolve(name)
		if rerr != nil {
			return "", "", "", fmt.Errorf("storage_providers.%s: %w", name, rerr)
		}
		if ok && id != "" && secret != "" {
			return id, secret, session, nil
		}
	}
	if cfg.SecretRef != "" {
		id = os.Getenv(cfg.SecretRef + "_ACCESS_KEY_ID")
		secret = os.Getenv(cfg.SecretRef + "_ACCESS_KEY_SECRET")
		session = os.Getenv(cfg.SecretRef + "_SESSION_TOKEN")
		if id != "" && secret != "" {
			return id, secret, session, nil
		}
	}
	return "", "", "", fmt.Errorf("storage_providers.%s: credentials missing (configure in Admin UI or set %s_ACCESS_KEY_ID/SECRET in .env)", name, cfg.SecretRef)
}
