import { useCallback, useState } from 'react';
import { apiClient, errorText } from '../api/client';
import { useResource } from '../api/useResource';
import { ConfirmDialog, Pagination, Pill, ResourceNotice } from '../components/ui';
import { formatTime } from '../lib/utils';
import type { AppItem, CrashReportItem, Page, WhitelistEntry } from '../types/shiphub';

export function BetaCrashView({ apps, crashes, whitelist, mock, busy, crashApp, onCrashApp, onCrashPage,
  onSelectCrash, onSimulateCrash, onAddWhitelist, onRemoveWhitelist }: {
  apps: AppItem[];
  crashes?: Page<CrashReportItem>;
  whitelist: WhitelistEntry[];
  mock: boolean;
  busy: boolean;
  crashApp: string;
  onCrashApp: (id: string) => void;
  onCrashPage: (page: number) => void;
  onSelectCrash: (crash: CrashReportItem) => void;
  onSimulateCrash: (app: AppItem) => void;
  onAddWhitelist: (appId: string, deviceId: string, note: string) => Promise<void>;
  onRemoveWhitelist: (entry: WhitelistEntry) => Promise<void>;
}) {
  const [selected, setSelected] = useState('');
  const app = apps.find((item) => item.id === selected) ?? apps[0];
  const displayedCrashes = mock ? crashes?.items.filter((item) => !crashApp || item.app_id === crashApp) : crashes?.items;
  const simulationApp = apps.find((item) => (!crashApp || item.id === crashApp) && item.enabled && (mock || item.modules?.crash_report));
  return <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
    <div className="sh-card lg:col-span-7">
      <div className="flex items-center justify-between gap-2 mb-3 flex-wrap">
        <div><div className="font-semibold text-sm">崩溃与错误日志</div>
          <div className="text-xs mt-0.5" style={{ color: 'var(--text-muted)' }}>保留 30 天 · 单条最多 32 KiB</div>
        </div>
        <div className="flex items-center gap-2 flex-wrap">
          <select aria-label="崩溃日志应用" className="sh-select" value={crashApp} onChange={(e) => onCrashApp(e.target.value)}>
            <option value="">全部应用</option>{apps.map((item) => <option key={item.id} value={item.id}>{item.id}</option>)}
          </select>
          <button className="sh-btn sh-btn-sm" disabled={!simulationApp || busy} title={simulationApp ? `上报到 ${simulationApp.id}` : '没有启用崩溃上报的应用'}
            onClick={() => simulationApp && onSimulateCrash(simulationApp)}>模拟上报崩溃</button>
        </div>
      </div>
      {displayedCrashes?.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无崩溃记录</p>}
      {displayedCrashes?.map((crash) => <div key={crash.id} className="flex items-center gap-2 border-b py-2 text-xs flex-wrap" style={{ borderColor: 'var(--border)' }}>
        <span className="font-mono">{formatTime(crash.created_at)}</span><Pill mono>{crash.app_id} · v{crash.app_version}</Pill>
        <span>{[crash.platform, crash.os_version].filter(Boolean).join(' ')}</span>
        <span className="flex-1 break-all" style={{ color: 'var(--red)' }}>{crash.error_message}</span>
        <button className="sh-btn sh-btn-sm" onClick={() => onSelectCrash(crash)}>堆栈</button>
      </div>)}
      {!mock && crashes && <div className="mt-3"><Pagination page={crashes.page} total={crashes.total} size={crashes.page_size} onPage={onCrashPage} /></div>}
    </div>
    <div className="sh-card lg:col-span-5 flex flex-col gap-3">
      <div className="flex items-center justify-between gap-2">
        <div className="font-semibold text-sm">Beta 设备白名单</div>
        <select aria-label="白名单应用" className="sh-select" value={app?.id ?? ''} disabled={!app} onChange={(e) => setSelected(e.target.value)}>
          {!app && <option value="">暂无应用</option>}{apps.map((item) => <option key={item.id} value={item.id}>{item.id}</option>)}
        </select>
      </div>
      {app && <WhitelistPanel key={app.id} app={app} mock={mock} mockEntries={whitelist} onAdd={onAddWhitelist} onRemove={onRemoveWhitelist} />}
    </div>
  </div>;
}

function WhitelistPanel({ app, mock, mockEntries, onAdd, onRemove }: {
  app: AppItem;
  mock: boolean;
  mockEntries: WhitelistEntry[];
  onAdd: (appId: string, deviceId: string, note: string) => Promise<void>;
  onRemove: (entry: WhitelistEntry) => Promise<void>;
}) {
  const read = useCallback((signal: AbortSignal) => apiClient.whitelist(app.id, signal), [app.id]);
  const resource = useResource(mock ? null : app.id, read);
  const entries = mock ? mockEntries.filter((entry) => entry.app_id === app.id) : resource.data;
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
      if (!mock) resource.reload();
    } catch (error) {
      setError(errorText(error));
    } finally {
      setPending(false);
    }
  }

  return <>
    {!mock && app.beta_mode !== 'whitelist' && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>当前 Beta 策略为公开。可在应用设置中启用白名单策略。</p>}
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
