import { Copy, CheckCircle2, RefreshCw, Database } from 'lucide-react';
import { AccountSecurity } from '../components/AccountSecurity';
import { JobStatus, Pagination, Pill, SyncJobProgressBar } from '../components/ui';
import { formatTime } from '../lib/utils';
import type { AdminProfile, BackupSnapshot, ConfigYAML, JobType, Page, SyncJobItem, WebhookReceipt } from '../types/shiphub';

export function SystemView({ config, profile, onProfileChange, backups, jobs, webhooks, busy, onCopyYaml, onValidateYaml, onSync, onRunBackup, onPage }: {
  config?: ConfigYAML;
  profile?: AdminProfile;
  onProfileChange: (profile: AdminProfile) => void;
  backups: BackupSnapshot[];
  jobs?: Page<SyncJobItem>;
  webhooks: WebhookReceipt[];
  busy: boolean;
  onCopyYaml: (yaml: string) => void;
  onValidateYaml: () => void;
  onSync: (kind: JobType) => void;
  onRunBackup: () => void;
  onPage: (page: number) => void;
}) {
  return (
    <div className="flex flex-col gap-3.5">
      {profile && <AccountSecurity profile={profile} onChange={onProfileChange} />}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-3.5">
        <div className="sh-card flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="font-semibold text-sm">当前生效配置（apps.yaml）</div>
            <div className="flex items-center gap-2">
              <button className="sh-btn sh-btn-sm" onClick={onValidateYaml}><CheckCircle2 size={12} /> 刷新校验结果</button>
              <button className="sh-btn sh-btn-sm" disabled={!config} onClick={() => config && onCopyYaml(config.yaml)}><Copy size={12} /> 复制 YAML</button>
            </div>
          </div>
          {config && <>
            <div><Pill tone={config.valid ? 'green' : 'red'}>{config.valid ? '配置有效' : '热重载失败'}</Pill></div>
            {config.error && <p role="alert" className="text-xs" style={{ color: 'var(--red)' }}>{config.error}</p>}
            <pre className="sh-code max-h-[380px]">{config.yaml}</pre>
          </>}
        </div>
        <div className="flex flex-col gap-3.5">
          <div className="sh-card flex flex-col gap-3">
            <div className="font-semibold text-sm">GitHub Webhook 与手动同步</div>
            <div className="text-xs font-mono" style={{ color: 'var(--text-muted)' }}>POST /api/v1/webhooks/github · X-Hub-Signature-256</div>
            <div className="flex items-center gap-2 flex-wrap">
              <button className="sh-btn sh-btn-sm" disabled={busy} onClick={() => onSync('release')}>同步 Release</button>
              <button className="sh-btn sh-btn-sm" disabled={busy} onClick={() => onSync('docs')}>同步文档</button>
              <button className="sh-btn sh-btn-sm" disabled={busy} onClick={() => onSync('store_assets')}>同步资源</button>
            </div>
          </div>
          <div className="sh-card flex flex-col gap-3">
            <div className="flex items-center justify-between gap-2">
              <div className="font-semibold text-sm">SQLite WAL 在线加密备份</div>
              <button className="sh-btn sh-btn-primary sh-btn-sm" disabled={busy} onClick={onRunBackup}><Database size={12} /> 立即备份</button>
            </div>
            {backups.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无备份记录</p>}
            {backups.map((b) => <div key={b.file_name} className="flex items-center gap-2 flex-wrap border-t pt-2 text-xs" style={{ borderColor: 'var(--border)' }}>
              <span className="font-mono break-all">{b.file_name}</span><Pill>{b.size_label}</Pill><Pill mono>{b.target}</Pill>
              <Pill tone={b.status === 'ok' ? 'green' : 'amber'}>{b.status === 'ok' ? '已加密' : b.status === 'upload_failed' ? '本地已加密，上传失败' : '失败'}</Pill>
              <span>{formatTime(b.created_at)}</span>
            </div>)}
          </div>
        </div>
      </div>
      <div className="sh-card flex flex-col gap-3">
        <div className="flex items-center justify-between gap-2">
          <div className="font-semibold text-sm">同步任务与 Webhook 审计日志</div>
          <button className="sh-btn sh-btn-sm" disabled={busy} onClick={() => onSync('full')}><RefreshCw size={12} /> 手动全量同步</button>
        </div>
        {jobs && <>
          {jobs.items.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无同步任务</p>}
          {jobs.items.map((j) => <div key={j.id} className="border-b py-2 flex flex-col text-xs" style={{ borderColor: 'var(--border)' }}>
            <div className="flex items-center gap-2 flex-wrap">
              <span className="font-mono">#{j.id} · {j.time}</span><Pill mono>{j.target_id}</Pill><Pill>{j.job_type}</Pill>
              <Pill tone="accent">{j.trigger_source}</Pill><span className="flex-1 break-all">{j.error_message || j.summary || '—'}</span><JobStatus status={j.status} />
            </div>
            {j.status === 'running' && <SyncJobProgressBar progress={j.progress} />}
          </div>)}
          <Pagination page={jobs.page} size={jobs.page_size} total={jobs.total} onPage={onPage} />
        </>}
        <div className="pt-2">
          <div className="font-semibold text-xs mb-2">Webhook 投递记录（当前页）</div>
          {webhooks.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无投递记录</p>}
          {webhooks.map((receipt) => <div key={receipt.delivery} className="flex gap-2 flex-wrap text-xs py-1.5">
            <span>{formatTime(receipt.created_at)}</span><Pill mono>{receipt.event}{receipt.action ? `.${receipt.action}` : ''}</Pill>
            <span>{receipt.repository} · {receipt.jobs} 个同步任务</span><span className="font-mono opacity-75">{receipt.delivery}</span>
          </div>)}
        </div>
      </div>
    </div>
  );
}
