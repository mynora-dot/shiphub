import { ArrowRight, Database, Layers, RefreshCw, Shield } from 'lucide-react';
import { JobStatus, Pill, SyncJobProgressBar } from '../components/ui';
import { formatBytes } from '../lib/utils';
import type { AppItem, DashboardData, NavView, StoragePolicy } from '../types/shiphub';

export function DashboardView({ data, apps, policy, docsProjects, busy, onNavigate, onOpenAddApp, onOpenUpdateSim, onGlobalSync, onRunBackup }: {
  data: DashboardData;
  apps: AppItem[];
  policy?: StoragePolicy;
  docsProjects?: number;
  busy: boolean;
  onNavigate: (v: NavView) => void;
  onOpenAddApp: () => void;
  onOpenUpdateSim: () => void;
  onGlobalSync: () => void;
  onRunBackup: () => void;
}) {
  const ratio = Math.round(data.oss_download_ratio * 100);
  const cacheRate = data.cache_max_bytes ? Math.min(100, data.cache_bytes / data.cache_max_bytes * 100) : 0;
  return (
    <div className="flex flex-col gap-3.5">
      {data.config_error && <p role="alert" className="sh-card text-xs" style={{ color: 'var(--red)' }}>apps.yaml 热重载失败：{data.config_error}</p>}
      {data.github_auth_failed && <p role="alert" className="sh-card text-xs" style={{ color: 'var(--amber)' }}>GitHub 鉴权失败，请查看同步日志。</p>}
      <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-4 gap-3.5">
        <Metric label="托管应用" value={data.app_count} detail={`${apps.filter((a) => a.enabled).length} 启用 · ${apps.filter((a) => a.private).length} 私有仓`} />
        <Metric label="今日下载（UTC）" value={data.today_downloads} detail={`更新检查 ${data.today_update_checks} 次 · OSS 分流 ${ratio}%`} />
        <div className="sh-card">
          <MetricContent label="本地缓存" value={formatBytes(data.cache_bytes)} detail={`上限 ${formatBytes(data.cache_max_bytes)}`} />
          <div role="progressbar" aria-label="缓存用量" aria-valuenow={Math.round(cacheRate)} className="h-1.5 rounded-full overflow-hidden mt-2" style={{ background: 'var(--bg-hover)' }}>
            <div className="h-full rounded-full" style={{ width: `${cacheRate}%`, background: 'var(--cyan)' }} />
          </div>
        </div>
        <Metric label="已索引文档" value={data.doc_count} detail={docsProjects === undefined ? 'FTS5 全文索引' : `${docsProjects} 个配置项目 · FTS5 全文索引`} />
      </div>
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
        <div className="sh-card lg:col-span-7 flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2">
            <div className="font-semibold text-sm">多驱动 OSS 分流</div>
            <button className="sh-btn sh-btn-sm" onClick={() => onNavigate('storage')}>管理存储策略</button>
          </div>
          <div className="flex items-center gap-2 flex-wrap">
            <Pill tone="accent">OSS 驱动 {data.oss_provider_count}</Pill>
            <Pill tone="cyan">今日 OSS 下载占比 {ratio}%</Pill>
          </div>
          {policy && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            大包阈值 {policy.auto_oss_threshold_mb} MB · 兜底驱动 {policy.default_large_storage || '未配置'}
          </p>}
        </div>
        <div className="sh-card lg:col-span-5">
          <div className="font-semibold text-sm mb-3">快捷运维与联调</div>
          <div className="flex flex-col gap-2">
            <button className="sh-btn justify-between w-full py-2.5" onClick={onOpenAddApp}><span className="flex items-center gap-2"><Layers size={14} /> 新增托管应用</span><ArrowRight size={14} /></button>
            <button className="sh-btn w-full py-2.5" onClick={onOpenUpdateSim}><Shield size={14} /> 更新检查与桌面框架适配</button>
            <button className="sh-btn w-full py-2.5" disabled={busy} onClick={onRunBackup}><Database size={14} /> 执行 SQLite 在线加密备份</button>
          </div>
        </div>
      </div>
      <div className="sh-card">
        <div className="flex items-center justify-between gap-2 mb-3 flex-wrap">
          <div className="font-semibold text-sm">最近同步任务</div>
          <div className="flex items-center gap-2">
            <button className="sh-btn sh-btn-sm" disabled={busy} onClick={onGlobalSync}><RefreshCw size={13} /> 全量同步</button>
            <button className="sh-btn sh-btn-sm" onClick={() => onNavigate('system')}>全部日志</button>
          </div>
        </div>
        {data.recent_jobs.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无同步任务</p>}
        {data.recent_jobs.slice(0, 6).map((job) => (
          <div key={job.id} className="flex flex-col border-b last:border-0 py-2 text-xs" style={{ borderColor: 'var(--border)' }}>
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-mono">{job.time}</span><Pill mono>{job.target_id}</Pill><Pill>{job.job_type}</Pill>
              <span className="flex-1 break-all">{job.error_message || job.summary || job.trigger_source}</span><JobStatus status={job.status} />
            </div>
            {job.status === 'running' && <SyncJobProgressBar progress={job.progress} />}
          </div>
        ))}
      </div>
    </div>
  );
}

function MetricContent({ label, value, detail }: { label: string; value: number | string; detail: string }) {
  return <>
    <div className="text-xs" style={{ color: 'var(--text-muted)' }}>{label}</div>
    <div className="text-2xl font-bold font-mono my-1.5">{value.toLocaleString()}</div>
    <div className="text-xs" style={{ color: 'var(--text-muted)' }}>{detail}</div>
  </>;
}

function Metric(props: Parameters<typeof MetricContent>[0]) {
  return <div className="sh-card"><MetricContent {...props} /></div>;
}
