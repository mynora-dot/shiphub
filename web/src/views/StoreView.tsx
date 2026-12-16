import { useEffect, useState } from 'react';
import { BookOpen, GitBranch, RefreshCw, Upload } from 'lucide-react';
import { ItemIcon, Pagination, Pill } from '../components/ui';
import type { AppItem, Page, SharedAssetsRepoConfig, StoreAssetItem, StoreCategory, StoreFilters, StoreScope } from '../types/shiphub';

export function StoreView({
  apps, assets, sharedRepo, filters, busy,
  onFilters, onPage, onSelectAsset, onOpenSharedRepo, onOpenPublishShared, onOpenPublish, onRebuildIndex,
}: {
  apps: AppItem[];
  assets?: Page<StoreAssetItem>;
  sharedRepo?: SharedAssetsRepoConfig;
  filters: StoreFilters;
  busy: boolean;
  onFilters: (filters: StoreFilters) => void;
  onPage: (page: number) => void;
  onSelectAsset: (asset: StoreAssetItem) => void;
  onOpenSharedRepo: () => void;
  onOpenPublishShared: () => void;
  onOpenPublish: () => void;
  onRebuildIndex: () => void;
}) {
  const [draft, setDraft] = useState(filters);
  const items = assets?.items;

  useEffect(() => {
    setDraft(filters);
  }, [filters]);

  return <div className="flex flex-col gap-3.5">
    <div className="sh-card flex flex-col gap-3">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div className="flex items-center gap-2 flex-wrap">
          <strong className="text-sm">资源索引</strong>
          {sharedRepo?.enabled && sharedRepo.repo ? (
            <Pill tone="cyan" mono>共享仓：{sharedRepo.repo}{sharedRepo.branch ? `@${sharedRepo.branch}` : ''}</Pill>
          ) : (
            <Pill tone="muted">共享资源仓未启用</Pill>
          )}
        </div>
        <div className="flex items-center gap-2 flex-wrap">
          <button className="sh-btn sh-btn-sm" onClick={onOpenSharedRepo}><GitBranch size={13} /> 配置共享资源仓</button>
          <button className="sh-btn sh-btn-primary sh-btn-sm" onClick={onOpenPublishShared}><Upload size={13} /> 新增跨应用资源</button>
          <button className="sh-btn sh-btn-sm" onClick={onOpenPublish}><BookOpen size={13} /> GitOps 发布指南</button>
          <button className="sh-btn sh-btn-sm" disabled={busy} onClick={onRebuildIndex}><RefreshCw size={13} /> 重建索引</button>
        </div>
      </div>
      <form className="flex flex-wrap items-end gap-2 text-xs" onSubmit={(event) => {
        event.preventDefault();
        onFilters({ ...draft, app_version: draft.app_version?.trim(), q: draft.q?.trim() });
      }}>
        <label className="flex flex-col gap-1">归属
          <select className="sh-select" value={draft.scope || ''} onChange={(e) => setDraft({ ...draft, scope: e.target.value as StoreScope || undefined })}>
            <option value="">全部资源</option><option value="app_exclusive">应用独有</option><option value="shared">跨应用共享</option>
          </select>
        </label>
        <label className="flex flex-col gap-1">应用
          <select className="sh-select" value={draft.app_id || ''} onChange={(e) => setDraft({ ...draft, app_id: e.target.value || undefined })}>
            <option value="">全部应用</option>{apps.map((app) => <option key={app.id} value={app.id}>{app.name}</option>)}
            <option value="*">共享资源 (*)</option>
          </select>
        </label>
        <label className="flex flex-col gap-1">分类
          <select className="sh-select" value={draft.category || ''} onChange={(e) => setDraft({ ...draft, category: e.target.value as StoreCategory || undefined })}>
            <option value="">全部分类</option><option value="theme">主题</option><option value="font">字体</option>
            <option value="plugin">插件</option><option value="rule">规则</option>
          </select>
        </label>
        <label className="flex flex-col gap-1">兼容版本
          <input className="sh-input w-28 font-mono" placeholder="1.1.0" value={draft.app_version || ''} onChange={(e) => setDraft({ ...draft, app_version: e.target.value })} />
        </label>
        <label className="flex flex-col gap-1">名称或标签
          <input className="sh-input w-40" value={draft.q || ''} maxLength={128} onChange={(e) => setDraft({ ...draft, q: e.target.value })} />
        </label>
        <button className="sh-btn sh-btn-sm">筛选</button>
        <button type="button" className="sh-btn sh-btn-sm" onClick={() => { setDraft({}); onFilters({}); }}>清空筛选</button>
      </form>
    </div>
    {items?.length === 0 && <div className="sh-card text-center py-10 text-xs" style={{ color: 'var(--text-muted)' }}>暂无匹配的资源</div>}
    <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-3.5">
      {items?.map((asset) => <button key={`${asset.app_id}:${asset.category}:${asset.id}`} onClick={() => onSelectAsset(asset)}
        className="sh-card flex flex-col gap-2.5 text-left cursor-pointer hover:border-[var(--accent)]">
        <div className="flex items-start justify-between gap-2">
          <div className="flex items-center gap-2.5">
            <div className="w-10 h-10 rounded-lg flex items-center justify-center" style={{ background: 'var(--bg-hover)' }}>
              <ItemIcon name={asset.icon} url={asset.manifest?.preview.icon_url} size={22} />
            </div>
            <div><div className="font-semibold text-sm">{asset.name}</div><div className="font-mono text-xs">v{asset.version} · {asset.category}</div></div>
          </div>
          <Pill tone={asset.scope === 'shared' ? 'cyan' : 'purple'}>{asset.scope === 'shared' ? '共享' : asset.app_id}</Pill>
        </div>
        {asset.description && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>{asset.description}</p>}
        <div className="flex items-center gap-2 flex-wrap text-xs">
          <Pill>{asset.status}</Pill><Pill mono>{asset.storage_provider} · ↓{asset.download_count}</Pill><span>{asset.size_label}</span>
          {asset.min_app_version && <span>最低 v{asset.min_app_version}</span>}
          {asset.max_app_version && <span>最高 v{asset.max_app_version}</span>}
        </div>
      </button>)}
    </div>
    {assets && <Pagination page={assets.page} total={assets.total} size={assets.page_size} onPage={onPage} />}
  </div>;
}
