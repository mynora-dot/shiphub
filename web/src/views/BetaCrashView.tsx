import { useCallback, useState } from 'react';
import { apiClient, errorText } from '../api/client';
import { useResource } from '../api/useResource';
import { ConfirmDialog, Pagination, Pill, ResourceNotice } from '../components/ui';
import { formatTime } from '../lib/utils';
import type { AppItem, CrashGroupItem, CrashReportItem, Page, WhitelistEntry } from '../types/shiphub';

const GROUP_STATUS_LABELS: Record<CrashGroupItem['status'], { label: string; tone: 'red' | 'green' | 'muted' }> = {
  open: { label: '待处理', tone: 'red' },
  resolved: { label: '已修复', tone: 'green' },
  ignored: { label: '已忽略', tone: 'muted' },
};

export function BetaCrashView({ apps, crashes, busy, crashApp, onCrashApp, onCrashPage,
  onSelectCrash, onSimulateCrash, onAddWhitelist, onRemoveWhitelist, onNotify }: {
  apps: AppItem[];
  crashes?: Page<CrashReportItem>;
  busy: boolean;
  crashApp: string;
  onCrashApp: (id: string) => void;
  onCrashPage: (page: number) => void;
  onSelectCrash: (crash: CrashReportItem) => void;
  onSimulateCrash: (app: AppItem) => void;
  onAddWhitelist: (appId: string, deviceId: string, note: string) => Promise<void>;
  onRemoveWhitelist: (entry: WhitelistEntry) => Promise<void>;
  onNotify: (message: string, error?: boolean) => void;
}) {
  const [selected, setSelected] = useState('');
  const [tab, setTab] = useState<'groups' | 'raw'>('groups');
  const [statusFilter, setStatusFilter] = useState('');
  const app = apps.find((item) => item.id === selected) ?? apps[0];
  const displayedCrashes = crashes?.items;
  const simulationApp = apps.find((item) => (!crashApp || item.id === crashApp) && item.enabled && item.modules?.crash_report);

  const loadGroups = useCallback((signal: AbortSignal) => apiClient.crashGroups(crashApp, statusFilter, signal), [crashApp, statusFilter]);
  const groupsResource = useResource(tab === 'groups' ? JSON.stringify([crashApp, statusFilter]) : null, loadGroups);

  async function setStatus(group: CrashGroupItem, next: CrashGroupItem['status']) {
    try {
      await apiClient.updateCrashGroupStatus(group.fingerprint, group.app_id, next);
      groupsResource.reload();
      onNotify(`已标记为「${GROUP_STATUS_LABELS[next].label}」`);
    } catch (e) {
      onNotify(errorText(e), true);
    }
  }

  return <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
    <div className="sh-card lg:col-span-7 flex flex-col gap-3">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div><div className="font-semibold text-sm">崩溃与错误日志</div>
          <div className="text-xs mt-0.5" style={{ color: 'var(--text-muted)' }}>按错误指纹聚合 · 保留 30 天 · 单条最多 32 KiB</div>
        </div>
        <div className="flex items-center gap-2 flex-wrap">
          <div className="flex items-center gap-1">
            <button className={`sh-btn sh-btn-sm ${tab === 'groups' ? 'sh-btn-primary' : ''}`} onClick={() => setTab('groups')}>错误聚合</button>
            <button className={`sh-btn sh-btn-sm ${tab === 'raw' ? 'sh-btn-primary' : ''}`} onClick={() => setTab('raw')}>原始流水</button>
          </div>
          <select aria-label="崩溃日志应用" className="sh-select" value={crashApp} onChange={(e) => onCrashApp(e.target.value)}>
            <option value="">全部应用</option>{apps.map((item) => <option key={item.id} value={item.id}>{item.id}</option>)}
          </select>
          {tab === 'groups' && (
            <select aria-label="状态筛选" className="sh-select" value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)}>
              <option value="">全部状态</option>
              <option value="open">待处理</option>
              <option value="resolved">已修复</option>
              <option value="ignored">已忽略</option>
            </select>
          )}
          <button className="sh-btn sh-btn-sm" disabled={!simulationApp || busy} title={simulationApp ? `上报到 ${simulationApp.id}` : '没有启用崩溃上报的应用'}
            onClick={() => simulationApp && onSimulateCrash(simulationApp)}>测试上报</button>
        </div>
      </div>

      {tab === 'groups' ? (
        <div className="flex flex-col gap-2">
          <ResourceNotice loading={groupsResource.loading && !groupsResource.data} error={groupsResource.error} retry={groupsResource.reload} />
          {groupsResource.data?.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无匹配崩溃分组</p>}
          {groupsResource.data?.map((g) => {
            const st = GROUP_STATUS_LABELS[g.status];
            return (
              <div key={g.fingerprint} className="rounded-lg border p-3 flex flex-col gap-2 text-xs" style={{ borderColor: 'var(--border)' }}>
                <div className="flex items-center gap-2 flex-wrap">
                  <Pill tone={st.tone}>{st.label}</Pill>
                  <Pill tone="amber" mono>×{g.count}</Pill>
                  <Pill mono>{g.app_id} · v{g.app_version}</Pill>
                  <Pill mono>{g.platform}</Pill>
                  <span className="ml-auto" style={{ color: 'var(--text-muted)' }}>最近 {formatTime(g.last_seen)}</span>
                </div>
                <div className="break-all font-medium" style={{ color: 'var(--red)' }}>{g.error_message}</div>
                <div className="flex items-center gap-1.5 flex-wrap pt-1 border-t" style={{ borderColor: 'var(--border)' }}>
                  <span style={{ color: 'var(--text-muted)' }} className="flex-1">首次 {formatTime(g.first_seen)}</span>
                  <button className="sh-btn sh-btn-sm" onClick={() => onSelectCrash({
                    id: 0, app_id: g.app_id, app_version: g.app_version, platform: g.platform, os_version: '',
                    error_message: g.error_message, stack_trace: g.sample_stack, created_at: g.last_seen,
                  })}>查看堆栈</button>
                  {g.status !== 'resolved' && <button className="sh-btn sh-btn-sm" onClick={() => void setStatus(g, 'resolved')}>标记已修复</button>}
                  {g.status !== 'ignored' && <button className="sh-btn sh-btn-sm" onClick={() => void setStatus(g, 'ignored')}>忽略</button>}
                  {g.status !== 'open' && <button className="sh-btn sh-btn-sm" onClick={() => void setStatus(g, 'open')}>重新打开</button>}
                </div>
              </div>
            );
          })}
        </div>
      ) : (
        <div>
          {displayedCrashes?.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无崩溃记录</p>}
          {displayedCrashes?.map((crash) => <div key={crash.id} className="flex items-center gap-2 border-b py-2 text-xs flex-wrap" style={{ borderColor: 'var(--border)' }}>
            <span className="font-mono">{formatTime(crash.created_at)}</span><Pill mono>{crash.app_id} · v{crash.app_version}</Pill>
            <span>{[crash.platform, crash.os_version].filter(Boolean).join(' ')}</span>
            <span className="flex-1 break-all" style={{ color: 'var(--red)' }}>{crash.error_message}</span>
            <button className="sh-btn sh-btn-sm" onClick={() => onSelectCrash(crash)}>堆栈</button>
          </div>)}
          {crashes && <div className="mt-3"><Pagination page={crashes.page} total={crashes.total} size={crashes.page_size} onPage={onCrashPage} /></div>}
        </div>
      )}
    </div>
    <div className="sh-card lg:col-span-5 flex flex-col gap-3">
      <div className="flex items-center justify-between gap-2">
        <div className="font-semibold text-sm">Beta 设备白名单</div>
        <select aria-label="白名单应用" className="sh-select" value={app?.id ?? ''} disabled={!app} onChange={(e) => setSelected(e.target.value)}>
          {!app && <option value="">暂无应用</option>}{apps.map((item) => <option key={item.id} value={item.id}>{item.id}</option>)}
        </select>
      </div>
      {app && <WhitelistPanel key={app.id} app={app} onAdd={onAddWhitelist} onRemove={onRemoveWhitelist} />}
    </div>
  </div>;
}

function WhitelistPanel({ app, onAdd, onRemove }: {
  app: AppItem;
  onAdd: (appId: string, deviceId: string, note: string) => Promise<void>;
  onRemove: (entry: WhitelistEntry) => Promise<void>;
}) {
  const read = useCallback((signal: AbortSignal) => apiClient.whitelist(app.id, signal), [app.id]);
  const resource = useResource(app.id, read);
  const entries = resource.data;
  const [device, setDevice] = useState('');
  const [note, setNote] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const [confirmRemove, setConfirmRemove] = useState<WhitelistEntry | null>(null);

  async function change(write: () => Promise<void>) {
    setError('');
    setPending(true);
    try {
      await write();
      resource.reload();
    } catch (error) {
      setError(errorText(error));
    } finally {
      setPending(false);
    }
  }

  return <>
    {app.beta_mode !== 'whitelist' && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>当前 Beta 策略为公开。可在应用设置中启用白名单策略。</p>}
    <ResourceNotice loading={resource.loading && !entries} error={resource.error} retry={resource.reload} />
    <ResourceNotice error={error} />
    <form className="flex items-end gap-1.5 flex-wrap" onSubmit={(event) => {
      event.preventDefault();
      if (!device.trim()) return;
      void change(async () => { await onAdd(app.id, device.trim(), note.trim()); setDevice(''); setNote(''); });
    }}>
      <label className="flex flex-col gap-1 text-xs flex-1">设备 ID
        <input className="sh-input font-mono" required maxLength={256} value={device} onChange={(e) => setDevice(e.target.value)} />
      </label>
      <label className="flex flex-col gap-1 text-xs flex-1">备注
        <input className="sh-input" maxLength={256} value={note} onChange={(e) => setNote(e.target.value)} />
      </label>
      <button className="sh-btn sh-btn-primary sh-btn-sm" disabled={pending || !device.trim()}>添加</button>
    </form>
    {entries?.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>尚未添加设备</p>}
    {entries?.map((entry) => <div key={entry.device_id} className="flex items-center gap-2 border-b py-2 text-xs" style={{ borderColor: 'var(--border)' }}>
      <span className="font-mono break-all">{entry.device_id}</span><span className="flex-1 break-all">{entry.note}</span>
      <button className="sh-btn sh-btn-sm" disabled={pending} onClick={() => setConfirmRemove(entry)}>移除</button>
    </div>)}
    <ConfirmDialog
      open={Boolean(confirmRemove)}
      title={`确认将设备「${confirmRemove?.device_id ?? ''}」移出白名单？`}
      description="移出后该设备在白名单 Beta 模式下将不再收到测试版更新。"
      confirmText="确认移除"
      danger
      busy={pending}
      onCancel={() => setConfirmRemove(null)}
      onConfirm={() => {
        if (!confirmRemove) return;
        const target = confirmRemove;
        void change(async () => {
          await onRemove(target);
          setConfirmRemove(null);
        });
      }}
    />
  </>;
}
