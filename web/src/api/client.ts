import { formatBytes, formatTime } from '../lib/utils';
import type {
  AdminProfile, AlertChannel, AlertEvent, AlertKind, ApiEnvelope, AppConfiguration, AppItem, BackupSnapshot, BlacklistEntry,
  ConfigYAML, CrashGroupItem, CrashReportInput, CrashReportItem, DashboardData, DocFileItem, DocFileRef, DocProject,
  GitHubTokenInput, GitHubTokenItem, GitHubTokenListData, GitHubTokenTestResult, JobType, LocalCacheFile,
  LoginCredentials, LoginResult, MinimumVersions, Page, ProbeRecord, ProtocolResponse, ReleaseItem, RemoteConfigItem,
  SSLStatus, SharedAssetPublishResult, SharedAssetsRepoConfig, StoragePolicy, StorageProviderConfig, StorageProviderItem,
  StoreAssetItem, StoreFilters, StoreManifest, SyncJobItem, SystemMonitor, TOTPSetup, VersionCheckResult, WebhookReceipt, WhitelistEntry,
} from '../types/shiphub';

const admin = '/admin/api';
const segment = encodeURIComponent;
export const publicApp = (id: string) => `/api/v1/apps/${segment(id)}`;
const app = (id: string) => `/apps/${segment(id)}`;
export const sessionExpiredEvent = 'shiphub:session-expired';
const authWithoutSession = new Set(['/auth/me', '/auth/login', '/auth/2fa/verify', '/auth/logout'].map((path) => admin + path));

export class ApiError extends Error {
  constructor(public status: number, message: string, public requestId?: string) {
    super(message);
    this.name = 'ApiError';
  }
}

export function errorText(error: unknown): string {
  return error instanceof ApiError && error.requestId
    ? `${error.message}（请求 ID ${error.requestId}）`
    : error instanceof Error ? error.message : String(error);
}

function query(path: string, params: Record<string, string | number | undefined>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== '') search.set(key, String(value));
  }
  return search.size ? `${path}?${search}` : path;
}

function json(method: string, data?: unknown): RequestInit {
  return data === undefined ? { method } : {
    method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data),
  };
}

async function envelope<T>(path: string, init: RequestInit = {}): Promise<T> {
  const res = await fetch(path, { credentials: 'same-origin', cache: 'no-store', ...init });
  if (res.status === 401 && !init.signal?.aborted && path.startsWith(`${admin}/`) && !authWithoutSession.has(path)) {
    window.dispatchEvent(new Event(sessionExpiredEvent));
  }
  const result: Partial<ApiEnvelope<T>> | null = await res.json().catch(() => null);
  if (!res.ok || result?.code !== 0 || !('data' in result)) {
    throw new ApiError(res.status, result?.message || `意外的响应（HTTP ${res.status}）`,
      result?.request_id || res.headers.get('X-Request-ID') || undefined);
  }
  return result.data as T;
}

function read<T>(path: string, signal?: AbortSignal): Promise<T> {
  return envelope<T>(admin + path, { signal });
}

function write<T>(path: string, method: string, data?: unknown): Promise<T> {
  return envelope<T>(admin + path, json(method, data));
}

async function protocol(path: string, init: RequestInit = {}): Promise<ProtocolResponse> {
  const res = await fetch(path, { credentials: 'omit', cache: 'no-store', ...init });
  return { status: res.status, statusText: res.statusText, headers: res.headers, body: await res.text() };
}

export function formatResponse(res: ProtocolResponse): string {
  const lines = [`HTTP ${res.status} ${res.statusText}`.trimEnd()];
  for (const name of ['ETag', 'Content-Type', 'Cache-Control', 'X-Request-ID']) {
    const value = res.headers.get(name);
    if (value) lines.push(`${name}: ${value}`);
  }
  if (!res.body) return lines.join('\n');
  let body = res.body;
  if (res.headers.get('Content-Type')?.includes('json')) {
    try { body = JSON.stringify(JSON.parse(body), null, 2); } catch { /* Show the original response. */ }
  }
  return `${lines.join('\n')}\n\n${body}`;
}

type AppDTO = Omit<AppItem, 'color' | 'releases' | 'enabled' | 'platforms' | 'doc_paths' | 'min_supported_version'> & {
  enabled: boolean | null;
  platforms: AppItem['platforms'] | null;
  doc_paths: string[] | null;
  min_supported_version: MinimumVersions | null;
};
type ReleaseDTO = Omit<ReleaseItem, 'assets'> & { assets: Omit<ReleaseItem['assets'][number], 'size_label'>[] };
type BackupDTO = Omit<BackupSnapshot, 'size_label'> & { size_bytes: number };
type JobDTO = Omit<SyncJobItem, 'time'> & { created_at: string };
type StoreDTO = StoreManifest & { size_bytes: number; icon_bytes: number; storage_provider: string; download_count: number; status: StoreAssetItem['status'] };
export interface StorageData {
  policy: StoragePolicy;
  providers: StorageProviderItem[];
  cacheFiles: LocalCacheFile[];
  cacheBytes: number;
}
interface StorageDTO {
  storage_policy: StoragePolicy;
  storage_providers: Record<string, StorageProviderConfig>;
  credential_hints?: Record<string, string>;
  cdn_key_hints?: Record<string, string>;
  cache: {
    size_bytes: number;
    max_bytes: number;
    files: { object_key: string; size_bytes: number; last_used_at: string; protected?: boolean }[];
  };
}

function toApp(dto: AppDTO): AppItem {
  return { ...dto, enabled: dto.enabled ?? true, platforms: dto.platforms ?? [], doc_paths: dto.doc_paths ?? [],
    min_supported_version: dto.min_supported_version ?? {}, color: '#818cf8', releases: [] };
}

export function appConfiguration(item: AppItem): AppConfiguration {
  const {
    id, name, description, icon, icon_url, enabled, repo, branch, private: privateRepo, github_token_id, platforms,
    channels, keep_latest_only, assets_repo, assets_branch, storage, auto_oss_threshold_mb, modules, doc_paths,
    updater_adapters, asset_match_rules, min_supported_version, beta_mode,
  } = item;
  return {
    id, name, description, icon, icon_url, enabled, repo, branch, private: privateRepo, github_token_id: github_token_id || undefined, platforms,
    channels, keep_latest_only, assets_repo, assets_branch, storage, auto_oss_threshold_mb, modules, doc_paths,
    updater_adapters, asset_match_rules, min_supported_version, beta_mode,
  };
}

function toAsset(dto: StoreDTO): StoreAssetItem {
  const { size_bytes, icon_bytes, storage_provider, download_count, status, ...manifest } = dto;
  return {
    id: dto.id, app_id: dto.app_id, scope: dto.scope, category: dto.category, name: dto.name,
    version: dto.version, author: dto.author ?? '', description: dto.description ?? '',
    platforms: dto.platforms ?? [], tags: dto.tags ?? [], min_app_version: dto.compatibility.min_app_version ?? '',
    max_app_version: dto.compatibility.max_app_version ?? null, icon: dto.preview.icon ?? 'package',
    icon_size_kb: Math.round(icon_bytes / 1024 * 10) / 10, swatches: dto.preview.swatches ?? [],
    storage_provider, size_label: formatBytes(size_bytes), download_count, status,
    sha256: dto.artifact.sha256, payload: dto.payload ?? {}, manifest,
  };
}

function toBackup(dto: BackupDTO): BackupSnapshot {
  return { ...dto, size_label: formatBytes(dto.size_bytes), created_at: formatTime(dto.created_at) };
}

const toJob = (dto: JobDTO): SyncJobItem => ({ ...dto, time: formatTime(dto.created_at) });

export const apiClient = {
  async checkBackendHealth(signal?: AbortSignal): Promise<boolean> {
    try {
      const data = await envelope<{ status: string }>('/healthz', { signal });
      return data.status === 'ok';
    } catch { return false; }
  },
  me: (signal?: AbortSignal) => read<AdminProfile>('/auth/me', signal),
  login: (credentials: LoginCredentials) => write<LoginResult>('/auth/login', 'POST', credentials),
  verifyLogin: (challenge_token: string, code: string) =>
    write<AdminProfile>('/auth/2fa/verify', 'POST', { challenge_token, code }),
  logout: () => write<{ authenticated: boolean }>('/auth/logout', 'POST'),
  setupTOTP: () => write<TOTPSetup>('/auth/2fa/setup', 'POST'),
  enableTOTP: (code: string) => write<{ totp_enabled: true; recovery_codes: string[] }>('/auth/2fa/enable', 'POST', { code }),
  disableTOTP: (password: string) => write<AdminProfile>('/auth/2fa/disable', 'POST', { password }),
  changePassword: (current_password: string, new_password: string) =>
    write<AdminProfile>('/auth/password', 'POST', { current_password, new_password }),

  async dashboard(signal?: AbortSignal): Promise<DashboardData> {
    const dto = await read<Omit<DashboardData, 'recent_jobs' | 'last_backup'> & {
      recent_jobs: JobDTO[]; last_backup: BackupDTO | null;
    }>('/dashboard', signal);
    return { ...dto, recent_jobs: dto.recent_jobs.map(toJob), last_backup: dto.last_backup && toBackup(dto.last_backup) };
  },
  async apps(signal?: AbortSignal): Promise<AppItem[]> {
    return (await read<AppDTO[]>('/apps', signal)).map(toApp);
  },
  saveApp: (item: AppItem, edit: boolean) => write<AppDTO>(edit ? app(item.id) : '/apps', edit ? 'PUT' : 'POST', appConfiguration(item)),
  setAppEnabled: (id: string, enabled: boolean) => write<AppDTO>(app(id), 'PUT', { enabled }),
  deleteApp: (id: string) => write<{ app_id: string }>(app(id), 'DELETE'),
  async releases(id: string, signal?: AbortSignal): Promise<ReleaseItem[]> {
    const dto = await read<ReleaseDTO[]>(`${app(id)}/releases`, signal);
    return dto.map((release) => ({ ...release, assets: release.assets.map((asset) => ({ ...asset, size_label: formatBytes(asset.size_bytes) })) }));
  },
  updateRelease: (id: string, releaseId: number, patch: Partial<Pick<ReleaseItem, 'force_update' | 'status' | 'rollout_percent'>>) =>
    write<Pick<ReleaseItem, 'force_update' | 'status' | 'rollout_percent'>>(`${app(id)}/releases/${releaseId}`, 'PUT', patch),
  minVersion: (id: string, versions: MinimumVersions) => write(`${app(id)}/min-version`, 'PUT', { min_supported_version: versions }),
  updateCheck: (path: string) => protocol(path),

  async assets(filters: StoreFilters, page: number, signal?: AbortSignal): Promise<Page<StoreAssetItem>> {
    const dto = await read<Page<StoreDTO>>(query('/store/assets', { ...filters, page, page_size: 20 }), signal);
    return { ...dto, items: dto.items.map(toAsset) };
  },
  sharedRepo: (signal?: AbortSignal) => read<SharedAssetsRepoConfig>('/store/shared-repo', signal),
  saveSharedRepo: (input: SharedAssetsRepoConfig) => write<SharedAssetsRepoConfig>('/store/shared-repo', 'PUT', input),
  publishSharedAsset: (formData: FormData) =>
    envelope<SharedAssetPublishResult>(`${admin}/store/shared-assets`, { method: 'POST', body: formData }),
  async storage(signal?: AbortSignal): Promise<StorageData> {
    const dto = await read<StorageDTO>('/storage', signal);
    return {
      policy: dto.storage_policy, cacheBytes: dto.cache.size_bytes,
      providers: Object.entries(dto.storage_providers).map(([id, p]) => ({
        id, name: id === 'local' ? '本地存储' : id,
        key_id_hint: dto.credential_hints?.[id],
        cdn_key_hint: dto.cdn_key_hints?.[id],
        ...p,
      })),
      cacheFiles: dto.cache.files.map((file) => ({
        key: file.object_key, app_id: file.object_key.split('/')[1] ?? '', size_mb: file.size_bytes / (1024 * 1024),
        last_access: formatTime(file.last_used_at), kind: file.object_key.startsWith('media/') ? 'icon' : 'release',
        protected: file.protected || file.object_key.startsWith('media/'),
      })),
    };
  },
  storagePolicy: (policy: Partial<StoragePolicy>) => write<StoragePolicy>('/storage/policy', 'POST', policy),
  storageProvider: ({
    id, type, endpoint, region, bucket, prefix, domain, cdn_auth_mode, cdn_auth_param,
    secret_ref, sign_ttl, enabled, access_key_id, access_key_secret, session_token, cdn_auth_key,
  }: StorageProviderItem) =>
    write<{ id: string; provider: StorageProviderConfig }>('/storage/providers', 'POST', {
      id, type, endpoint, region, bucket, prefix, domain,
      cdn_auth_mode: cdn_auth_mode || undefined,
      cdn_auth_param: cdn_auth_param || undefined,
      secret_ref, sign_ttl, enabled,
      access_key_id: access_key_id || undefined,
      access_key_secret: access_key_secret || undefined,
      session_token: session_token || undefined,
      cdn_auth_key: cdn_auth_key || undefined,
    }),
  deleteStorageProvider: (id: string) => write<{ deleted: string }>(`/storage/providers/${segment(id)}`, 'DELETE'),
  probe: (id: string) => write<{ ok: boolean; latency_ms: number; error: string }>(`/storage/providers/${segment(id)}/test`, 'POST'),
  purge: (objectKey?: string) => write<{ removed: number }>('/storage/local/purge', 'POST', objectKey ? { object_key: objectKey } : {}),

  githubTokens: (signal?: AbortSignal) => read<GitHubTokenListData>('/github-tokens', signal),
  createGitHubToken: (input: GitHubTokenInput) => write<GitHubTokenItem>('/github-tokens', 'POST', input),
  updateGitHubToken: (id: string, input: Omit<GitHubTokenInput, 'id'>) => write<GitHubTokenItem>(`/github-tokens/${segment(id)}`, 'PUT', input),
  deleteGitHubToken: (id: string) => write<{ deleted: string }>(`/github-tokens/${segment(id)}`, 'DELETE'),
  testGitHubToken: (id: string, repo?: string) => write<GitHubTokenTestResult>(`/github-tokens/${segment(id)}/test`, 'POST', repo ? { repo } : {}),

  config: (id: string, signal?: AbortSignal) => read<RemoteConfigItem>(`${app(id)}/config`, signal),
  saveConfig: (id: string, data: Record<string, unknown>) => write<RemoteConfigItem>(`${app(id)}/config`, 'PUT', data),
  publicConfig: (id: string, etag: string) => protocol(`${publicApp(id)}/config`, {
    headers: etag ? { 'If-None-Match': etag } : undefined,
  }),
  whitelist: (id: string, signal?: AbortSignal) => read<WhitelistEntry[]>(`${app(id)}/whitelist`, signal),
  addWhitelist: (id: string, device_id: string, note: string) => write<WhitelistEntry>(`${app(id)}/whitelist`, 'POST', { device_id, note }),
  removeWhitelist: (id: string, device_id: string) => write(query(`${app(id)}/whitelist`, { device_id }), 'DELETE'),
  crashes: (appID: string, page: number, signal?: AbortSignal) =>
    read<Page<CrashReportItem>>(query('/crashes', { app_id: appID, page, page_size: 20 }), signal),
  crashGroups: (appID: string, status = '', signal?: AbortSignal) =>
    read<CrashGroupItem[]>(query('/crashes/groups', { app_id: appID, status }), signal),
  updateCrashGroupStatus: (fingerprint: string, app_id: string, status: CrashGroupItem['status']) =>
    write<{ fingerprint: string; status: string }>(`/crashes/groups/${segment(fingerprint)}`, 'PUT', { app_id, status }),
  reportCrash: (id: string, data: CrashReportInput) => envelope<{ id: number }>(`${publicApp(id)}/crashes`, json('POST', data)),

  projects: (signal?: AbortSignal) => read<DocProject[]>('/docs/projects', signal),
  searchDocs: (q: string, project_id: string, signal?: AbortSignal) =>
    read<DocFileRef[]>(query('/docs/search', { q, project_id, limit: 50 }), signal),
  docContent: (doc: DocFileRef, signal?: AbortSignal) =>
    read<DocFileItem>(query('/docs/content', { project_id: doc.project_id, path: doc.path }), signal),
  mcpCall: (token: string, name: string, args: Record<string, unknown>) => protocol('/mcp', {
    ...json('POST', { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
    headers: { 'Content-Type': 'application/json', Accept: 'application/json, text/event-stream', Authorization: `Bearer ${token}` },
  }),

  configYAML: (signal?: AbortSignal) => read<ConfigYAML>('/system/config-yaml', signal),
  systemMonitor: (days: 7 | 30 = 30, signal?: AbortSignal) => read<SystemMonitor>(query('/system/monitor', { days }), signal),
  sslCheck: () => write<SSLStatus[]>('/system/monitor/ssl-check', 'POST'),
  probeAll: () => write<ProbeRecord[]>('/system/monitor/probe-all', 'POST'),
  versionCheck: (force = false, signal?: AbortSignal) =>
    read<VersionCheckResult>(force ? '/system/version-check?force=1' : '/system/version-check', signal),
  alertChannels: (signal?: AbortSignal) => read<AlertChannel[]>('/system/alerts', signal),
  createAlertChannel: (input: { name: string; kind: AlertKind; webhook_url: string; events: AlertEvent[]; enabled: boolean }) =>
    write<AlertChannel>('/system/alerts', 'POST', input),
  updateAlertChannel: (id: number, input: { name: string; kind: AlertKind; webhook_url: string; events: AlertEvent[]; enabled: boolean }) =>
    write<{ id: number }>(`/system/alerts/${id}`, 'PUT', input),
  deleteAlertChannel: (id: number) => write<{ deleted: number }>(`/system/alerts/${id}`, 'DELETE'),
  testAlertChannel: (id: number) => write<{ ok: boolean; error: string }>(`/system/alerts/${id}/test`, 'POST'),
  ipBlacklist: (signal?: AbortSignal) => read<BlacklistEntry[]>('/system/ip-blacklist', signal),
  blockIP: (input: { ip: string; reason: string; ttl_hours?: number }) => write<BlacklistEntry>('/system/ip-blacklist', 'POST', input),
  unblockIP: (ip: string) => write<{ unblocked: string }>(query('/system/ip-blacklist', { ip }), 'DELETE'),
  async jobs(page = 1, signal?: AbortSignal): Promise<Page<SyncJobItem> & { webhooks: WebhookReceipt[] }> {
    const dto = await read<Page<JobDTO> & { webhooks: WebhookReceipt[] }>(query('/sync/jobs', { page, page_size: 20 }), signal);
    return { ...dto, items: dto.items.map(toJob) };
  },
  triggerSync: (target: string, job_type: JobType = 'full') => write<{ job_ids: number[] }>(`/sync/${segment(target)}`, 'POST', { job_type }),
  async backup(): Promise<BackupSnapshot> { return toBackup(await write<BackupDTO>('/system/backup', 'POST')); },
};
