import { useCallback, useId, useState } from 'react';
import type { ReactNode } from 'react';
import { apiClient, errorText, formatResponse, publicApp } from '../api/client';
import { useResource } from '../api/useResource';
import { formatTime, parseReleaseFilename } from '../lib/utils';
import { PLATFORMS } from '../types/shiphub';
import type {
  AppItem, AppModules, CDNAuthMode, Channel, CrashReportItem, DocProject, GitHubTokenItem, MinimumVersions, Platform,
  ReleaseItem, StorageProviderItem, StorageType, StoreAssetItem,
} from '../types/shiphub';
import { ConfirmDialog, Drawer, ItemIcon, Pill, ResourceNotice } from './ui';

type Copy = (text: string, message: string) => void;
type Close = () => void;
const identifier = '[a-z0-9][a-z0-9\\-]{1,31}';
const repoPattern = '[^\\/\\s]+/[^\\/\\s]+';
const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-3';

function Field({ label, children }: { label: string; children: ReactNode }) {
  return <label className="flex flex-col gap-1 text-xs"><span style={{ color: 'var(--text-muted)' }}>{label}</span>{children}</label>;
}

function useAction() {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  async function run(action: () => Promise<unknown>): Promise<boolean> {
    if (pending) return false;
    setPending(true);
    setError('');
    try { await action(); return true; }
    catch (error) { setError(errorText(error)); return false; }
    finally { setPending(false); }
  }
  return { pending, error, run };
}

function newApp(): AppItem {
  return {
    id: '', name: '', repo: '', assets_repo: '', icon: 'sparkles', color: '#818cf8', enabled: true,
    private: false, platforms: ['android', 'windows'], storage: 'local', latest_version: '', latest_beta: '', force_update: false,
    channels: ['stable', 'beta'], keep_latest_only: false, min_supported_version: {}, updater_adapters: { tauri: false, electron: false, sparkle: false },
    modules: { updates: true, store: false, docs: true, remote_config: true, crash_report: true },
    doc_paths: ['docs/', 'README.md'], beta_mode: 'public', releases: [],
  };
}

const moduleLabels: Record<keyof AppModules, string> = {
  updates: '应用更新', store: '资源商店', docs: '文档索引', remote_config: '远程配置', crash_report: '崩溃上报',
};

export function AppFormDrawer({ editing, providers, githubTokens, onClose, onSave, onToggleEnabled, onDelete }: {
  editing: AppItem | null;
  providers: StorageProviderItem[];
  githubTokens: GitHubTokenItem[];
  onClose: Close;
  onSave: (app: AppItem, isEdit: boolean) => Promise<void>;
  onToggleEnabled: (id: string) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
}) {
  const [item, setItem] = useState(() => editing ?? newApp());
  const [docPaths, setDocPaths] = useState(item.doc_paths.join(', '));
  const [pendingConfirm, setPendingConfirm] = useState<{
    title: string; description: string; confirmText: string; danger?: boolean; action: () => Promise<unknown>;
  } | null>(null);
  const retentionHint = useId();
  const { pending, error, run } = useAction();
  const modules = item.modules ?? { ...newApp().modules!, store: !!item.assets_repo };
  const set = (patch: Partial<AppItem>) => setItem((previous) => ({ ...previous, ...patch }));
  const close = () => { if (!pending) onClose(); };

  return <Drawer open title={editing ? `编辑托管应用：${editing.id}` : '新增托管应用'} onClose={close}
    footer={<><button className="sh-btn" onClick={close} disabled={pending}>取消</button><button form="app-editor" className="sh-btn sh-btn-primary" disabled={pending}>
      {pending ? '正在保存…' : editing ? '保存变更并热重载' : '创建并热重载 apps.yaml'}
    </button></>}>
    <ResourceNotice error={error} />
    <form id="app-editor" className="flex flex-col gap-3.5" onSubmit={(event) => {
      event.preventDefault();
      const result = { ...item, name: item.name.trim(), repo: item.repo.trim(), assets_repo: item.assets_repo.trim(), modules,
        doc_paths: docPaths.split(',').map((path) => path.trim()).filter(Boolean) };
      if (editing) {
        setPendingConfirm({
          title: `确认保存对「${editing.name} (${editing.id})」的修改？`,
          description: '保存后会原子回写 apps.yaml 并立即热重载配置，可能触发新的仓库同步任务。',
          confirmText: '确认保存并热重载',
          action: () => onSave(result, true),
        });
      } else {
        void run(() => onSave(result, false));
      }
    }}>
      <div className={grid}>
        <Field label="app_id"><input className="sh-input font-mono" required pattern={identifier} disabled={Boolean(editing)} placeholder="notes-sync"
          value={item.id} onChange={(e) => set({ id: e.target.value })} /></Field>
        <Field label="显示名称"><input className="sh-input" required maxLength={100} value={item.name} onChange={(e) => set({ name: e.target.value })} /></Field>
        <Field label="主代码仓库 (owner/repo)"><input className="sh-input font-mono" required pattern={repoPattern} value={item.repo} onChange={(e) => set({ repo: e.target.value })} /></Field>
        <Field label="主仓分支（可选）"><input className="sh-input font-mono" value={item.branch ?? ''} onChange={(e) => set({ branch: e.target.value })} /></Field>
        <Field label="资源仓库（可选）"><input className="sh-input font-mono" pattern={repoPattern} value={item.assets_repo} onChange={(e) => set({ assets_repo: e.target.value })} /></Field>
        <Field label="资源仓分支（可选）"><input className="sh-input font-mono" value={item.assets_branch ?? ''} onChange={(e) => set({ assets_branch: e.target.value })} /></Field>
        <Field label="默认存储驱动"><select className="sh-select" value={item.storage} onChange={(e) => set({ storage: e.target.value })}>
          {providers.length === 0 && <option value="local">local</option>}
          {providers.filter((provider) => provider.enabled).map((provider) => <option key={provider.id} value={provider.id}>{provider.id}</option>)}
        </select></Field>
        <Field label="GitHub Token 凭证"><select className="sh-select" value={item.github_token_id ?? ''} onChange={(e) => set({ github_token_id: e.target.value })}>
          <option value="">默认（公有仓或 .env 兜底）</option>
          {githubTokens.map((t) => <option key={t.id} value={t.id}>{t.name} ({t.id}){t.owner_hint ? ` · ${t.owner_hint}` : ''}</option>)}
        </select></Field>
        <Field label="Beta 发布策略"><select className="sh-select" value={item.beta_mode || 'public'} onChange={(e) => set({ beta_mode: e.target.value as AppItem['beta_mode'] })}>
          <option value="public">公开</option><option value="whitelist">仅白名单</option>
        </select></Field>
        <Field label="图标名称 (Lucide)"><input className="sh-input font-mono" value={item.icon} onChange={(e) => set({ icon: e.target.value })} /></Field>
        <Field label="图标 URL（可选）"><input className="sh-input font-mono" value={item.icon_url ?? ''} onChange={(e) => set({ icon_url: e.target.value })} /></Field>
      </div>
      <Field label="描述"><input className="sh-input" value={item.description ?? ''} onChange={(e) => set({ description: e.target.value })} /></Field>
      <Field label="文档路径（逗号分隔）"><input className="sh-input font-mono" value={docPaths} onChange={(e) => setDocPaths(e.target.value)} /></Field>
      <CheckGroup legend="支持平台">{PLATFORMS.map((platform) => <Check key={platform} label={platform} checked={item.platforms.includes(platform)} onChange={(checked) =>
        set({ platforms: checked ? [...item.platforms, platform] : item.platforms.filter((value) => value !== platform) })} />)}</CheckGroup>
      <CheckGroup legend="启用模块">{(Object.keys(moduleLabels) as (keyof AppModules)[]).map((name) =>
        <Check key={name} label={moduleLabels[name]} checked={modules[name]} onChange={(checked) => set({ modules: { ...modules, [name]: checked } })} />)}</CheckGroup>
      <CheckGroup legend="桌面更新协议">
        {(['electron', 'tauri', 'sparkle'] as const).map((name) => <Check key={name} label={name} checked={item.updater_adapters[name]}
          onChange={(checked) => set({ updater_adapters: { ...item.updater_adapters, [name]: checked } })} />)}
      </CheckGroup>
      <CheckGroup legend="仓库与发布通道">
        <Check label="私有 GitHub 仓库" checked={item.private} onChange={(checked) => set({ private: checked })} />
        {(['stable', 'beta'] as const).map((channel) => <Check key={channel} label={channel} checked={(item.channels ?? ['stable', 'beta']).includes(channel)}
          onChange={(checked) => { const channels = item.channels ?? ['stable', 'beta']; set({ channels: checked ? [...channels, channel] : channels.filter((value) => value !== channel) }); }} />)}
      </CheckGroup>
      <CheckGroup legend="版本保留">
        <Check label="仅保留最新版本" checked={item.keep_latest_only ?? false} describedBy={retentionHint} onChange={(checked) => set({ keep_latest_only: checked })} />
        <p id={retentionHint} className="basis-full text-xs" style={{ color: 'var(--text-muted)' }}>
          同步成功后，Stable 和 Beta 各保留一个最新可用版本，清理 ShipHub 中的旧版产物。
        </p>
      </CheckGroup>
    </form>
    {editing && <div className="sh-card flex items-center gap-2 flex-wrap">
      <strong className="text-xs flex-1">应用状态管理</strong>
      <button className="sh-btn sh-btn-sm" disabled={pending} onClick={() => setPendingConfirm({
        title: editing.enabled ? `确认暂停停用「${editing.id}」？` : `确认恢复启用「${editing.id}」？`,
        description: editing.enabled ? '停用后该应用将暂停对外分发更新和资源商店，但保留历史记录。' : '恢复启用后将立即恢复对外分发与同步。',
        confirmText: editing.enabled ? '确认停用' : '确认启用',
        danger: editing.enabled,
        action: () => onToggleEnabled(editing.id),
      })}>{editing.enabled ? '暂停停用' : '恢复启用'}</button>
      <button className="sh-btn sh-btn-danger sh-btn-sm" disabled={pending} aria-describedby={retentionHint} onClick={() => setPendingConfirm({
        title: `确认删除应用「${editing.id}」？`,
        description: '此操作会从 apps.yaml 中移除该应用配置（远程 OSS 物理文件会被安全保留）。',
        confirmText: '确认删除',
        danger: true,
        action: () => onDelete(editing.id),
      })}>删除应用</button>
      <span id={retentionHint} className="sr-only">远程 OSS 文件保留</span>
    </div>}
    <ConfirmDialog
      open={Boolean(pendingConfirm)}
      title={pendingConfirm?.title ?? ''}
      description={pendingConfirm?.description ?? ''}
      confirmText={pendingConfirm?.confirmText}
      danger={pendingConfirm?.danger}
      busy={pending}
      onCancel={() => setPendingConfirm(null)}
      onConfirm={() => {
        const act = pendingConfirm?.action;
        if (!act) return;
        void run(async () => {
          await act();
          setPendingConfirm(null);
        });
      }}
    />
  </Drawer>;
}

function CheckGroup({ legend, children }: { legend: string; children: ReactNode }) {
  return <fieldset className="flex flex-wrap gap-2"><legend className="mb-1.5 text-xs" style={{ color: 'var(--text-muted)' }}>{legend}</legend>{children}</fieldset>;
}

function Check({ label, checked, onChange, describedBy }: { label: string; checked: boolean; onChange: (value: boolean) => void; describedBy?: string }) {
  return <label className="flex items-center gap-1.5 border rounded-lg px-2 py-1 text-xs" style={{ borderColor: 'var(--border)' }}>
    <input type="checkbox" checked={checked} aria-describedby={describedBy} onChange={(e) => onChange(e.target.checked)} />{label}
  </label>;
}

export function AppReleasesDrawer({ app, onClose, onUpdateMinVersion, onUpdateRelease }: {
  app: AppItem;
  onClose: Close;
  onUpdateMinVersion: (appId: string, versions: MinimumVersions) => Promise<void>;
  onUpdateRelease: (appId: string, releaseId: number, patch: Partial<Pick<ReleaseItem, 'force_update' | 'status' | 'rollout_percent'>>) => Promise<void>;
}) {
  const read = useCallback((signal: AbortSignal) => apiClient.releases(app.id, signal), [app.id]);
  const resource = useResource(`${app.id}:${app.last_release_sync_at ?? ''}`, read);
  const releases = resource.data;
  const [versions, setVersions] = useState(app.min_supported_version);
  const [pendingConfirm, setPendingConfirm] = useState<{
    title: string; description: string; confirmText: string; danger?: boolean; action: () => Promise<unknown>;
  } | null>(null);
  const { pending, error, run } = useAction();
  const update = async (release: ReleaseItem, patch: Partial<Pick<ReleaseItem, 'force_update' | 'status' | 'rollout_percent'>>) => {
    if (await run(() => onUpdateRelease(app.id, release.id, patch))) resource.reload();
  };
  return <Drawer open title={`${app.name} · 版本与更新策略`} subtitle={app.repo} onClose={onClose}>
    <ResourceNotice error={error} />
    <form className="sh-card flex flex-col gap-3" onSubmit={(event) => {
      event.preventDefault();
      const next: MinimumVersions = {};
      for (const platform of PLATFORMS) {
        const value = versions[platform]?.trim();
        if (value) next[platform] = value;
      }
      setPendingConfirm({
        title: `确认修改「${app.id}」的最低兼容版本？`,
        description: '低于该版本的客户端在检查更新时会收到 force_update: true 强制更新提示。',
        confirmText: '确认保存',
        action: () => onUpdateMinVersion(app.id, next),
      });
    }}>
      <div className="text-xs font-semibold">最低兼容版本（留空则移除该平台限制）</div>
      <div className="grid grid-cols-2 sm:grid-cols-3 gap-2">
        {PLATFORMS.map((platform) => <Field key={platform} label={platform}>
          <input className="sh-input font-mono min-w-0" placeholder="1.0.0" value={versions[platform] ?? ''}
            onChange={(e) => setVersions({ ...versions, [platform]: e.target.value })} />
        </Field>)}
      </div>
      <button disabled={pending} className="sh-btn sh-btn-primary sh-btn-sm self-end">保存最低版本</button>
    </form>
    <ResourceNotice loading={resource.loading && !releases} error={resource.error} retry={resource.reload} />
    {releases?.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无版本，完成 Release 同步后会显示在此。</p>}
    {releases?.map((release) => <div key={release.id} className="sh-card flex flex-col gap-2.5">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <strong className="font-mono">{release.tag_name}</strong><Pill>{release.channel}</Pill><Pill>{release.status}</Pill>
        {release.channel === 'stable' && (
          <label className="inline-flex items-center gap-1" title="按设备 ID 一致性哈希进行百分比灰度放量">
            <span style={{ color: 'var(--text-muted)' }}>放量</span>
            <select
              className="sh-select py-0.5 px-1.5 text-xs font-mono"
              disabled={pending || resource.loading}
              value={release.rollout_percent ?? 100}
              onChange={(e) => {
                const pct = Number(e.target.value);
                setPendingConfirm({
                  title: `确认将 ${release.tag_name} 灰度放量调整为 ${pct}%？`,
                  description: pct < 100
                    ? `将仅向 ${pct}% 的稳定版设备（按 device_id 哈希）推送此版本，其余设备保持上一个全量版本。`
                    : '调整为 100% 后将向全部稳定版设备全量推送此版本。',
                  confirmText: '确认调整',
                  action: () => update(release, { rollout_percent: pct }),
                });
              }}
            >
              {[10, 25, 50, 75, 100].map((v) => <option key={v} value={v}>{v}%</option>)}
            </select>
          </label>
        )}
        <span className="flex-1">{formatTime(release.published_at)}</span>
        <label className="flex items-center gap-1 cursor-pointer"><input type="checkbox" disabled={pending || resource.loading} checked={release.force_update}
          onChange={(e) => {
            const nextVal = e.target.checked;
            setPendingConfirm({
              title: nextVal ? `确认对 ${release.tag_name} 开启强制更新？` : `确认对 ${release.tag_name} 关闭强制更新？`,
              description: nextVal ? '开启后旧版本客户端升级到此版本时将无法跳过。' : '关闭后客户端可选择稍后再更新。',
              confirmText: '确认修改',
              danger: nextVal,
              action: () => update(release, { force_update: nextVal }),
            });
          }} />强制更新</label>
        {release.status !== 'draft' && <button className="sh-btn sh-btn-sm" disabled={pending || resource.loading}
          onClick={() => {
            const nextStatus = release.status === 'yanked' ? 'active' : 'yanked';
            setPendingConfirm({
              title: nextStatus === 'yanked' ? `确认撤回版本 ${release.tag_name}？` : `确认恢复发布 ${release.tag_name}？`,
              description: nextStatus === 'yanked' ? '撤回后客户端检查更新时将自动忽略该版本。' : '恢复后客户端将重新可检测到该版本。',
              confirmText: nextStatus === 'yanked' ? '确认撤回' : '确认恢复',
              danger: nextStatus === 'yanked',
              action: () => update(release, { status: nextStatus }),
            });
          }}>{release.status === 'yanked' ? '恢复发布' : '撤回版本'}</button>}
      </div>
      {release.changelog && <p className="text-xs whitespace-pre-wrap">{release.changelog}</p>}
      {release.assets.length === 0 && <p className="text-xs opacity-75">暂无构建产物</p>}
      {release.assets.map((asset) => <div key={asset.id} className="text-xs border-t pt-2 break-all" style={{ borderColor: 'var(--border)' }}>
        <strong className="font-mono">{asset.file_name}</strong> · {asset.platform}/{asset.arch} · {asset.size_label} · {asset.storage_provider || '—'} · {asset.sync_status}
        {asset.sha256 && <p className="font-mono opacity-75">SHA256 {asset.sha256}</p>}
        {asset.sync_error && <p style={{ color: 'var(--red)' }}>{asset.sync_error}</p>}
      </div>)}
    </div>)}
    <ConfirmDialog
      open={Boolean(pendingConfirm)}
      title={pendingConfirm?.title ?? ''}
      description={pendingConfirm?.description ?? ''}
      confirmText={pendingConfirm?.confirmText}
      danger={pendingConfirm?.danger}
      busy={pending}
      onCancel={() => setPendingConfirm(null)}
      onConfirm={() => {
        const act = pendingConfirm?.action;
        if (!act) return;
        void (async () => {
          await act();
          setPendingConfirm(null);
        })();
      }}
    />
  </Drawer>;
}

type UpdateFormat = 'standard' | 'electron' | 'tauri' | 'sparkle';

export function UpdateSimulatorDrawer({ apps, onClose }: { apps: AppItem[]; onClose: Close }) {
  const available = apps.filter((app) => app.enabled && app.modules?.updates);
  const [appId, setAppId] = useState('');
  const [format, setFormat] = useState<UpdateFormat>('standard');
  const [current, setCurrent] = useState('0.0.0');
  const [platform, setPlatform] = useState<Platform>('windows');
  const [channel, setChannel] = useState<Channel>('stable');
  const [arch, setArch] = useState('');
  const [device, setDevice] = useState('');
  const [output, setOutput] = useState('');
  const { pending, run, error } = useAction();
  const app = available.find((a) => a.id === appId) ?? available[0];
  const desktop = ['windows', 'macos', 'linux'];
  const formatOptions: UpdateFormat[] = ['standard'];
  if (app) for (const name of ['tauri', 'electron', 'sparkle'] as const) {
    if (app.updater_adapters[name] && (name === 'sparkle' ? app.platforms.includes('macos') : app.platforms.some((p) => desktop.includes(p)))) formatOptions.push(name);
  }
  const selectedFormat = formatOptions.includes(format) ? format : 'standard';
  const supported = app?.platforms.length ? app.platforms : PLATFORMS;
  const platforms = selectedFormat === 'sparkle' ? ['macos'] as const : selectedFormat === 'standard' ? supported : supported.filter((p) => desktop.includes(p));
  const selectedPlatform = platforms.find((p) => p === platform) ?? platforms[0];
  const selectedArch = arch || (selectedFormat === 'sparkle' ? 'universal' : 'x64');
  const channels = app?.channels ?? ['stable', 'beta'];
  const selectedChannel = channels.includes(channel) ? channel : channels[0];
  const params = new URLSearchParams();
  if (selectedChannel) params.set('channel', selectedChannel);
  if (device.trim()) params.set('device_id', device.trim());
  const base = app ? `${publicApp(app.id)}/updates` : '';
  let path = '';
  if (base && selectedPlatform && selectedChannel) {
    if (selectedFormat === 'standard') {
      params.set('platform', selectedPlatform);
      params.set('arch', selectedArch);
      params.set('current_version', current.trim());
      path = `${base}/latest?${params}`;
    } else if (selectedFormat === 'tauri') {
      const target = selectedPlatform === 'macos' ? 'darwin' : selectedPlatform;
      path = `${base}/tauri/${target}/${selectedArch}/${encodeURIComponent(current.trim())}?${params}`;
    } else if (selectedFormat === 'electron') {
      params.delete('channel');
      params.set('arch', selectedArch);
      const suffix = selectedPlatform === 'macos' ? '-mac' : selectedPlatform === 'linux' ? '-linux' : '';
      path = `${base}/electron/${selectedChannel}/${selectedChannel === 'beta' ? 'beta' : 'latest'}${suffix}.yml?${params}`;
    } else {
      params.set('arch', selectedArch);
      path = `${base}/sparkle/appcast.xml?${params}`;
    }
  }
  const currentRequired = selectedFormat === 'standard' || selectedFormat === 'tauri';

  async function send() {
    if (!app || !path || !selectedPlatform) return;
    const result = await apiClient.updateCheck(path);
    const hint = result.status === 404 && selectedFormat === 'electron' ? '当前通道没有可用的 Electron 安装包。\n\n' : '';
    setOutput(hint + formatResponse(result));
  }

  return <Drawer open title="客户端更新检查与框架联调" onClose={onClose}>
    {available.length === 0 ? <p className="text-xs">暂无启用更新模块的应用。</p> : <>
      <fieldset disabled={pending} className={grid}>
        <Field label="目标应用"><select className="sh-select" value={app?.id ?? ''} onChange={(e) => { setAppId(e.target.value); setOutput(''); }}>
          {available.map((item) => <option key={item.id} value={item.id}>{item.id}</option>)}
        </select></Field>
        <Field label="协议适配器"><select className="sh-select font-mono" value={selectedFormat} onChange={(e) => { setFormat(e.target.value as UpdateFormat); setOutput(''); }}>
          {formatOptions.map((value) => <option key={value} value={value}>{value === 'standard' ? '标准 JSON' : ({ tauri: 'Tauri', electron: 'Electron', sparkle: 'Sparkle' })[value]}</option>)}
        </select></Field>
        <Field label="platform"><select className="sh-select" value={selectedPlatform} onChange={(e) => setPlatform(e.target.value as Platform)}>
          {platforms.map((value) => <option key={value}>{value}</option>)}
        </select></Field>
        <Field label="arch"><select className="sh-select" value={selectedArch} onChange={(e) => setArch(e.target.value)}>
          {['x64', 'arm64', 'armv7', 'x86', 'universal'].map((value) => <option key={value}>{value}</option>)}
        </select></Field>
        <Field label="channel"><select className="sh-select" value={selectedChannel ?? ''} onChange={(e) => setChannel(e.target.value as Channel)}>
          {channels.length === 0 && <option value="">未配置通道</option>}{channels.map((value) => <option key={value}>{value}</option>)}
        </select></Field>
        {currentRequired && <Field label="current_version"><input className="sh-input font-mono" value={current} onChange={(e) => setCurrent(e.target.value)} /></Field>}
        <Field label="device_id（可选）"><input className="sh-input font-mono" maxLength={256} value={device} onChange={(e) => setDevice(e.target.value)} /></Field>
      </fieldset>
      {path && <code className="text-xs break-all">GET {path}</code>}
      <button className="sh-btn sh-btn-primary sh-btn-sm self-start" disabled={pending || !path || currentRequired && !current.trim()}
        onClick={() => { setOutput(''); void run(send); }}>{pending ? '请求中…' : '发送更新请求'}</button>
      <ResourceNotice error={error} />
    </>}
    <pre className="sh-code min-h-[230px]" aria-live="polite">{output || '发送请求后查看响应。'}</pre>
  </Drawer>;
}

export function ParserTestDrawer({ onClose }: { onClose: Close }) {
  const [filename, setFilename] = useState('example-1.2.0-macos-arm64.dmg');
  return <Drawer open title="文件名规则预览" subtitle="在浏览器中预览常用规则。实际解析以 Release 同步结果为准。" onClose={onClose}>
    <Field label="产物文件名"><input className="sh-input font-mono" value={filename} onChange={(e) => setFilename(e.target.value)} /></Field>
    <pre className="sh-code">{JSON.stringify(parseReleaseFilename(filename), null, 2)}</pre>
  </Drawer>;
}

export function AssetDetailDrawer({ asset, onClose, onCopy }: { asset: StoreAssetItem; onClose: Close; onCopy: Copy }) {
  const manifest = asset.manifest ?? {
    schema_version: 1, id: asset.id, app_id: asset.app_id, scope: asset.scope, category: asset.category, name: asset.name,
    version: asset.version, platforms: asset.platforms, tags: asset.tags, author: asset.author, description: asset.description,
    compatibility: { min_app_version: asset.min_app_version, max_app_version: asset.max_app_version },
    preview: { icon: asset.icon, swatches: asset.swatches }, artifact: { file: 'package.zip', sha256: asset.sha256 }, payload: asset.payload,
  };
  const rendered = JSON.stringify(manifest, null, 2);
  return <Drawer open title={`${asset.name} v${asset.version}`} onClose={onClose} footer={<button className="sh-btn" onClick={() => onCopy(rendered, '已复制 Manifest')}>复制 Manifest</button>}>
    <div className="sh-card flex flex-col gap-3">
      <div className="flex items-center gap-2"><ItemIcon url={asset.manifest?.preview.icon_url} name={asset.icon} size={26} />
        <Pill>{asset.scope === 'shared' ? '共享' : asset.app_id}</Pill><Pill>{asset.status}</Pill><Pill mono>{asset.storage_provider}</Pill><span className="text-xs">{asset.size_label}</span>
      </div>
      {typeof asset.payload.preview_text === 'string' && <p>{asset.payload.preview_text}</p>}
      {asset.swatches.length > 0 && <div className="flex flex-wrap gap-2">
        {asset.swatches.map((color, index) => <span key={`${color}:${index}`} className="rounded border px-2 py-1 text-xs text-white" style={{ backgroundColor: color, textShadow: '0 1px 3px black' }}>{color}</span>)}
      </div>}
    </div>
    <pre className="sh-code">{rendered}</pre>
  </Drawer>;
}

export { SharedRepoDrawer, SharedAssetPublishDrawer } from './StoreDrawers';

export function StorePublishDrawer({ apps, sharedRepo, onClose, onSync }: {
  apps: AppItem[]; sharedRepo?: { enabled: boolean; repo: string; branch?: string }; onClose: Close; onSync: (target: string) => void;
}) {
  const [target, setTarget] = useState('all');
  const available = apps.filter((app) => app.enabled && app.modules?.store && app.assets_repo);
  const pathHint = target === 'all'
    ? 'shared/<category>/<asset_id>/manifest.json\n<app_id>/<category>/<asset_id>/manifest.json'
    : target === 'shared_assets'
      ? 'shared/<category>/<asset_id>/manifest.json'
      : `${target}/<category>/<asset_id>/manifest.json`;
  return <Drawer open title="GitOps 资源发布" onClose={onClose}>
    <Field label="同步目标"><select className="sh-select" value={target} onChange={(e) => setTarget(e.target.value)}>
      <option value="all">所有已配置资源仓</option>
      {sharedRepo?.enabled && <option value="shared_assets">跨应用共享资源仓 (shared · {sharedRepo.repo})</option>}
      {available.map((app) => <option key={app.id} value={app.id}>{app.name} ({app.id})</option>)}
    </select></Field>
    <p className="text-xs">提交资源包及 manifest.json 到已配置仓库的根目录路径。索引任务会校验归属、预览和产物，再更新资源目录。</p>
    <pre className="sh-code">{pathHint}</pre>
    <button className="sh-btn sh-btn-primary self-start" onClick={() => onSync(target)}>提交资源同步任务</button>
  </Drawer>;
}

export function ProviderFormDrawer({ editing, providers, onClose, onSave, onDelete }: {
  editing: StorageProviderItem | null; providers: StorageProviderItem[]; onClose: Close;
  onSave: (provider: StorageProviderItem, isEdit: boolean) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
}) {
  const [provider, setProvider] = useState<StorageProviderItem>(editing ?? { id: '', name: '', type: 'aliyun-oss', sign_ttl: '15m', enabled: true });
  const [keyId, setKeyId] = useState('');
  const [keySecret, setKeySecret] = useState('');
  const [cdnAuthKey, setCdnAuthKey] = useState('');
  const [pendingConfirm, setPendingConfirm] = useState<{
    title: string; description: string; confirmText: string; danger?: boolean; action: () => Promise<unknown>;
  } | null>(null);
  const { pending, error, run } = useAction();
  const set = (patch: Partial<StorageProviderItem>) => setProvider((previous) => ({ ...previous, ...patch }));
  const local = provider.type === 'local';
  const cdnMode = provider.cdn_auth_mode ?? '';
  const needsCDNKey = cdnMode === 'aliyun-type-a' || cdnMode === 'tencent-type-a';
  const close = () => { if (!pending) onClose(); };
  return <Drawer open title={editing ? `编辑存储驱动：${editing.id}` : '新增 OSS 存储驱动'} onClose={close}
    footer={<><button className="sh-btn" disabled={pending} onClick={close}>取消</button>
      <button form="provider-editor" className="sh-btn sh-btn-primary" disabled={pending}>{pending ? '正在保存…' : '保存并热重载'}</button></>}>
    <ResourceNotice error={error} />
    <form id="provider-editor" className="flex flex-col gap-3" onSubmit={(event) => {
      event.preventDefault();
      if (!editing && providers.some((item) => item.id === provider.id)) {
        void run(async () => { throw new Error('此驱动标识已存在，请在列表中编辑它。'); });
        return;
      }
      const result: StorageProviderItem = local
        ? { id: provider.id, type: provider.type, name: provider.name, sign_ttl: provider.sign_ttl, enabled: true }
        : { ...provider, access_key_id: keyId.trim(), access_key_secret: keySecret.trim(), cdn_auth_key: cdnAuthKey.trim() };
      if (editing) {
        setPendingConfirm({
          title: `确认保存对存储驱动「${editing.id}」的修改？`,
          description: keyId.trim() || cdnAuthKey.trim()
            ? '保存后会更新数据库加密密钥并热重载存储驱动实例。'
            : '保存后会原子回写 apps.yaml 并热重载存储驱动。',
          confirmText: '确认保存',
          action: () => onSave(result, true),
        });
      } else {
        void run(() => onSave(result, false));
      }
    }}>
      <div className={grid}>
        <Field label="驱动标识"><input className="sh-input font-mono" required pattern={identifier} disabled={!!editing} placeholder="r2 或 aliyun-oss" value={provider.id}
          onChange={(e) => set({ id: e.target.value })} /></Field>
        <Field label="协议类型"><select className="sh-select" value={provider.type} disabled={local} onChange={(e) => set({ type: e.target.value as StorageType })}>
          {local && <option value="local">local</option>}{['cloudflare-r2', 'aliyun-oss', 'tencent-cos', 's3'].map((type) => <option key={type}>{type}</option>)}
        </select></Field>
        {!local && <>
          <Field label="Endpoint"><input className="sh-input font-mono" type="url" required placeholder="https://…" value={provider.endpoint ?? ''}
            onChange={(e) => set({ endpoint: e.target.value })} /></Field>
          <Field label="Region"><input className="sh-input font-mono" required placeholder="auto / cn-hongkong" value={provider.region ?? ''} onChange={(e) => set({ region: e.target.value })} /></Field>
          <Field label="Bucket"><input className="sh-input font-mono" required value={provider.bucket ?? ''} onChange={(e) => set({ bucket: e.target.value })} /></Field>
          <Field label="对象前缀（可选）"><input className="sh-input font-mono" value={provider.prefix ?? ''} onChange={(e) => set({ prefix: e.target.value })} /></Field>
          <Field label="加速域名（启用 CDN 时必填）"><input className="sh-input font-mono" type="url" required={cdnMode !== ''} placeholder="https://dl.yourdomain.com" value={provider.domain ?? ''} onChange={(e) => set({ domain: e.target.value })} /></Field>
          <Field label="签名 TTL（建议 CDN 设为 10m–15m）"><input className="sh-input font-mono" placeholder="15m" value={provider.sign_ttl ?? ''} onChange={(e) => set({ sign_ttl: e.target.value })} /></Field>
          <Field label="中国大陆 CDN 边缘鉴权模式">
            <select className="sh-select" value={cdnMode} onChange={(e) => set({ cdn_auth_mode: e.target.value as CDNAuthMode })}>
              <option value="">关闭（使用 OSS/S3 原生预签名）</option>
              <option value="aliyun-type-a">阿里云 CDN / ESA（Type A 鉴权）</option>
              <option value="tencent-type-a">腾讯云 CDN / EdgeOne（Type A 鉴权）</option>
              <option value="none">纯 CDN 无边缘鉴权（需配合防盗链）</option>
            </select>
          </Field>
          {needsCDNKey && <>
            <Field label={editing?.cdn_key_hint ? `CDN 鉴权密钥（当前 ${editing.cdn_key_hint}，留空不变）` : 'CDN 鉴权密钥（加密存入数据库）'}>
              <input type="password" className="sh-input font-mono" placeholder={editing?.cdn_key_hint ? '留空保持原密钥' : '与 CDN 控制台 URL 鉴权主密钥一致'}
                value={cdnAuthKey} onChange={(e) => setCdnAuthKey(e.target.value)} />
            </Field>
            <Field label="鉴权参数名（可选）">
              <input className="sh-input font-mono" placeholder={cdnMode === 'aliyun-type-a' ? '默认 auth_key' : '默认 sign'}
                value={provider.cdn_auth_param ?? ''} onChange={(e) => set({ cdn_auth_param: e.target.value.trim() })} />
            </Field>
          </>}
          <Field label={editing?.key_id_hint ? `AccessKey ID（当前 ${editing.key_id_hint}，留空不变）` : 'AccessKey ID（加密存入数据库）'}>
            <input className="sh-input font-mono" placeholder={editing?.key_id_hint ? '留空保持原密钥' : 'LTAI... / R2 Access Key ID'} value={keyId} onChange={(e) => setKeyId(e.target.value)} />
          </Field>
          <Field label={editing?.key_id_hint ? 'AccessKey Secret（留空不变）' : 'AccessKey Secret（加密存入数据库）'}>
            <input type="password" className="sh-input font-mono" placeholder={editing?.key_id_hint ? '留空保持原密钥' : '输入 AccessKey Secret'} value={keySecret} onChange={(e) => setKeySecret(e.target.value)} />
          </Field>
          <Field label=".env 凭证前缀（可选兜底）"><input className="sh-input font-mono" placeholder="留空则使用上方数据库加密密钥" value={provider.secret_ref ?? ''}
            onChange={(e) => set({ secret_ref: e.target.value })} /></Field>
        </>}
        {local && <Field label="签名 TTL"><input className="sh-input font-mono" placeholder="30m" value={provider.sign_ttl ?? ''} onChange={(e) => set({ sign_ttl: e.target.value })} /></Field>}
      </div>
      {!local && cdnMode !== '' && <div className="sh-card text-xs flex flex-col gap-1" style={{ color: 'var(--text-muted)' }}>
        <strong style={{ color: 'var(--text)' }}>CDN 控制台必配项（保存后点“探针测速”自动校验）</strong>
        <span>1. 开启「私有 Bucket 回源授权」，保持对象存储为私有读；</span>
        <span>2. 开启「Range 回源（分片回源）」以支持断点续传（探针将自动验证 HTTP 206）；</span>
        <span>3. 缓存规则中「忽略鉴权参数」作为缓存 Key，确保边缘高命中率；</span>
        <span>4. 开启「用量封顶 / 带宽封顶」与单 IP 限频，避免被刷流量。</span>
      </div>}
      {!local && <Check label="启用驱动" checked={provider.enabled} onChange={(enabled) => set({ enabled })} />}
    </form>
    {editing && !local && <div className="sh-card flex items-center gap-2 flex-wrap">
      <strong className="text-xs flex-1">删除驱动（需先解除应用绑定与大包兜底）</strong>
      <button className="sh-btn sh-btn-danger sh-btn-sm" disabled={pending} onClick={() => setPendingConfirm({
        title: `确认删除存储驱动「${editing.id}」？`,
        description: '将从 apps.yaml 中移除该驱动并删除已保存的加密密钥（不会删除远程 Bucket 中的文件）。',
        confirmText: '确认删除',
        danger: true,
        action: () => onDelete(editing.id),
      })}>删除驱动</button>
    </div>}
    <ConfirmDialog
      open={Boolean(pendingConfirm)}
      title={pendingConfirm?.title ?? ''}
      description={pendingConfirm?.description ?? ''}
      confirmText={pendingConfirm?.confirmText}
      danger={pendingConfirm?.danger}
      busy={pending}
      onCancel={() => setPendingConfirm(null)}
      onConfirm={() => {
        const act = pendingConfirm?.action;
        if (!act) return;
        void run(async () => {
          await act();
          setPendingConfirm(null);
        });
      }}
    />
  </Drawer>;
}

const SKILL_TEMPLATE = `---
name: shiphub-docs
description: Query project architecture, specs, and shared engineering docs from ShipHub MCP. Use whenever the user asks about project docs, design specs, APIs, changelogs, or cross-project conventions, and automatically resolve which ShipHub project applies to the current conversation.
---

# ShipHub Docs — 按项目检索与阅读文档

当你使用 \`shiphub-docs\` MCP 工具检索或阅读项目文档时，严格按以下步骤先锁定 \`project_id\`，再查文档，避免跨项目搜串。

## 第一步：确定当前对话对应的 \`project_id\`（按优先级）

1. **对话中显式点名**：如果用户明确提到了项目名/仓库名（例如“查 NoraMusic 的架构”或“查全局规范”）：
   - 全局规范直接使用 \`project_id = "global"\`。
   - 指定项目时调用 \`resolve_project(hint="<用户提到的项目名>")\` 锁定 \`project_id\`。
2. **工作区声明文件**：如果当前工作区根目录存在 \`.shiphub.json\`，读取其中的 \`project_id\` 字段。
3. **Git 仓库自动推导（最常用，零配置）**：
   - 运行 \`git remote get-url origin\` 获取远程地址（如 \`https://github.com/owner/repo.git\` 或 \`git@github.com:owner/repo.git\`）。
   - 调用 \`resolve_project(repo="<origin_url>", hint="<当前目录名>")\`，一次获取精确的 \`project_id\` 和文档目录树。
4. **兜底确认**：如果以上都未命中，调用 \`list_projects\` 列出所有已索引项目，请用户确认或按上下文选择。

## 第二步：携带 \`project_id\` 精准检索与分段阅读

1. **先看目录或检索**：
   - 已知项目但不知文档路径：调用 \`get_project_overview(project_id)\` 查看文档树（\`resolve_project\` 返回结果已包含文档树，无需重复调用）。
   - 按关键词查细节：调用 \`search_docs(query, project_id)\`，**始终传入已锁定的 \`project_id\`**；需要查跨项目通用规范时再额外查 \`project_id="global"\`。
2. **分段阅读正文**：
   - 调用 \`read_doc(project_id, path, start_line, end_line)\` 按需读取，避免一次性拉取超大文档。
`;

export function McpConfigDrawer({ projects, onClose, onCopy }: { projects: DocProject[]; onClose: Close; onCopy: Copy }) {
  const [tab, setTab] = useState<'global' | 'project' | 'skill'>('global');
  const [selectedProject, setSelectedProject] = useState(projects[0]?.project_id ?? '');
  const project = projects.find((p) => p.project_id === selectedProject) ?? projects[0];
  const buildConfig = (path: string, name = 'shiphub-docs') => JSON.stringify({
    mcpServers: {
      [name]: {
        url: `${window.location.origin}${path}`,
        headers: { Authorization: 'Bearer <SHIPHUB_MCP_TOKEN>' },
      },
    },
  }, null, 2);

  const globalHttp = buildConfig('/mcp');
  const projectPath = project ? `/mcp?project=${encodeURIComponent(project.project_id)}` : '/mcp?project=<project_id>';
  const projectHttp = buildConfig(projectPath);
  const shiphubJson = JSON.stringify({ project_id: project?.project_id ?? '<project_id>' }, null, 2);

  const primaryCopy = tab === 'global'
    ? { label: '复制全局 MCP 配置', text: globalHttp, msg: '已复制全局 MCP 配置' }
    : tab === 'project'
      ? { label: '复制单项目 MCP 配置', text: projectHttp, msg: '已复制单项目绑定 MCP 配置' }
      : { label: '复制 SKILL.md 全文', text: SKILL_TEMPLATE, msg: '已复制 shiphub-docs SKILL.md' };

  return <Drawer open title="AI 工具连接与 Skill 配置" onClose={onClose}
    footer={<button className="sh-btn sh-btn-primary" onClick={() => onCopy(primaryCopy.text, primaryCopy.msg)}>{primaryCopy.label}</button>}>
    <div className="flex items-center gap-1.5 flex-wrap">
      <button className={`sh-btn sh-btn-sm ${tab === 'global' ? 'sh-btn-primary' : ''}`} onClick={() => setTab('global')}>全局 MCP 配置</button>
      <button className={`sh-btn sh-btn-sm ${tab === 'project' ? 'sh-btn-primary' : ''}`} onClick={() => setTab('project')}>单项目绑定配置</button>
      <button className={`sh-btn sh-btn-sm ${tab === 'skill' ? 'sh-btn-primary' : ''}`} onClick={() => setTab('skill')}>全局 Skill (SKILL.md)</button>
    </div>

    {tab === 'global' && <>
      <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
        推荐在 AI 工具的全局 MCP 配置中接入此地址，再配合「全局 Skill」自动按当前 Git 仓库识别项目。请将占位符替换为服务端 <code>SHIPHUB_MCP_TOKEN</code>。
      </p>
      <div className="text-xs font-semibold">Streamable HTTP（推荐）</div>
      <pre className="sh-code">{globalHttp}</pre>
      <div className="text-xs font-semibold">SSE</div>
      <pre className="sh-code">{buildConfig('/mcp/sse')}</pre>
    </>}

    {tab === 'project' && <>
      <Field label="选择绑定的项目">
        <select className="sh-select font-mono" value={project?.project_id ?? ''} onChange={(e) => setSelectedProject(e.target.value)}>
          {projects.length === 0 && <option value="">暂无已索引文档项目</option>}
          {projects.map((p) => <option key={p.project_id} value={p.project_id}>{p.project_id} ({p.repo || p.name})</option>)}
        </select>
      </Field>
      <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
        使用带 <code>?project=...</code> 的 URL 后，该连接调用 <code>search_docs</code> / <code>get_project_overview</code> / <code>read_doc</code> 时会自动默认锁定该项目（显式传 <code>project_id="global"</code> 仍可查全局规范）。
      </p>
      <div className="text-xs font-semibold">项目级 MCP 配置（放入项目 .mcp.json）</div>
      <pre className="sh-code">{projectHttp}</pre>
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-semibold">可选：工作区声明文件（项目根目录 .shiphub.json）</span>
        <button className="sh-btn sh-btn-sm" onClick={() => onCopy(shiphubJson, '已复制 .shiphub.json')}>复制</button>
      </div>
      <pre className="sh-code">{shiphubJson}</pre>
    </>}

    {tab === 'skill' && <>
      <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
        保存到开发机全局目录 <code>~/.agents/skills/shiphub-docs/SKILL.md</code>（Antigravity / Codex / Claude Code 通用），在任意项目对话中 AI 会自动读取 <code>.shiphub.json</code> 或 <code>git remote</code> 并调用 <code>resolve_project</code> 精准锁定项目。
      </p>
      <pre className="sh-code max-h-[380px] whitespace-pre-wrap">{SKILL_TEMPLATE}</pre>
    </>}
  </Drawer>;
}

type McpTool = 'list_projects' | 'resolve_project' | 'search_docs' | 'read_doc' | 'get_project_overview';

export function McpSandboxDrawer({ projects, onClose }: {
  projects: DocProject[]; onClose: Close;
}) {
  const [tool, setTool] = useState<McpTool>('resolve_project');
  const [token, setToken] = useState('');
  const [projectId, setProjectId] = useState(projects[0]?.project_id ?? '');
  const [repo, setRepo] = useState('');
  const [hint, setHint] = useState('');
  const [path, setPath] = useState('');
  const [query, setQuery] = useState('');
  const [reply, setReply] = useState('');
  const { pending, error, run } = useAction();

  async function send() {
    const project = projectId.trim();
    let args: Record<string, unknown> = {};
    switch (tool) {
      case 'resolve_project':
        if (!repo.trim() && !hint.trim()) throw new Error('请输入 Git 仓库地址/slug 或项目关键词。');
        args = { ...(repo.trim() && { repo: repo.trim() }), ...(hint.trim() && { hint: hint.trim() }) };
        break;
      case 'search_docs':
        if (!query.trim()) throw new Error('请输入检索关键词。');
        args = { query: query.trim(), ...(project && { project_id: project }) };
        break;
      case 'read_doc':
        if (!project || !path.trim()) throw new Error('请输入项目和文档路径。');
        args = { project_id: project, path: path.trim() };
        break;
      case 'get_project_overview':
        if (!project) throw new Error('请输入项目。');
        args = { project_id: project };
        break;
    }
    setReply(formatResponse(await apiClient.mcpCall(token.trim(), tool, args)));
  }

  return <Drawer open title="MCP 联调沙盒" subtitle="POST /mcp · tools/call" onClose={onClose}>
    <form className="flex flex-col gap-3" onSubmit={(event) => { event.preventDefault(); setReply(''); void run(send); }}>
      <Field label="Bearer Token"><input className="sh-input font-mono" type="password" required autoComplete="off" value={token}
        onChange={(e) => setToken(e.target.value)} /></Field>
      <Field label="MCP 工具"><select className="sh-select font-mono" value={tool} onChange={(e) => { setTool(e.target.value as McpTool); setReply(''); }}>
        {['resolve_project', 'list_projects', 'search_docs', 'read_doc', 'get_project_overview'].map((name) => <option key={name}>{name}</option>)}
      </select></Field>
      {tool === 'resolve_project' && <>
        <Field label="repo（Git URL 或 owner/repo，可选）"><input className="sh-input font-mono" placeholder="git@github.com:NoraMusic/NoraMusic-Desktop.git" value={repo} onChange={(e) => setRepo(e.target.value)} /></Field>
        <Field label="hint（项目名 / 目录名关键词，可选）"><input className="sh-input" placeholder="noramusic" value={hint} onChange={(e) => setHint(e.target.value)} /></Field>
      </>}
      {tool !== 'list_projects' && tool !== 'resolve_project' && <Field label={tool === 'search_docs' ? 'project_id（可选）' : 'project_id'}>
        <input list="mcp-projects" className="sh-input font-mono" value={projectId} onChange={(e) => setProjectId(e.target.value)} />
        <datalist id="mcp-projects">{projects.map((item) => <option value={item.project_id} key={item.project_id} />)}</datalist>
      </Field>}
      {tool === 'read_doc' && <Field label="文档路径"><input className="sh-input font-mono" value={path} onChange={(e) => setPath(e.target.value)} /></Field>}
      {tool === 'search_docs' && <Field label="全文检索关键词"><input className="sh-input" value={query} onChange={(e) => setQuery(e.target.value)} /></Field>}
      <button className="sh-btn sh-btn-primary sh-btn-sm self-start" disabled={pending || !token.trim()}>{pending ? '请求中…' : '调用 MCP 工具'}</button>
    </form>
    <ResourceNotice error={error} />
    <pre aria-live="polite" className="sh-code min-h-[230px]">{reply || '调用后查看 JSON-RPC 响应。'}</pre>
  </Drawer>;
}

export function DocSourcesDrawer({ apps, projects, onClose }: { apps: AppItem[]; projects: DocProject[]; onClose: Close }) {
  return <Drawer open title="文档仓库源" onClose={onClose}>
    {projects.length === 0 && <p className="text-xs">还未配置文档源。</p>}
    {projects.map((project) => {
      const paths = apps.find((app) => app.id === project.project_id)?.doc_paths;
      return <div key={project.project_id} className="sh-card flex flex-col gap-2 text-xs">
        <div className="flex flex-wrap items-center gap-2"><strong>{project.name}</strong><Pill mono>{project.project_id}</Pill><Pill>{project.doc_count} 份文档</Pill></div>
        <div className="font-mono">{project.repo || '—'}</div>
        {paths && <div>文档路径：{paths.join(', ') || '无'}</div>}
        <div>最后同步 {formatTime(project.last_synced_at)}</div>
      </div>;
    })}
  </Drawer>;
}

export function CrashDetailDrawer({ crash, onClose }: { crash: CrashReportItem; onClose: Close }) {
  return <Drawer open title={`崩溃堆栈 · ${crash.app_id} v${crash.app_version}`} onClose={onClose}>
    <div className="sh-card text-xs flex flex-col gap-1.5">
      <span className="font-mono">{[crash.platform, crash.os_version].filter(Boolean).join(' ')}</span>
      <span>上报时间 {formatTime(crash.created_at)}</span>
      <span style={{ color: 'var(--red)' }}>{crash.error_message}</span>
    </div>
    <pre className="sh-code">{crash.stack_trace}</pre>
  </Drawer>;
}
