export type Platform = 'android' | 'ios' | 'macos' | 'windows' | 'linux';
export type StoreScope = 'app_exclusive' | 'shared';
export type StoreCategory = 'theme' | 'font' | 'plugin' | 'rule';
export type StorageType = 'local' | 'aliyun-oss' | 'cloudflare-r2' | 'tencent-cos' | 's3';
export type CDNAuthMode = '' | 'none' | 'aliyun-type-a' | 'tencent-type-a';
export type Channel = 'stable' | 'beta';
export const PLATFORMS: Platform[] = ['android', 'ios', 'macos', 'windows', 'linux'];

export interface ApiEnvelope<T> {
  code: number;
  message: string;
  data: T;
  request_id?: string;
}

export interface AdminProfile {
  authenticated: true;
  username: string;
  totp_enabled: boolean;
  auth_mode: 'password' | 'admin_key';
}

export type LoginCredentials = { username: string; password: string } | { admin_key: string };

export type LoginResult =
  | (AdminProfile & { requires_2fa: false })
  | { authenticated: false; requires_2fa: true; challenge_token: string };

export interface TOTPSetup {
  secret: string;
  otpauth_uri: string;
  qr_png_base64: string;
}

export interface StoragePolicy {
  auto_oss_threshold_mb: number;
  default_large_storage: string;
  docs_storage?: string;
  local_cache_max_mb: number;
  download_rate_limit_per_min?: number;
  download_burst_per_hour?: number;
  max_sign_ttl_seconds?: number;
}

export interface StorageProviderConfig {
  type: StorageType;
  endpoint?: string;
  region?: string;
  bucket?: string;
  prefix?: string;
  domain?: string;
  cdn_auth_mode?: CDNAuthMode;
  cdn_auth_param?: string;
  secret_ref?: string;
  sign_ttl?: string;
  enabled: boolean;
}

export interface StorageProviderItem extends StorageProviderConfig {
  id: string;
  name: string;
  key_id_hint?: string;
  cdn_key_hint?: string;
  access_key_id?: string;
  access_key_secret?: string;
  session_token?: string;
  cdn_auth_key?: string;
  latency_ms?: number;
  probe_error?: string;
}

export interface LocalCacheFile {
  key: string;
  app_id: string;
  size_mb: number;
  last_access: string;
  kind: 'release' | 'cold' | 'icon';
  protected?: boolean;
}

export interface ReleaseAssetItem {
  id: number;
  file_name: string;
  platform: string;
  arch: string;
  size_bytes: number;
  size_label: string;
  storage_provider: string;
  sync_status: string;
  sha256: string;
  download_url?: string;
  sync_error?: string;
  file_format?: string;
}

export interface ReleaseItem {
  id: number;
  tag_name: string;
  version: string;
  channel: Channel;
  published_at: string;
  force_update: boolean;
  rollout_percent?: number;
  status: 'active' | 'yanked' | 'draft';
  changelog?: string;
  assets: ReleaseAssetItem[];
}

export interface AppModules {
  updates: boolean;
  store: boolean;
  docs: boolean;
  remote_config: boolean;
  crash_report: boolean;
}

export interface UpdaterAdapters {
  tauri: boolean;
  electron: boolean;
  sparkle: boolean;
}

export type MinimumVersions = Partial<Record<Platform, string>>;

export interface GitHubTokenItem {
  id: string;
  name: string;
  owner_hint: string;
  token_hint: string;
  used_by_apps: string[];
  created_at: string;
  updated_at: string;
}

export interface GitHubTokenInput {
  id: string;
  name: string;
  owner_hint: string;
  token: string;
}

export interface GitHubTokenListData {
  items: GitHubTokenItem[];
  env_fallback_set: boolean;
}

export interface GitHubTokenTestResult {
  ok: boolean;
  latency_ms: number;
  target?: string;
  error?: string;
  error_code?: string;
}

export interface AppConfiguration {
  id: string;
  name: string;
  description?: string;
  icon: string;
  icon_url?: string;
  enabled: boolean;
  repo: string;
  branch?: string;
  private: boolean;
  github_token_id?: string;
  platforms: Platform[];
  channels?: Channel[];
  keep_latest_only?: boolean;
  assets_repo: string;
  assets_branch?: string;
  storage: string;
  auto_oss_threshold_mb?: number;
  modules?: AppModules;
  doc_paths: string[];
  updater_adapters: UpdaterAdapters;
  asset_match_rules?: { regex: string; platform: string; arch: string }[];
  min_supported_version: MinimumVersions;
  beta_mode?: 'public' | 'whitelist';
}

export interface AppItem extends AppConfiguration {
  color: string;
  latest_version: string;
  latest_beta: string;
  force_update: boolean;
  last_release_sync_at?: string | null;
  last_assets_sync_at?: string | null;
  last_docs_sync_at?: string | null;
  releases: ReleaseItem[];
}

export interface StoreManifest {
  schema_version: number;
  id: string;
  app_id: string;
  scope: StoreScope;
  category: StoreCategory;
  name: string;
  version: string;
  author?: string;
  description?: string;
  platforms: Platform[] | null;
  tags: string[] | null;
  compatibility: { min_app_version?: string; max_app_version?: string };
  preview: { icon?: string; icon_url?: string; swatches?: string[]; screenshots?: string[] };
  artifact: { file: string; size_bytes: number; sha256: string; storage?: string };
  payload: Record<string, unknown> | null;
  updated_at?: string;
}

export interface StoreAssetItem {
  id: string;
  app_id: string;
  scope: StoreScope;
  category: StoreCategory;
  name: string;
  version: string;
  author: string;
  description: string;
  platforms: Platform[];
  tags: string[];
  min_app_version: string;
  max_app_version: string | null;
  icon: string;
  icon_size_kb: number;
  swatches: string[];
  storage_provider: string;
  size_label: string;
  download_count: number;
  status: 'active' | 'archived' | 'invalid';
  sha256: string;
  payload: Record<string, unknown>;
  manifest?: StoreManifest;
}

export interface RemoteConfigItem {
  app_id: string;
  version: number;
  etag: string;
  updated_at: string;
  data: Record<string, unknown>;
}

export interface WhitelistEntry {
  id: number;
  app_id: string;
  device_id: string;
  note: string;
  created_at?: string;
}

export interface CrashReportInput {
  app_version: string;
  platform: string;
  os_version?: string;
  error_message: string;
  stack_trace: string;
}

export interface CrashReportItem extends CrashReportInput {
  id: number;
  created_at: string;
  app_id: string;
}

export interface DocFileRef {
  project_id: string;
  path: string;
  title: string;
  storage_provider?: string;
  object_key?: string;
  updated_at?: string;
  snippet?: string;
}

export interface DocFileItem {
  project_id: string;
  path: string;
  title: string;
  commit_sha: string;
  storage_provider?: string;
  object_key?: string;
  oss_url?: string;
  updated_at: string;
  lines: string[];
}

export interface DocProject {
  project_id: string;
  name: string;
  repo: string;
  description: string;
  platforms: Platform[] | null;
  storage?: string;
  doc_count: number;
  last_synced_at?: string | null;
  files?: { path: string; title: string; line_count: number; storage_provider?: string; object_key?: string; updated_at: string }[];
}

export type JobType = 'release' | 'store_assets' | 'docs' | 'full';

export interface SyncJobProgress {
  stage: string;
  current_item?: string;
  done_items?: number;
  total_items?: number;
  bytes_done?: number;
  bytes_total?: number;
  percent: number;
  speed_bps?: number;
  updated_at: string;
}

export interface SyncJobItem {
  id: number;
  time: string;
  target_id: string;
  job_type: JobType;
  trigger_source: 'webhook' | 'cron' | 'manual' | 'config_add';
  summary: string;
  status: 'queued' | 'running' | 'success' | 'failed';
  error_message?: string;
  progress?: SyncJobProgress;
}

export interface WebhookReceipt {
  delivery: string;
  event: string;
  repository: string;
  action: string;
  jobs: number;
  created_at: string;
}

export interface BackupSnapshot {
  file_name: string;
  size_label: string;
  target: string;
  created_at: string;
  status: 'ok' | 'failed' | 'upload_failed';
}

export interface DashboardData {
  app_count: number;
  today_downloads: number;
  today_update_checks: number;
  oss_provider_count: number;
  oss_download_ratio: number;
  doc_count: number;
  cache_bytes: number;
  cache_max_bytes: number;
  recent_jobs: SyncJobItem[];
  config_error: string;
  github_auth_failed: boolean;
  last_backup: BackupSnapshot | null;
}

export interface Page<T> {
  items: T[];
  total: number;
  page: number;
  page_size: number;
}

export interface StoreFilters {
  app_id?: string;
  scope?: StoreScope;
  category?: StoreCategory;
  app_version?: string;
  q?: string;
}

export interface SharedAssetsRepoConfig {
  enabled: boolean;
  repo: string;
  branch?: string;
  private: boolean;
  github_token_id?: string;
}

export interface SharedAssetPublishResult {
  asset: {
    id: string;
    name: string;
    category: StoreCategory;
    version: string;
    scope: 'shared';
    app_id: '*';
    file_name: string;
    size_bytes: number;
    sha256: string;
    target_path: string;
  };
  git: {
    ok: boolean;
    repo: string;
    branch: string;
    commit_sha: string;
    html_url: string;
    paths: string[];
  };
  sync: {
    enqueued: boolean;
    job_ids: number[];
    target: string;
    error?: string;
  };
}

export interface ConfigYAML {
  yaml: string;
  valid: boolean;
  error: string;
}

export interface SystemMonitor {
  version: {
    current: string;
    commit: string;
    build_time: string;
    repo: string;
    go_version: string;
    os: string;
    arch: string;
    started_at: string;
    uptime_seconds: number;
  };
  runtime: {
    goroutines: number;
    mem_alloc_bytes: number;
    mem_sys_bytes: number;
    heap_inuse_bytes: number;
    num_gc: number;
  };
  database: {
    status: 'ok' | 'error';
    latency_ms: number;
    size_bytes: number;
    wal_size_bytes: number;
  };
  cache: {
    bytes: number;
    max_bytes: number;
  };
  sync: {
    queued: number;
    running: number;
    success_24h: number;
    failed_24h: number;
    last_job_at: string;
  };
  traffic: {
    today_bytes: number;
    today_oss_bytes: number;
    today_local_bytes: number;
    period_bytes: number;
    period_oss_bytes: number;
    period_local_bytes: number;
    total_bytes: number;
    total_oss_bytes: number;
    total_local_bytes: number;
  };
  storage_providers: {
    id: string;
    type: StorageType;
    enabled: boolean;
    domain?: string;
    cdn_auth_mode?: CDNAuthMode;
  }[];
  trends: {
    day: string;
    downloads: number;
    oss_downloads: number;
    updates: number;
    download_bytes: number;
    oss_download_bytes: number;
    local_download_bytes: number;
  }[];
  top_assets: {
    app_id: string;
    file_name: string;
    platform: string;
    arch: string;
    storage_provider: string;
    size_bytes: number;
    download_count: number;
    traffic_bytes: number;
  }[];
  top_ips: IPTrafficStat[];
  ssl: SSLStatus[];
  probes: ProbeRecord[];
  probe_summary: ProbeSummary[];
  security: {
    rate_limited_24h: number;
    rate_limited_ips: {
      ip: string;
      count: number;
      last_at: string;
      blocked: boolean;
    }[];
    blacklist_count: number;
  };
  checked_at: string;
}

export interface SSLStatus {
  host: string;
  source: string;
  status: 'ok' | 'warning' | 'critical' | 'expired' | 'error';
  issuer?: string;
  not_after?: string;
  days_left: number;
  error?: string;
  checked_at: string;
}

export interface ProbeRecord {
  id: number;
  provider_id: string;
  ok: boolean;
  latency_ms: number;
  error_message?: string;
  checked_at: string;
}

export interface ProbeSummary {
  provider_id: string;
  last_ok: boolean;
  last_latency_ms: number;
  last_error?: string;
  last_checked_at: string;
  ok_24h: number;
  total_24h: number;
  availability_pct: number;
}

export interface IPTrafficStat {
  ip: string;
  downloads: number;
  total_bytes: number;
  oss_bytes: number;
  local_bytes: number;
  last_app_id?: string;
  last_file?: string;
  last_at: string;
  blocked: boolean;
}

export type AlertKind = 'feishu' | 'dingtalk' | 'wecom' | 'bark' | 'webhook';
export type AlertEvent = 'sync_failed' | 'ssl_expiring' | 'cdn_probe_failed' | 'rate_limit';

export interface AlertChannel {
  id: number;
  name: string;
  kind: AlertKind;
  webhook_url: string;
  events: AlertEvent[];
  enabled: boolean;
  last_sent_at?: string;
  last_error?: string;
  created_at: string;
}

export interface BlacklistEntry {
  ip: string;
  reason: string;
  expires_at?: string;
  created_at: string;
}

export interface CrashGroupItem {
  fingerprint: string;
  app_id: string;
  app_version: string;
  platform: string;
  error_message: string;
  sample_stack: string;
  count: number;
  first_seen: string;
  last_seen: string;
  status: 'open' | 'resolved' | 'ignored';
}

export interface VersionCheckResult {
  current_version: string;
  latest_version: string;
  has_update: boolean;
  release_url?: string;
  published_at?: string;
  notes?: string;
  checked_at: string;
  error?: string;
}

export interface ProtocolResponse {
  status: number;
  statusText: string;
  headers: Headers;
  body: string;
}

export type NavView =
  | 'dashboard'
  | 'apps'
  | 'store'
  | 'storage'
  | 'tokens'
  | 'remoteconfig'
  | 'beta'
  | 'docs'
  | 'monitor'
  | 'system';
