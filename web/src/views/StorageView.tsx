import { useState } from 'react';
import { Plus, Trash2, Zap } from 'lucide-react';
import { ConfirmDialog, Pill } from '../components/ui';
import { formatBytes } from '../lib/utils';
import type { AppItem, LocalCacheFile, StoragePolicy, StorageProviderItem } from '../types/shiphub';

const MiB = 1024 * 1024;

function cdnModeLabel(mode?: string): string {
  switch (mode) {
    case 'aliyun-type-a': return '阿里云 CDN/ESA (Type A)';
    case 'tencent-type-a': return '腾讯云 CDN/EdgeOne (Type A)';
    case 'none': return '纯 CDN 无边缘鉴权';
    default: return '未启用（OSS 原生预签名）';
  }
}

export function StorageView({ apps, policy, providers, cacheFiles, cacheBytes, busy, testingId, onUpdatePolicy,
  onAddProvider, onEditProvider, onTestProvider, onRemoveCacheFile, onPurgeColdCache }: {
  apps: AppItem[];
  policy: StoragePolicy;
  providers: StorageProviderItem[];
  cacheFiles: LocalCacheFile[];
  cacheBytes: number;
  busy: boolean;
  testingId: string | null;
  onUpdatePolicy: (patch: Partial<StoragePolicy>) => Promise<boolean>;
  onAddProvider: () => void;
  onEditProvider: (p: StorageProviderItem) => void;
  onTestProvider: (id: string) => void;
  onRemoveCacheFile: (key: string) => void;
  onPurgeColdCache: () => void;
}) {
  const [thresholdInput, setThresholdInput] = useState<string>();
  const [cacheLimitInput, setCacheLimitInput] = useState<string>();
  const [fallbackInput, setFallbackInput] = useState<string>();
  const [docsStorageInput, setDocsStorageInput] = useState<string>();
  const [rateMinInput, setRateMinInput] = useState<string>();
  const [rateHourInput, setRateHourInput] = useState<string>();
  const [maxTTLInput, setMaxTTLInput] = useState<string>();
  const [simAppId, setSimAppId] = useState('');
  const [simSize, setSimSize] = useState(45);
  const [pendingConfirm, setPendingConfirm] = useState<{
    title: string; description: string; confirmText: string; danger?: boolean; action: () => Promise<void> | void;
  } | null>(null);
  const fallback = fallbackInput ?? policy.default_large_storage;
  const docsStorage = docsStorageInput ?? (policy.docs_storage ?? '');
  const dirty = thresholdInput !== undefined || cacheLimitInput !== undefined || fallbackInput !== undefined ||
    docsStorageInput !== undefined || rateMinInput !== undefined || rateHourInput !== undefined || maxTTLInput !== undefined;
  const simApp = apps.find((app) => app.id === simAppId) ?? apps[0];
  const threshold = simApp?.auto_oss_threshold_mb ?? Number(thresholdInput ?? policy.auto_oss_threshold_mb);
  const routedToOSS = simApp?.storage === 'local' && threshold > 0 && simSize > threshold && !!fallback;
  const resolved = routedToOSS ? fallback : simApp?.storage;

  return (
    <div className="flex flex-col gap-3.5">
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-3.5">
        <form className="sh-card flex flex-col gap-3" onSubmit={(event) => {
          event.preventDefault();
          const patch: Partial<StoragePolicy> = {};
          if (thresholdInput !== undefined) patch.auto_oss_threshold_mb = Number(thresholdInput);
          if (cacheLimitInput !== undefined) patch.local_cache_max_mb = Number(cacheLimitInput);
          if (fallbackInput !== undefined) patch.default_large_storage = fallbackInput;
          if (docsStorageInput !== undefined) patch.docs_storage = docsStorageInput;
          if (rateMinInput !== undefined) patch.download_rate_limit_per_min = Number(rateMinInput);
          if (rateHourInput !== undefined) patch.download_burst_per_hour = Number(rateHourInput);
          if (maxTTLInput !== undefined) patch.max_sign_ttl_seconds = Number(maxTTLInput);
          setPendingConfirm({
            title: '确认修改全局存储分流与安全下载策略？',
            description: '修改后会立即回写 apps.yaml 并热重载分流阈值、兜底驱动、文档存储驱动、本地缓存上限与防刷限流策略。',
            confirmText: '确认保存策略',
            action: async () => {
              if (await onUpdatePolicy(patch)) {
                setThresholdInput(undefined);
                setCacheLimitInput(undefined);
                setFallbackInput(undefined);
                setDocsStorageInput(undefined);
                setRateMinInput(undefined);
                setRateHourInput(undefined);
                setMaxTTLInput(undefined);
              }
            },
          });
        }}>
          <div className="flex items-center justify-between gap-2">
            <div className="font-semibold text-sm">全局双层分流策略</div>
            <button type="button" className="sh-btn sh-btn-sm" onClick={onAddProvider}><Plus size={13} /> 新增 OSS 驱动</button>
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3 text-xs">
            <label className="flex flex-col gap-1.5">大包阈值 (MB)
              <input className="sh-input font-mono" type="number" min={0} required value={thresholdInput ?? policy.auto_oss_threshold_mb}
                onChange={(e) => setThresholdInput(e.target.value)} />
            </label>
            <label className="flex flex-col gap-1.5">默认大包兜底驱动
              <select className="sh-select" value={fallback} onChange={(e) => setFallbackInput(e.target.value)}>
                <option value="">不启用 OSS 兜底</option>
                {providers.filter((p) => p.type !== 'local' && p.enabled).map((p) => <option key={p.id} value={p.id}>{p.id}</option>)}
              </select>
            </label>
            <label className="flex flex-col gap-1.5">文档与 MCP 存储驱动
              <select className="sh-select" value={docsStorage} onChange={(e) => setDocsStorageInput(e.target.value)}>
                <option value="">跟随应用存储 / 仅本地</option>
                {providers.filter((p) => p.type !== 'local' && p.enabled).map((p) => <option key={p.id} value={p.id}>{p.id}</option>)}
              </select>
            </label>
            <label className="flex flex-col gap-1.5">本地缓存上限 (MB)
              <input className="sh-input font-mono" type="number" min={1} required value={cacheLimitInput ?? policy.local_cache_max_mb}
                onChange={(e) => setCacheLimitInput(e.target.value)} />
            </label>
          </div>
          <div className="border-t pt-2.5 flex flex-col gap-2" style={{ borderColor: 'var(--border)' }}>
            <div className="text-xs font-semibold">CDN 防刷与下载安全限流（0 表示使用默认值）</div>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 text-xs">
              <label className="flex flex-col gap-1.5">单 IP 每分钟上限（默认 20）
                <input className="sh-input font-mono" type="number" min={0} max={10000}
                  value={rateMinInput ?? (policy.download_rate_limit_per_min ?? 0)}
                  onChange={(e) => setRateMinInput(e.target.value)} />
              </label>
              <label className="flex flex-col gap-1.5">单 IP 每小时上限（默认 60）
                <input className="sh-input font-mono" type="number" min={0} max={100000}
                  value={rateHourInput ?? (policy.download_burst_per_hour ?? 0)}
                  onChange={(e) => setRateHourInput(e.target.value)} />
              </label>
              <label className="flex flex-col gap-1.5">全局签名 TTL 上限 (秒)
                <input className="sh-input font-mono" type="number" min={0} max={1800} placeholder="0 = 按驱动设置"
                  value={maxTTLInput ?? (policy.max_sign_ttl_seconds ?? 0)}
                  onChange={(e) => setMaxTTLInput(e.target.value)} />
              </label>
            </div>
          </div>
          <div className="flex items-center justify-between gap-2 text-xs">
            <span style={{ color: 'var(--text-muted)' }}>已用 {formatBytes(cacheBytes)} / {formatBytes(policy.local_cache_max_mb * MiB)}</span>
            <button className="sh-btn sh-btn-primary sh-btn-sm" disabled={busy || !dirty}>保存存储策略</button>
          </div>
        </form>
        <div className="sh-card flex flex-col gap-3">
          <div className="font-semibold text-sm">分流规则预览</div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-xs">
            <label className="flex flex-col gap-1.5">目标应用
              <select className="sh-select" value={simApp?.id ?? ''} disabled={!simApp} onChange={(e) => setSimAppId(e.target.value)}>
                {!simApp && <option value="">暂无应用</option>}
                {apps.map((app) => <option key={app.id} value={app.id}>{app.id}（{app.storage}）</option>)}
              </select>
            </label>
            <label className="flex flex-col gap-1.5">模拟产物大小 (MB)
              <input type="number" className="sh-input font-mono" min={0} value={simSize} onChange={(e) => setSimSize(Number(e.target.value))} />
            </label>
          </div>
          {resolved && <div className="text-xs flex items-center gap-2 flex-wrap"><Pill tone="cyan" mono>{resolved}</Pill>
            {routedToOSS ? `命中大包兜底（阈值 ${threshold} MB）` : '使用应用绑定或默认本地存储'}
          </div>}
        </div>
      </div>
      <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-3.5">
        {providers.map((p) => (
          <div key={p.id} className="sh-card flex flex-col gap-3">
            <div className="flex items-start justify-between gap-2">
              <div><div className="font-semibold text-sm">{p.name}</div><div className="font-mono text-xs">{p.id} · {p.type}</div></div>
              <Pill tone={!p.enabled ? 'muted' : testingId === p.id ? 'amber' : p.probe_error ? 'red' : p.latency_ms === undefined ? 'muted' : 'green'} mono>
                {!p.enabled ? '停用' : testingId === p.id ? '测试中…' : p.probe_error ? '探针失败' : p.latency_ms === undefined ? '未测速' : `${p.latency_ms} ms`}
              </Pill>
            </div>
            <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs">
              <dt>Bucket</dt><dd className="font-mono break-all">{p.bucket || '—'}</dd>
              <dt>服务端点</dt><dd className="font-mono break-all">{p.endpoint || '—'}</dd>
              <dt>加速域名</dt><dd className="font-mono break-all">{p.domain || '—'}</dd>
              {p.type !== 'local' && <>
                <dt>CDN 鉴权</dt><dd className="font-mono break-all">
                  {cdnModeLabel(p.cdn_auth_mode)}
                  {p.cdn_auth_mode && p.cdn_auth_mode !== 'none' && (
                    <span style={{ color: 'var(--text-muted)' }}>
                      {p.cdn_key_hint ? ` · 密钥 ${p.cdn_key_hint}` : p.secret_ref ? ` · .env (${p.secret_ref}_CDN_AUTH_KEY)` : ' · 未配密钥'}
                    </span>
                  )}
                </dd>
              </>}
              <dt>凭证来源</dt><dd className="font-mono break-all">{p.type === 'local' ? '本地' : p.key_id_hint ? `数据库加密 (${p.key_id_hint})` : p.secret_ref ? `.env (${p.secret_ref})` : '未配置'}</dd>
              <dt>签名 TTL</dt><dd className="font-mono">{p.sign_ttl || '—'}</dd>
            </dl>
            {p.probe_error && <p className="text-xs break-words" style={{ color: 'var(--red)' }}>{p.probe_error}</p>}
            <div className="flex items-center gap-2 mt-auto">
              <button className="sh-btn sh-btn-sm flex-1" disabled={!p.enabled || testingId !== null} onClick={() => onTestProvider(p.id)}><Zap size={12} /> 探针测速</button>
              <button className="sh-btn sh-btn-sm" onClick={() => onEditProvider(p)}>编辑</button>
            </div>
          </div>
        ))}
      </div>
      <div className="sh-card">
        <div className="flex items-center justify-between gap-2 mb-3 flex-wrap">
          <div className="font-semibold text-sm">本地磁盘缓存（按最后访问排序）</div>
          <button className="sh-btn sh-btn-danger sh-btn-sm" disabled={busy} onClick={() => setPendingConfirm({
            title: '确认一键清理本地冷缓存？',
            description: '将按 LRU 清理未受保护的本地缓存文件（图标与活跃商店包会自动保留）。',
            confirmText: '确认清理',
            danger: true,
            action: () => onPurgeColdCache(),
          })}><Trash2 size={12} /> 清理冷缓存</button>
        </div>
        {cacheFiles.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>本地缓存为空</p>}
        {cacheFiles.map((file) => <div key={file.key} className="border-b py-2 flex items-center gap-2 flex-wrap text-xs" style={{ borderColor: 'var(--border)' }}>
          <span className="flex-1 font-mono break-all">{file.key}</span><span>{formatBytes(Math.round(file.size_mb * MiB))}</span><span>{file.last_access}</span>
          {file.protected || file.kind === 'icon' ? <Pill>保留</Pill> : <button className="sh-btn sh-btn-sm" disabled={busy} onClick={() => setPendingConfirm({
            title: '确认清理此本地缓存文件？',
            description: `将从本地磁盘删除 ${file.key}，下次下载时会重新从上游拉取缓存。`,
            confirmText: '确认清理',
            danger: true,
            action: () => onRemoveCacheFile(file.key),
          })}>清理</button>}
        </div>)}
      </div>
      <ConfirmDialog
        open={Boolean(pendingConfirm)}
        title={pendingConfirm?.title ?? ''}
        description={pendingConfirm?.description ?? ''}
        confirmText={pendingConfirm?.confirmText}
        danger={pendingConfirm?.danger}
        busy={busy}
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
    </div>
  );
}
