package config

import (
	"bufio"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

type Env struct {
	Addr, PublicURL, DataDir, ConfigPath           string
	AdminKey, MCPToken, WebhookSecret, GitHubToken string
	AdminUser, AdminPassword                       string
	BackupPassphrase, BackupProvider               string
	HMACSecret                                     []byte
	EphemeralHMAC                                  bool
	SyncInterval                                   time.Duration
	SyncTimeout                                    time.Duration
	LocalCacheMaxMB                                int64
	Dev                                            bool
	TrustedProxies                                 []string
}

func LoadEnv() (Env, error) {
	path := os.Getenv("SHIPHUB_ENV_FILE")
	if path == "" {
		path = "configs/.env"
	}
	if err := loadDotEnv(path); err != nil && (!errors.Is(err, fs.ErrNotExist) || os.Getenv("SHIPHUB_ENV_FILE") != "") {
		return Env{}, err
	}
	get := func(key, fallback string) string {
		if val := os.Getenv(key); val != "" {
			return val
		}
		return fallback
	}
	dev, err := strconv.ParseBool(get("SHIPHUB_DEV", "false"))
	if err != nil {
		return Env{}, errors.New("SHIPHUB_DEV must be a boolean")
	}
	interval, err := time.ParseDuration(get("SHIPHUB_SYNC_INTERVAL", "30m"))
	if err != nil || interval <= 0 {
		return Env{}, errors.New("SHIPHUB_SYNC_INTERVAL must be a positive duration")
	}
	syncTimeout, err := time.ParseDuration(get("SHIPHUB_SYNC_TIMEOUT", "2h"))
	if err != nil || syncTimeout <= 0 {
		return Env{}, errors.New("SHIPHUB_SYNC_TIMEOUT must be a positive duration")
	}
	cacheMax, err := strconv.ParseInt(get("SHIPHUB_LOCAL_CACHE_MAX_MB", "5120"), 10, 64)
	if err != nil || !validMB(cacheMax) || cacheMax == 0 {
		return Env{}, errors.New("SHIPHUB_LOCAL_CACHE_MAX_MB must be positive")
	}
	e := Env{
		Addr: get("SHIPHUB_ADDR", "127.0.0.1:8080"), PublicURL: strings.TrimRight(os.Getenv("SHIPHUB_PUBLIC_URL"), "/"),
		DataDir: get("SHIPHUB_DATA_DIR", "data"), ConfigPath: get("SHIPHUB_CONFIG_PATH", "configs/apps.yaml"),
		AdminKey: os.Getenv("SHIPHUB_ADMIN_KEY"), MCPToken: os.Getenv("SHIPHUB_MCP_TOKEN"),
		AdminUser: get("SHIPHUB_ADMIN_USER", "admin"), AdminPassword: os.Getenv("SHIPHUB_ADMIN_PASSWORD"),
		WebhookSecret: os.Getenv("SHIPHUB_WEBHOOK_SECRET"), HMACSecret: []byte(os.Getenv("SHIPHUB_HMAC_SECRET")),
		GitHubToken: os.Getenv("GITHUB_TOKEN"), SyncInterval: interval, SyncTimeout: syncTimeout, LocalCacheMaxMB: cacheMax, Dev: dev,
		BackupPassphrase: os.Getenv("BACKUP_PASSPHRASE"), BackupProvider: os.Getenv("SHIPHUB_BACKUP_PROVIDER"),
	}
	if e.PublicURL != "" && !validURL(e.PublicURL) {
		return Env{}, errors.New("SHIPHUB_PUBLIC_URL must be an absolute HTTP(S) URL")
	}
	if len(e.HMACSecret) == 0 && e.Dev {
		e.EphemeralHMAC = true
		e.HMACSecret = make([]byte, 32)
		if _, err := rand.Read(e.HMACSecret); err != nil {
			return Env{}, err
		}
	}
	if len(e.HMACSecret) < 32 {
		return Env{}, errors.New("SHIPHUB_HMAC_SECRET must contain at least 32 bytes")
	}
	if !e.Dev && (e.PublicURL == "" || e.AdminKey != "" && len(e.AdminKey) < 32) {
		return Env{}, errors.New("production requires SHIPHUB_PUBLIC_URL and at least 32 bytes for SHIPHUB_ADMIN_KEY when set")
	}
	for _, entry := range strings.Split(os.Getenv("SHIPHUB_TRUSTED_PROXIES"), ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			e.TrustedProxies = append(e.TrustedProxies, entry)
		}
	}
	return e, nil
}

func loadDotEnv(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\ufeff"))
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(text, "export "), "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || !envKey.MatchString(key) {
			return fmt.Errorf("invalid .env variable at line %d", line)
		}
		switch {
		case strings.HasPrefix(value, `"`):
			value, err = strconv.Unquote(value)
			if err != nil {
				return fmt.Errorf("invalid quoted .env value at line %d", line)
			}
		case strings.HasPrefix(value, "'"):
			if len(value) < 2 || !strings.HasSuffix(value, "'") {
				return fmt.Errorf("invalid quoted .env value at line %d", line)
			}
			value = value[1 : len(value)-1]
		default:
			if i := strings.Index(value, " #"); i >= 0 {
				value = strings.TrimSpace(value[:i])
			}
		}
		if _, exists := os.LookupEnv(key); !exists {
			if err := os.Setenv(key, value); err != nil {
				return fmt.Errorf("cannot load .env variable %s", key)
			}
		}
	}
	return scanner.Err()
}
