package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"gopkg.in/yaml.v3"
)

const MaxYAML = 2 << 20
const MiB = 1024 * 1024

var (
	appID    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,31}$`)
	repoName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]{1,100}$`)
	envKey   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*$`)
)

type Config struct {
	SchemaVersion    int                 `yaml:"schema_version" json:"schema_version"`
	StoragePolicy    Policy              `yaml:"storage_policy" json:"storage_policy"`
	StorageProviders map[string]Provider `yaml:"storage_providers" json:"storage_providers"`
	GlobalDocs       Repository          `yaml:"global_docs,omitempty" json:"global_docs"`
	SharedAssetsRepo Repository          `yaml:"shared_assets_repo,omitempty" json:"shared_assets_repo"`
	Apps             []App               `yaml:"apps" json:"apps"`
}

type Policy struct {
	AutoOSSThresholdMB      int64  `yaml:"auto_oss_threshold_mb" json:"auto_oss_threshold_mb"`
	DefaultLargeStorage     string `yaml:"default_large_storage" json:"default_large_storage"`
	DocsStorage             string `yaml:"docs_storage,omitempty" json:"docs_storage,omitempty"`
	LocalCacheMaxMB         int64  `yaml:"local_cache_max_mb" json:"local_cache_max_mb"`
	DownloadRateLimitPerMin int    `yaml:"download_rate_limit_per_min,omitempty" json:"download_rate_limit_per_min,omitempty"`
	DownloadBurstPerHour    int    `yaml:"download_burst_per_hour,omitempty" json:"download_burst_per_hour,omitempty"`
	MaxSignTTLSeconds       int    `yaml:"max_sign_ttl_seconds,omitempty" json:"max_sign_ttl_seconds,omitempty"`
}

type Provider struct {
	Type         string `yaml:"type" json:"type"`
	Enabled      bool   `yaml:"enabled" json:"enabled"`
	Endpoint     string `yaml:"endpoint,omitempty" json:"endpoint,omitempty"`
	Region       string `yaml:"region,omitempty" json:"region,omitempty"`
	Bucket       string `yaml:"bucket,omitempty" json:"bucket,omitempty"`
	Prefix       string `yaml:"prefix,omitempty" json:"prefix,omitempty"`
	Domain       string `yaml:"domain,omitempty" json:"domain,omitempty"`
	CDNAuthMode  string `yaml:"cdn_auth_mode,omitempty" json:"cdn_auth_mode,omitempty"`
	CDNAuthParam string `yaml:"cdn_auth_param,omitempty" json:"cdn_auth_param,omitempty"`
	SecretRef    string `yaml:"secret_ref,omitempty" json:"secret_ref,omitempty"`
	SignTTL      string `yaml:"sign_ttl,omitempty" json:"sign_ttl,omitempty"`
}

func (p Provider) TTL() time.Duration {
	ttl, _ := time.ParseDuration(p.SignTTL)
	return ttl
}

type Repository struct {
	Enabled       bool     `yaml:"enabled" json:"enabled"`
	Repo          string   `yaml:"repo" json:"repo"`
	Branch        string   `yaml:"branch,omitempty" json:"branch,omitempty"`
	Private       bool     `yaml:"private" json:"private"`
	GitHubTokenID string   `yaml:"github_token_id,omitempty" json:"github_token_id,omitempty"`
	Storage       string   `yaml:"storage,omitempty" json:"storage,omitempty"`
	DocPaths      []string `yaml:"doc_paths,omitempty" json:"doc_paths,omitempty"`
}

type App struct {
	ID                 string            `yaml:"id" json:"id"`
	Name               string            `yaml:"name" json:"name"`
	Description        string            `yaml:"description,omitempty" json:"description"`
	Enabled            *bool             `yaml:"enabled" json:"enabled"`
	Icon               string            `yaml:"icon,omitempty" json:"icon"`
	IconURL            string            `yaml:"icon_url,omitempty" json:"icon_url"`
	Repo               string            `yaml:"repo" json:"repo"`
	Branch             string            `yaml:"branch,omitempty" json:"branch"`
	Private            bool              `yaml:"private" json:"private"`
	GitHubTokenID      string            `yaml:"github_token_id,omitempty" json:"github_token_id,omitempty"`
	Platforms          []string          `yaml:"platforms" json:"platforms"`
	Channels           []string          `yaml:"channels" json:"channels"`
	KeepLatestOnly     bool              `yaml:"keep_latest_only,omitempty" json:"keep_latest_only"`
	AssetsRepo         string            `yaml:"assets_repo,omitempty" json:"assets_repo"`
	AssetsBranch       string            `yaml:"assets_branch,omitempty" json:"assets_branch"`
	Storage            string            `yaml:"storage" json:"storage"`
	AutoOSSThresholdMB *int64            `yaml:"auto_oss_threshold_mb,omitempty" json:"auto_oss_threshold_mb,omitempty"`
	Modules            *Modules          `yaml:"modules" json:"modules"`
	DocPaths           []string          `yaml:"doc_paths" json:"doc_paths"`
	UpdaterAdapters    Adapters          `yaml:"updater_adapters" json:"updater_adapters"`
	AssetMatchRules    []MatchRule       `yaml:"asset_match_rules,omitempty" json:"asset_match_rules"`
	MinSupported       map[string]string `yaml:"min_supported_version,omitempty" json:"min_supported_version"`
	BetaMode           string            `yaml:"beta_mode,omitempty" json:"beta_mode"`
}

type Modules struct {
	Updates      bool `yaml:"updates" json:"updates"`
	Store        bool `yaml:"store" json:"store"`
	Docs         bool `yaml:"docs" json:"docs"`
	RemoteConfig bool `yaml:"remote_config" json:"remote_config"`
	CrashReport  bool `yaml:"crash_report" json:"crash_report"`
}

type Adapters struct {
	Tauri    bool `yaml:"tauri" json:"tauri"`
	Electron bool `yaml:"electron" json:"electron"`
	Sparkle  bool `yaml:"sparkle" json:"sparkle"`
}

type MatchRule struct {
	Regex    string `yaml:"regex" json:"regex"`
	Platform string `yaml:"platform" json:"platform"`
	Arch     string `yaml:"arch" json:"arch"`
}

func (a App) Active() bool { return a.Enabled == nil || *a.Enabled }

func (a App) MainRepo() Repository {
	return Repository{Enabled: a.Active(), Repo: a.Repo, Branch: a.Branch, Private: a.Private, GitHubTokenID: a.GitHubTokenID, Storage: a.Storage, DocPaths: a.DocPaths}
}

func (c *Config) App(id string) (App, bool) {
	for _, a := range c.Apps {
		if a.ID == id {
			return a, true
		}
	}
	return App{}, false
}

func Default(cacheMax int64) Config {
	return Config{
		SchemaVersion: 1, StoragePolicy: Policy{AutoOSSThresholdMB: 20, LocalCacheMaxMB: cacheMax},
		StorageProviders: map[string]Provider{"local": {Type: "local", Enabled: true, SignTTL: "30m"}},
		Apps:             []App{},
	}
}

func Parse(raw []byte, cacheMax int64) (*Config, error) {
	if len(raw) > MaxYAML {
		return nil, errors.New("apps.yaml exceeds its size limit")
	}
	cfg := Default(cacheMax)
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		// yaml errors may include values that were accidentally pasted into the file.
		if types, ok := err.(*yaml.TypeError); ok {
			for i, detail := range types.Errors {
				if pos := strings.Index(detail, ": cannot unmarshal"); pos >= 0 {
					types.Errors[i] = detail[:pos] + ": invalid field type"
				} else if strings.Contains(detail, "already defined") {
					types.Errors[i] = "duplicate YAML key"
				}
			}
			return nil, types
		}
		return nil, errors.New("apps.yaml contains invalid YAML")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, errors.New("apps.yaml must contain one YAML document")
	}
	return &cfg, cfg.Validate()
}

func Platform(s string) bool {
	return slices.Contains([]string{"android", "ios", "macos", "windows", "linux"}, s)
}

func Arch(s string) bool {
	return slices.Contains([]string{"arm64", "armv7", "x64", "x86", "universal"}, s)
}

func ID(s string) bool { return appID.MatchString(s) }
func Path(s string) bool {
	if s == "" || s == "." || strings.ContainsAny(s, "\\\x00:?#") || strings.HasPrefix(s, "/") || path.Clean(s) != s {
		return false
	}
	return s != ".." && !strings.HasPrefix(s, "../")
}

func validMB(v int64) bool { return v >= 0 && v <= (1<<43)-1 }

func validURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") &&
		u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func Version(s string) (*semver.Version, error) {
	return semver.StrictNewVersion(strings.TrimPrefix(s, "v"))
}

func defaultDocs() []string {
	return []string{"docs/", "README.md", "AGENTS.md", "DEV_PLAN.md", "CHANGELOG.md"}
}

func validatePaths(paths []string) error {
	for i, p := range paths {
		if !Path(strings.TrimSuffix(strings.TrimSuffix(p, "**"), "/")) {
			return fmt.Errorf("doc_paths[%d]: must be a repository-relative path", i)
		}
	}
	return nil
}

func validateRepo(r *Repository, field string) error {
	if !repoName.MatchString(r.Repo) || strings.HasSuffix(r.Repo, "/.") || strings.HasSuffix(r.Repo, "/..") {
		return fmt.Errorf("%s.repo: expected owner/repo", field)
	}
	if r.Branch != "" && (!Path(r.Branch) || strings.ContainsAny(r.Branch, " \t~^*[")) {
		return fmt.Errorf("%s.branch: invalid branch", field)
	}
	if err := validatePaths(r.DocPaths); err != nil {
		return fmt.Errorf("%s.%w", field, err)
	}
	return nil
}

func (c *Config) Validate() error {
	if c.SchemaVersion != 1 {
		return errors.New("schema_version: must be 1")
	}
	if !validMB(c.StoragePolicy.AutoOSSThresholdMB) || !validMB(c.StoragePolicy.LocalCacheMaxMB) || c.StoragePolicy.LocalCacheMaxMB == 0 {
		return errors.New("storage_policy: invalid size in MB")
	}
	if c.StoragePolicy.DownloadRateLimitPerMin < 0 || c.StoragePolicy.DownloadRateLimitPerMin > 10000 {
		return errors.New("storage_policy.download_rate_limit_per_min: must be between 0 and 10000")
	}
	if c.StoragePolicy.DownloadBurstPerHour < 0 || c.StoragePolicy.DownloadBurstPerHour > 100000 {
		return errors.New("storage_policy.download_burst_per_hour: must be between 0 and 100000")
	}
	if c.StoragePolicy.MaxSignTTLSeconds < 0 || c.StoragePolicy.MaxSignTTLSeconds > 1800 {
		return errors.New("storage_policy.max_sign_ttl_seconds: must be between 0 and 1800")
	}
	local := c.StorageProviders["local"]
	if !local.Enabled || local.Type != "local" {
		return errors.New("storage_providers.local: an enabled local provider is required")
	}
	for name, p := range c.StorageProviders {
		if !ID(name) {
			return errors.New("storage_providers: invalid provider name")
		}
		if p.SignTTL == "" {
			p.SignTTL = "30m"
		}
		if p.TTL() < time.Second || p.TTL() > 30*time.Minute {
			return fmt.Errorf("storage_providers.%s.sign_ttl: must be between 1s and 30m", name)
		}
		if p.Domain != "" && !validURL(p.Domain) {
			return fmt.Errorf("storage_providers.%s.domain: invalid URL", name)
		}
		switch p.CDNAuthMode {
		case "", "none", "aliyun-type-a", "tencent-type-a":
		default:
			return fmt.Errorf("storage_providers.%s.cdn_auth_mode: unsupported mode", name)
		}
		if p.CDNAuthMode != "" && p.Domain == "" {
			return fmt.Errorf("storage_providers.%s.domain: required when cdn_auth_mode is enabled", name)
		}
		if p.CDNAuthParam != "" && !envKey.MatchString(p.CDNAuthParam) {
			return fmt.Errorf("storage_providers.%s.cdn_auth_param: invalid query parameter name", name)
		}
		if p.Prefix != "" && !Path(strings.TrimSuffix(p.Prefix, "/")) {
			return fmt.Errorf("storage_providers.%s.prefix: invalid object prefix", name)
		}
		switch p.Type {
		case "local":
			if name != "local" || p.Endpoint != "" || p.SecretRef != "" || p.Prefix != "" || p.CDNAuthMode != "" || p.CDNAuthParam != "" {
				return fmt.Errorf("storage_providers.%s: invalid local provider settings", name)
			}
		case "aliyun-oss", "cloudflare-r2", "tencent-cos", "s3":
			if !validURL(p.Endpoint) || p.Region == "" || p.Bucket == "" || strings.ContainsAny(p.Bucket, " /\\:?#") || (p.SecretRef != "" && !envKey.MatchString(p.SecretRef)) {
				return fmt.Errorf("storage_providers.%s: endpoint, region and bucket are required", name)
			}
		default:
			return fmt.Errorf("storage_providers.%s.type: unsupported provider", name)
		}
		c.StorageProviders[name] = p
	}
	if name := c.StoragePolicy.DefaultLargeStorage; name != "" {
		if p := c.StorageProviders[name]; !p.Enabled || p.Type == "local" {
			return errors.New("storage_policy.default_large_storage: must reference an enabled OSS provider")
		}
	}
	if name := c.StoragePolicy.DocsStorage; name != "" && name != "local" {
		if p := c.StorageProviders[name]; !p.Enabled || p.Type == "local" {
			return errors.New("storage_policy.docs_storage: must reference an enabled OSS provider")
		}
	}
	if name := c.GlobalDocs.Storage; name != "" && name != "local" {
		if p := c.StorageProviders[name]; !p.Enabled || p.Type == "local" {
			return errors.New("global_docs.storage: must reference an enabled OSS provider")
		}
	}
	if c.GlobalDocs.Enabled {
		if err := validateRepo(&c.GlobalDocs, "global_docs"); err != nil {
			return err
		}
		if c.GlobalDocs.DocPaths == nil {
			c.GlobalDocs.DocPaths = defaultDocs()
		}
	}
	if c.SharedAssetsRepo.Enabled {
		if err := validateRepo(&c.SharedAssetsRepo, "shared_assets_repo"); err != nil {
			return err
		}
	}
	seen := make(map[string]bool)
	for i := range c.Apps {
		a := &c.Apps[i]
		if !ID(a.ID) || slices.Contains([]string{"global", "all", "shared"}, a.ID) {
			return fmt.Errorf("apps[%d].id: invalid or reserved application ID", i)
		}
		field := fmt.Sprintf("apps[%d]", i)
		if seen[a.ID] {
			return fmt.Errorf("%s.id: duplicate app ID", field)
		}
		seen[a.ID] = true
		if strings.TrimSpace(a.Name) == "" || len(a.Name) > 200 {
			return fmt.Errorf("%s.name: must contain 1–200 bytes", field)
		}
		repo := a.MainRepo()
		if err := validateRepo(&repo, field); err != nil {
			return err
		}
		if a.AssetsRepo != "" {
			source := Repository{Repo: a.AssetsRepo, Branch: a.AssetsBranch}
			if err := validateRepo(&source, field+".assets_repo"); err != nil {
				return err
			}
		}
		if a.GitHubTokenID != "" && !ID(a.GitHubTokenID) {
			return fmt.Errorf("%s.github_token_id: invalid token id", field)
		}
		if a.IconURL != "" && !Path(strings.TrimPrefix(a.IconURL, "/")) && !validURL(a.IconURL) {
			return fmt.Errorf("%s.icon_url: invalid URL or relative path", field)
		}
		if a.Enabled == nil {
			enabled := true
			a.Enabled = &enabled
		}
		if a.Modules == nil {
			a.Modules = &Modules{Updates: true, Store: a.AssetsRepo != "", Docs: true}
		}
		if a.Channels == nil {
			a.Channels = []string{"stable", "beta"}
		}
		if a.DocPaths == nil {
			a.DocPaths = defaultDocs()
		}
		if a.MinSupported == nil {
			a.MinSupported = map[string]string{}
		}
		if a.Storage == "" {
			a.Storage = "local"
		}
		if !c.StorageProviders[a.Storage].Enabled {
			return fmt.Errorf("%s.storage: provider not configured or disabled", field)
		}
		if a.AutoOSSThresholdMB != nil && !validMB(*a.AutoOSSThresholdMB) {
			return fmt.Errorf("%s.auto_oss_threshold_mb: invalid size in MB", field)
		}
		if a.BetaMode == "" {
			a.BetaMode = "public"
		}
		if a.BetaMode != "public" && a.BetaMode != "whitelist" {
			return fmt.Errorf("%s.beta_mode: expected public or whitelist", field)
		}
		for _, platform := range a.Platforms {
			if !Platform(platform) {
				return fmt.Errorf("%s.platforms: invalid platform", field)
			}
		}
		for _, channel := range a.Channels {
			if channel != "stable" && channel != "beta" {
				return fmt.Errorf("%s.channels: expected stable or beta", field)
			}
		}
		for platform, version := range a.MinSupported {
			if _, err := Version(version); !Platform(platform) || err != nil {
				return fmt.Errorf("%s.min_supported_version: invalid platform or SemVer", field)
			}
		}
		for i, r := range a.AssetMatchRules {
			if _, err := regexp.Compile(r.Regex); err != nil || r.Regex == "" || !Platform(r.Platform) || !Arch(r.Arch) {
				return fmt.Errorf("%s.asset_match_rules[%d]: invalid regex, platform or arch", field, i)
			}
		}
	}
	return nil
}
