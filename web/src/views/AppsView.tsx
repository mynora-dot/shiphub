import { useState } from 'react';
import { Lock, Globe, Plus, Search, Wrench, RefreshCw, ExternalLink } from 'lucide-react';
import { ItemIcon, Pill } from '../components/ui';
import type { AppItem, StorageProviderItem } from '../types/shiphub';

interface AppsViewProps {
  apps: AppItem[];
  providers: StorageProviderItem[];
  busy: boolean;
  onSyncApp: (appId: string) => void;
  onAddApp: () => void;
  onEditApp: (app: AppItem) => void;
  onOpenReleases: (app: AppItem) => void;
  onOpenUpdateSim: () => void;
  onOpenParserTest: () => void;
}

export function AppsView({
  apps,
  providers,
  busy,
  onSyncApp,
  onAddApp,
  onEditApp,
  onOpenReleases,
  onOpenUpdateSim,
  onOpenParserTest,
}: AppsViewProps) {
  const [query, setQuery] = useState('');
  const [storageFilter, setStorageFilter] = useState('all');

  const filtered = apps.filter((a) => {
    if (storageFilter !== 'all' && a.storage !== storageFilter) return false;
    if (query && !`${a.id} ${a.name} ${a.repo}`.toLowerCase().includes(query.toLowerCase())) return false;
    return true;
  });

  return (
    <div className="flex flex-col gap-3.5">
      <div className="flex items-center justify-between flex-wrap gap-2">
        <div className="flex items-center gap-2 flex-wrap">
          <div className="relative">
            <Search size={13} className="absolute left-2.5 top-2.5 opacity-50" />
            <input
              aria-label="搜索应用"
              className="sh-input pl-7 w-56"
              placeholder="搜索 app_id / 名称 / 仓库..."
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
          <select aria-label="按存储驱动筛选" className="sh-select" value={storageFilter} onChange={(e) => setStorageFilter(e.target.value)}>
            <option value="all">全部存储驱动</option>
            {providers.map((p) => (
              <option key={p.id} value={p.id}>
                {p.id}
              </option>
            ))}
          </select>
        </div>

        <div className="flex items-center gap-2 flex-wrap">
          <button className="sh-btn sh-btn-sm" onClick={onOpenParserTest}>
            <Wrench size={13} /> 文件名解析测试
          </button>
          <button className="sh-btn sh-btn-sm" onClick={onOpenUpdateSim}>
            🔍 更新接口 &amp; 框架适配联调
          </button>
          <button className="sh-btn sh-btn-primary sh-btn-sm" onClick={onAddApp}>
            <Plus size={13} /> 新增托管应用
          </button>
        </div>
      </div>

      {filtered.length === 0 && <div className="sh-card text-xs" style={{ color: 'var(--text-muted)' }}>
        {apps.length === 0 ? '暂无托管应用，可以新增一个应用。' : '没有匹配的应用。'}
      </div>}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-3.5">
        {filtered.map((app) => (
          <div
            key={app.id}
            className="sh-card flex flex-col gap-3 transition-colors"
            style={{ opacity: app.enabled ? 1 : 0.6, borderStyle: app.enabled ? 'solid' : 'dashed' }}
          >
            <div className="flex items-start justify-between gap-2">
              <div className="flex items-center gap-3">
                <div
                  className="w-10 h-10 rounded-lg flex items-center justify-center border shrink-0"
                  style={{ background: `${app.color}22`, borderColor: `${app.color}44`, color: app.color }}
                >
                  <ItemIcon name={app.icon} url={app.icon_url} size={22} />
                </div>
                <div>
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <strong className="text-[14.5px]">{app.name}</strong>
                    <Pill tone={app.private ? 'amber' : 'green'}>
                      {app.private ? (
                        <>
                          <Lock size={10} /> 私有
                        </>
                      ) : (
                        <>
                          <Globe size={10} /> 公有
                        </>
                      )}
                    </Pill>
                    {!app.enabled && <Pill tone="red">已停用</Pill>}
                  </div>
                  <div className="font-mono text-xs mt-0.5" style={{ color: 'var(--text-muted)' }}>
                    {app.id} · {app.repo}
                  </div>
                </div>
              </div>
              <Pill tone="cyan" mono>
                {app.storage}
              </Pill>
            </div>

            <div className="flex items-center gap-1.5 flex-wrap">
              {app.platforms.map((p) => (
                <Pill key={p} mono>
                  {p}
                </Pill>
              ))}
              {app.updater_adapters.electron && (
                <Pill tone="accent" mono>
                  electron
                </Pill>
              )}
              {app.updater_adapters.tauri && (
                <Pill tone="accent" mono>
                  tauri
                </Pill>
              )}
              {app.updater_adapters.sparkle && (
                <Pill tone="accent" mono>
                  sparkle
                </Pill>
              )}
              {(app.modules?.store ?? !!app.assets_repo) && <Pill tone="purple">商店已启用</Pill>}
              {app.force_update && <Pill tone="red">强制更新</Pill>}
            </div>

            <div
              className="flex items-center justify-between flex-wrap gap-2 pt-2.5 border-t text-xs"
              style={{ borderColor: 'var(--border)' }}
            >
              <div style={{ color: 'var(--text-muted)' }}>
                最新稳定版 <strong className="font-mono" style={{ color: 'var(--text)' }}>{app.latest_version ? `v${app.latest_version}` : '—'}</strong>
                {app.latest_beta && <> · Beta <span className="font-mono">v{app.latest_beta}</span></>}
                {Object.keys(app.min_supported_version).length > 0 && <div className="mt-1">
                  最低兼容 {Object.entries(app.min_supported_version).map(([platform, version]) => `${platform} ${version}`).join(' · ')}
                </div>}
              </div>
              <div className="flex items-center gap-1.5 flex-wrap">
                {app.enabled && app.modules?.updates && (
                  <a href={`/download/${encodeURIComponent(app.id)}`} target="_blank" rel="noreferrer" className="sh-btn sh-btn-sm">
                    <ExternalLink size={12} /> 下载页
                  </a>
                )}
                <button className="sh-btn sh-btn-sm" disabled={busy || !app.enabled} onClick={() => onSyncApp(app.id)}>
                  <RefreshCw size={12} /> 同步
                </button>
                <button className="sh-btn sh-btn-sm" onClick={() => onEditApp(app)}>
                  编辑
                </button>
                <button className="sh-btn sh-btn-primary sh-btn-sm" onClick={() => onOpenReleases(app)}>
                  版本与策略
                </button>
              </div>
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}
