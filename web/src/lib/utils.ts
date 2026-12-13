import type { AppItem, StoragePolicy, StorageProviderItem } from '../types/shiphub';

export function cmpSemver(a: string, b: string): number {
  const pa = a.replace(/^v/, '').split('-')[0].split('.').map(Number);
  const pb = b.replace(/^v/, '').split('-')[0].split('.').map(Number);
  for (let i = 0; i < 3; i += 1) {
    const av = pa[i] || 0;
    const bv = pb[i] || 0;
    if (av > bv) return 1;
    if (av < bv) return -1;
  }
  return 0;
}

export function nowTime(): string {
  return new Date().toTimeString().slice(0, 8);
}

export function formatTime(value?: string | null): string {
  if (!value) return '—';
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? value : date.toLocaleString();
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 ** 2) return `${(bytes / 1024).toFixed(1)} KiB`;
  if (bytes < 1024 ** 3) return `${(bytes / 1024 ** 2).toFixed(1)} MiB`;
  return `${(bytes / 1024 ** 3).toFixed(2)} GiB`;
}

export function safeImageURL(value?: string): string | undefined {
  if (!value) return undefined;
  try {
    const url = new URL(value, window.location.origin);
    return url.protocol === 'https:' || url.protocol === 'http:' ? url.href : undefined;
  } catch {
    return undefined;
  }
}

export function generateAppsYaml(
  policy: StoragePolicy,
  providers: StorageProviderItem[],
  apps: AppItem[],
): string {
  const provStr = providers
    .map(
      (p) =>
        `  ${p.id}:\n    type: ${p.type}\n    enabled: ${p.enabled}\n    bucket: ${p.bucket}\n    domain: ${p.domain}${
          p.type !== 'local' ? `\n    secret_ref: ${p.secret_ref}` : ''
        }\n    sign_ttl: ${p.sign_ttl}`,
    )
    .join('\n\n');

  const appsStr = apps
    .map(
      (a) =>
        `  - id: ${a.id}\n    name: ${a.name}\n    enabled: ${a.enabled}\n    icon: ${a.icon}\n    repo: "${a.repo}"\n    private: ${a.private}\n    platforms: [${a.platforms.join(', ')}]${
          a.assets_repo ? `\n    assets_repo: "${a.assets_repo}"` : ''
        }\n    storage: ${a.storage}`,
    )
    .join('\n\n');

  return `schema_version: 1\n\nstorage_policy:\n  auto_oss_threshold_mb: ${policy.auto_oss_threshold_mb}\n  default_large_storage: ${policy.default_large_storage}\n  local_cache_max_mb: ${policy.local_cache_max_mb}\n\nstorage_providers:\n${provStr}\n\napps:\n${appsStr}\n`;
}

export function parseReleaseFilename(fileName: string): Record<string, string> {
  const f = fileName.trim().toLowerCase();
  if (f.includes('sha256') || f.endsWith('.sig') || f.endsWith('.asc')) {
    return {
      role: 'checksum_or_signature_sidecar',
      action: '解析校验和/签名并自动回填到同 Release 主安装包记录',
    };
  }
  let platform = 'universal';
  let arch = 'universal';
  const format = f.includes('.') ? f.split('.').pop() || '' : '';

  if (f.endsWith('.apk') || f.endsWith('.aab')) platform = 'android';
  else if (f.endsWith('.ipa')) platform = 'ios';
  else if (f.endsWith('.dmg') || f.endsWith('.pkg') || f.includes('macos') || f.includes('darwin'))
    platform = 'macos';
  else if (f.endsWith('.exe') || f.endsWith('.msi') || f.includes('win')) platform = 'windows';
  else if (f.endsWith('.appimage') || f.endsWith('.deb') || f.includes('linux')) platform = 'linux';

  if (f.includes('arm64') || f.includes('aarch64')) arch = 'arm64';
  else if (f.includes('armeabi-v7a') || f.includes('armv7') || f.includes('armhf')) arch = 'armv7';
  else if (f.includes('x64') || f.includes('x86_64') || f.includes('amd64')) arch = 'x64';
  else if (f.includes('x86') || f.includes('i386')) arch = 'x86';

  return { role: 'installable_binary', platform, arch, format };
}
