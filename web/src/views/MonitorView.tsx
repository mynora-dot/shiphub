import { useState } from 'react';
import {
  Activity, ArrowUpCircle, Bell, ExternalLink, Lock, Plus, RefreshCw, ShieldAlert, Trash2, Zap,
} from 'lucide-react';
import { apiClient, errorText } from '../api/client';
import { Pill } from '../components/ui';
import { formatBytes, formatTime } from '../lib/utils';
import type {
  AlertChannel, AlertEvent, AlertKind, BlacklistEntry, SystemMonitor, VersionCheckResult,
} from '../types/shiphub';

const ALERT_KINDS: { value: AlertKind; label: string }[] = [
  { value: 'feishu', label: '飞书机器人' },
  { value: 'dingtalk', label: '钉钉机器人' },
  { value: 'wecom', label: '企业微信机器人' },
  { value: 'bark', label: 'Bark (iOS)' },
  { value: 'webhook', label: '通用 Webhook' },
];

const ALERT_EVENTS: { value: AlertEvent; label: string }[] = [
  { value: 'sync_failed', label: '同步失败' },
  { value: 'ssl_expiring', label: 'SSL 证书即将过期' },
  { value: 'cdn_probe_failed', label: 'CDN/OSS 探活失败' },
  { value: 'rate_limit', label: '防刷限流触发' },
];

function formatUptime(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  const days = Math.floor(s / 86400);
  const hours = Math.floor((s % 86400) / 3600);
  const mins = Math.floor((s % 3600) / 60);
  if (days > 0) return `${days} 天 ${hours} 小时`;
  if (hours > 0) return `${hours} 小时 ${mins} 分钟`;
  return `${mins} 分钟 ${s % 60} 秒`;
}

function TrendChart({ trends }: { trends: SystemMonitor['trends'] }) {
  if (!trends.length) return <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无趋势数据</p>;
  const width = 620;
  const height = 170;
  const padX = 28;
  const padY = 18;
  const maxVal = Math.max(1, ...trends.flatMap((t) => [t.downloads, t.updates, t.oss_downloads]));
  const stepX = trends.length > 1 ? (width - padX * 2) / (trends.length - 1) : 0;
  const pt = (idx: number, val: number) => {
    const x = padX + idx * stepX;
    const y = height - padY - (val / maxVal) * (height - padY * 2);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  };
  const dlLine = trends.map((t, i) => pt(i, t.downloads)).join(' ');
  const ossLine = trends.map((t, i) => pt(i, t.oss_downloads)).join(' ');
  const updLine = trends.map((t, i) => pt(i, t.updates)).join(' ');
  const totalDL = trends.reduce((s, t) => s + t.downloads, 0);
  const totalOSS = trends.reduce((s, t) => s + t.oss_downloads, 0);
  const totalUpd = trends.reduce((s, t) => s + t.updates, 0);

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-3 flex-wrap text-xs">
        <span className="inline-flex items-center gap-1.5"><span className="w-2.5 h-2.5 rounded-full inline-block" style={{ background: '#6366f1' }} /> 总下载 <strong>{totalDL}</strong></span>
        <span className="inline-flex items-center gap-1.5"><span className="w-2.5 h-2.5 rounded-full inline-block" style={{ background: '#06b6d4' }} /> OSS/CDN 分流 <strong>{totalOSS}</strong></span>
        <span className="inline-flex items-center gap-1.5"><span className="w-2.5 h-2.5 rounded-full inline-block" style={{ background: '#10b981' }} /> 更新检查 <strong>{totalUpd}</strong></span>
      </div>
      <svg viewBox={`0 0 ${width} ${height}`} className="w-full h-44 overflow-visible">
        {[0, 0.5, 1].map((r) => {
          const y = height - padY - r * (height - padY * 2);
          return <g key={r}>
            <line x1={padX} y1={y} x2={width - padX} y2={y} stroke="var(--border)" strokeDasharray="3 3" />
            <text x={2} y={y + 4} fontSize="10" fill="var(--text-muted)">{Math.round(maxVal * r)}</text>
          </g>;
        })}
        <polyline fill="none" stroke="#10b981" strokeWidth="2" points={updLine} />
        <polyline fill="none" stroke="#6366f1" strokeWidth="2.2" points={dlLine} />
        <polyline fill="none" stroke="#06b6d4" strokeWidth="2" strokeDasharray="4 2" points={ossLine} />
        <text x={padX} y={height - 2} fontSize="10" fill="var(--text-muted)">{trends[0]?.day.slice(5)}</text>
        <text x={width - padX} y={height - 2} textAnchor="end" fontSize="10" fill="var(--text-muted)">{trends[trends.length - 1]?.day.slice(5)}</text>
      </svg>
    </div>
  );
}

export function MonitorView({
  monitor, days, onDaysChange, versionInfo, checkingVersion,
  alerts, blacklist, onRefreshMonitor, onCheckVersion, onReloadAlerts, onReloadBlacklist, onNotify,
}: {
  monitor?: SystemMonitor;
  days: 7 | 30;
  onDaysChange: (d: 7 | 30) => void;
  versionInfo?: VersionCheckResult;
  checkingVersion: boolean;
  alerts: AlertChannel[];
  blacklist: BlacklistEntry[];
  onRefreshMonitor: () => void;
  onCheckVersion: () => void;
  onReloadAlerts: () => void;
  onReloadBlacklist: () => void;
  onNotify: (message: string, error?: boolean) => void;
}) {
  const [probingAll, setProbingAll] = useState(false);
  const [checkingSSL, setCheckingSSL] = useState(false);

  // IP Blacklist form
  const [banIP, setBanIP] = useState('');
  const [banReason, setBanReason] = useState('');
  const [banHours, setBanHours] = useState('24');

  // Alert Channel form
  const [chName, setChName] = useState('');
  const [chKind, setChKind] = useState<AlertKind>('feishu');
  const [chURL, setChURL] = useState('');
  const [chEvents, setChEvents] = useState<AlertEvent[]>(['sync_failed', 'ssl_expiring', 'cdn_probe_failed', 'rate_limit']);
  const [busyAlert, setBusyAlert] = useState(false);

  const cacheRate = monitor && monitor.cache.max_bytes > 0
    ? Math.min(100, (monitor.cache.bytes / monitor.cache.max_bytes) * 100)
    : 0;

  async function runSSLCheck() {
    setCheckingSSL(true);
    try {
      await apiClient.sslCheck();
      onRefreshMonitor();
      onNotify('SSL 证书状态已刷新');
    } catch (e) {
      onNotify(errorText(e), true);
    } finally {
      setCheckingSSL(false);
    }
  }

  async function runProbeAll() {
    setProbingAll(true);
    try {
      const res = await apiClient.probeAll();
      onRefreshMonitor();
      const failed = res.filter((r) => !r.ok).length;
      onNotify(failed ? `探活完成，${failed} 个驱动异常` : `全部 ${res.length} 个远程驱动探活通过`, failed > 0);
    } catch (e) {
      onNotify(errorText(e), true);
    } finally {
      setProbingAll(false);
    }
  }

  async function blockAddress(ip: string, reason: string, ttlHours: number) {
    try {
      await apiClient.blockIP({ ip, reason, ttl_hours: ttlHours });
      onReloadBlacklist();
      onRefreshMonitor();
      onNotify(`已封禁 IP ${ip}`);
    } catch (e) {
      onNotify(errorText(e), true);
    }
  }

  async function unblockAddress(ip: string) {
    try {
      await apiClient.unblockIP(ip);
      onReloadBlacklist();
      onRefreshMonitor();
      onNotify(`已解封 IP ${ip}`);
    } catch (e) {
      onNotify(errorText(e), true);
    }
  }

  async function addAlertChannel(event: React.FormEvent) {
    event.preventDefault();
    if (!chName.trim() || !chURL.trim()) return;
    setBusyAlert(true);
    try {
      await apiClient.createAlertChannel({
        name: chName.trim(), kind: chKind, webhook_url: chURL.trim(), events: chEvents, enabled: true,
      });
      setChName('');
      setChURL('');
      onReloadAlerts();
      onNotify('已添加告警通知渠道');
    } catch (e) {
      onNotify(errorText(e), true);
    } finally {
      setBusyAlert(false);
    }
  }

  function toggleEvent(ev: AlertEvent) {
    setChEvents((prev) => prev.includes(ev) ? prev.filter((x) => x !== ev) : [...prev, ev]);
  }

  return (
    <div className="flex flex-col gap-3.5">
      {/* Row 1: Runtime Health & Version Check */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
        <div className="sh-card lg:col-span-8 flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="font-semibold text-sm flex items-center gap-1.5"><Activity size={15} /> 运行监控与健康状态</div>
            <div className="flex items-center gap-2">
              {monitor && <span className="text-xs" style={{ color: 'var(--text-muted)' }}>更新于 {formatTime(monitor.checked_at)}</span>}
              <button className="sh-btn sh-btn-sm" onClick={onRefreshMonitor}><RefreshCw size={12} /> 刷新</button>
            </div>
          </div>
          {monitor ? <>
            <div className="grid grid-cols-2 sm:grid-cols-4 gap-2.5 text-xs">
              <div className="rounded-lg border p-2.5" style={{ borderColor: 'var(--border)' }}>
                <div style={{ color: 'var(--text-muted)' }}>运行时长</div>
                <div className="font-mono font-semibold mt-1">{formatUptime(monitor.version.uptime_seconds)}</div>
                <div className="font-mono text-[11px] mt-0.5" style={{ color: 'var(--text-muted)' }}>{monitor.version.os}/{monitor.version.arch}</div>
              </div>
              <div className="rounded-lg border p-2.5" style={{ borderColor: 'var(--border)' }}>
                <div style={{ color: 'var(--text-muted)' }}>Go 内存 / 协程</div>
                <div className="font-mono font-semibold mt-1">{formatBytes(monitor.runtime.mem_alloc_bytes)} · {monitor.runtime.goroutines}</div>
                <div className="font-mono text-[11px] mt-0.5" style={{ color: 'var(--text-muted)' }}>Sys {formatBytes(monitor.runtime.mem_sys_bytes)} · GC {monitor.runtime.num_gc}</div>
              </div>
              <div className="rounded-lg border p-2.5" style={{ borderColor: 'var(--border)' }}>
                <div style={{ color: 'var(--text-muted)' }}>SQLite 数据库</div>
                <div className="flex items-center gap-1.5 mt-1">
                  <Pill tone={monitor.database.status === 'ok' ? 'green' : 'red'}>{monitor.database.status === 'ok' ? '健康' : '异常'}</Pill>
                  <span className="font-mono">{monitor.database.latency_ms} ms</span>
                </div>
                <div className="font-mono text-[11px] mt-0.5" style={{ color: 'var(--text-muted)' }}>DB {formatBytes(monitor.database.size_bytes)} · WAL {formatBytes(monitor.database.wal_size_bytes)}</div>
              </div>
              <div className="rounded-lg border p-2.5" style={{ borderColor: 'var(--border)' }}>
                <div style={{ color: 'var(--text-muted)' }}>24h 同步 / 限流拦截</div>
                <div className="font-mono font-semibold mt-1">成功 {monitor.sync.success_24h} · 失败 {monitor.sync.failed_24h}</div>
                <div className="font-mono text-[11px] mt-0.5" style={{ color: monitor.security.rate_limited_24h > 0 ? 'var(--amber)' : 'var(--text-muted)' }}>
                  429 拦截 {monitor.security.rate_limited_24h} · 黑名单 {monitor.security.blacklist_count}
                </div>
              </div>
            </div>
            <div className="flex flex-col gap-1.5 text-xs">
              <div className="flex items-center justify-between">
                <span style={{ color: 'var(--text-muted)' }}>本地缓存占用</span>
                <span className="font-mono">{formatBytes(monitor.cache.bytes)} / {formatBytes(monitor.cache.max_bytes)} ({Math.round(cacheRate)}%)</span>
              </div>
              <div className="h-1.5 rounded-full overflow-hidden" style={{ background: 'var(--bg-hover)' }}>
                <div className="h-full rounded-full" style={{ width: `${cacheRate}%`, background: cacheRate > 85 ? 'var(--amber)' : 'var(--cyan)' }} />
              </div>
            </div>
          </> : <p className="text-xs" style={{ color: 'var(--text-muted)' }}>正在加载运行监控指标…</p>}
        </div>

        <div className="sh-card lg:col-span-4 flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2">
            <div className="font-semibold text-sm flex items-center gap-1.5"><ArrowUpCircle size={15} /> 版本检查</div>
            <button className="sh-btn sh-btn-sm" disabled={checkingVersion} onClick={onCheckVersion}>
              <RefreshCw size={12} className={checkingVersion ? 'animate-spin' : ''} /> {checkingVersion ? '检查中…' : '检查更新'}
            </button>
          </div>
          <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-xs">
            <dt style={{ color: 'var(--text-muted)' }}>当前版本</dt>
            <dd className="font-mono">
              <strong>{monitor?.version.current ?? versionInfo?.current_version ?? '—'}</strong>
              {monitor?.version.commit && <span className="ml-1.5" style={{ color: 'var(--text-muted)' }}>({monitor.version.commit.slice(0, 7)})</span>}
            </dd>
            <dt style={{ color: 'var(--text-muted)' }}>最新版本</dt>
            <dd className="font-mono flex items-center gap-1.5 flex-wrap">
              <span>{versionInfo?.latest_version || '—'}</span>
              {versionInfo && !versionInfo.error && (versionInfo.has_update ? <Pill tone="amber">有新版本</Pill> : <Pill tone="green">已是最新</Pill>)}
            </dd>
            <dt style={{ color: 'var(--text-muted)' }}>Go 版本</dt>
            <dd className="font-mono">{monitor?.version.go_version ?? '—'}</dd>
            {monitor?.version.build_time && <>
              <dt style={{ color: 'var(--text-muted)' }}>构建时间</dt>
              <dd className="font-mono">{formatTime(monitor.version.build_time)}</dd>
            </>}
          </dl>
          {versionInfo?.error && <p className="text-xs" style={{ color: 'var(--amber)' }}>{versionInfo.error}</p>}
          {versionInfo?.release_url && (
            <a href={versionInfo.release_url} target="_blank" rel="noreferrer" className="sh-btn sh-btn-sm self-start inline-flex items-center gap-1.5 mt-auto">
              <ExternalLink size={12} /> 查看 GitHub 版本页
            </a>
          )}
        </div>
      </div>

      {/* Row 2: 7/30-day Trends & Top Downloaded Assets */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
        <div className="sh-card lg:col-span-7 flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2">
            <div className="font-semibold text-sm">下载与更新趋势</div>
            <div className="flex items-center gap-1">
              <button className={`sh-btn sh-btn-sm ${days === 7 ? 'sh-btn-primary' : ''}`} onClick={() => onDaysChange(7)}>近 7 天</button>
              <button className={`sh-btn sh-btn-sm ${days === 30 ? 'sh-btn-primary' : ''}`} onClick={() => onDaysChange(30)}>近 30 天</button>
            </div>
          </div>
          <TrendChart trends={monitor?.trends ?? []} />
        </div>
        <div className="sh-card lg:col-span-5 flex flex-col gap-2.5">
          <div className="font-semibold text-sm">热门下载产物 Top 10</div>
          {(monitor?.top_assets.length ?? 0) === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无下载记录</p>}
          {monitor?.top_assets.map((a, idx) => (
            <div key={`${a.app_id}:${a.file_name}:${idx}`} className="flex items-center gap-2 text-xs border-b last:border-0 py-1.5" style={{ borderColor: 'var(--border)' }}>
              <Pill mono>{a.app_id}</Pill>
              <span className="font-mono flex-1 truncate" title={a.file_name}>{a.file_name}</span>
              <Pill tone="cyan" mono>{a.storage_provider}</Pill>
              <strong className="font-mono">↓{a.download_count}</strong>
            </div>
          ))}
        </div>
      </div>

      {/* Row 3: SSL Cert Monitor & Periodic CDN/OSS Probe History */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
        <div className="sh-card lg:col-span-6 flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2">
            <div className="font-semibold text-sm flex items-center gap-1.5"><Lock size={14} /> SSL 证书到期监控</div>
            <button className="sh-btn sh-btn-sm" disabled={checkingSSL} onClick={() => void runSSLCheck()}>
              <RefreshCw size={12} className={checkingSSL ? 'animate-spin' : ''} /> 立即检测
            </button>
          </div>
          {(monitor?.ssl.length ?? 0) === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无 HTTPS 域名（配置 HTTPS 主站或 CDN 加速域名后自动监控）</p>}
          {monitor?.ssl.map((item) => (
            <div key={item.host} className="flex items-center justify-between gap-2 border-b last:border-0 py-2 text-xs flex-wrap" style={{ borderColor: 'var(--border)' }}>
              <div className="min-w-0">
                <div className="font-mono font-semibold break-all">{item.host}</div>
                <div style={{ color: 'var(--text-muted)' }}>
                  {item.source}{item.issuer ? ` · ${item.issuer}` : ''}{item.not_after ? ` · 到期 ${formatTime(item.not_after)}` : ''}
                </div>
                {item.error && <div style={{ color: 'var(--red)' }}>{item.error}</div>}
              </div>
              <Pill tone={item.status === 'ok' ? 'green' : item.status === 'warning' ? 'amber' : 'red'} mono>
                {item.status === 'error' ? '检测失败' : item.status === 'expired' ? '已过期' : `剩余 ${item.days_left} 天`}
              </Pill>
            </div>
          ))}
        </div>

        <div className="sh-card lg:col-span-6 flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2">
            <div className="font-semibold text-sm flex items-center gap-1.5"><Zap size={14} /> CDN / OSS 自动探活记录（每 30 分钟）</div>
            <button className="sh-btn sh-btn-sm" disabled={probingAll} onClick={() => void runProbeAll()}>
              <Zap size={12} /> {probingAll ? '探活中…' : '立即全量探活'}
            </button>
          </div>
          {(monitor?.probes.length ?? 0) === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无探活记录，可点击上方按钮立即执行。</p>}
          <div className="max-h-56 overflow-y-auto flex flex-col">
            {monitor?.probes.slice(0, 15).map((p) => (
              <div key={p.id} className="flex items-center gap-2 border-b last:border-0 py-1.5 text-xs flex-wrap" style={{ borderColor: 'var(--border)' }}>
                <span className="font-mono" style={{ color: 'var(--text-muted)' }}>{formatTime(p.checked_at)}</span>
                <Pill mono>{p.provider_id}</Pill>
                <Pill tone={p.ok ? 'green' : 'red'} mono>{p.ok ? `${p.latency_ms} ms` : '异常'}</Pill>
                {p.error_message && <span className="flex-1 break-all" style={{ color: 'var(--red)' }}>{p.error_message}</span>}
              </div>
            ))}
          </div>
        </div>
      </div>

      {/* Row 4: Anti-Abuse IP Blacklist & Alert Notification Channels */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
        <div className="sh-card lg:col-span-6 flex flex-col gap-3">
          <div className="font-semibold text-sm flex items-center gap-1.5"><ShieldAlert size={14} /> 防刷限流监控与动态 IP 黑名单</div>
          <form className="flex items-end gap-2 flex-wrap text-xs" onSubmit={(e) => {
            e.preventDefault();
            if (!banIP.trim()) return;
            void blockAddress(banIP.trim(), banReason.trim() || '手动封禁', Number(banHours) || 0).then(() => {
              setBanIP('');
              setBanReason('');
            });
          }}>
            <label className="flex flex-col gap-1 flex-1 min-w-[130px]">IP 地址
              <input className="sh-input font-mono" required placeholder="1.2.3.4" value={banIP} onChange={(e) => setBanIP(e.target.value)} />
            </label>
            <label className="flex flex-col gap-1 flex-1 min-w-[110px]">原因
              <input className="sh-input" placeholder="刷流量" value={banReason} onChange={(e) => setBanReason(e.target.value)} />
            </label>
            <label className="flex flex-col gap-1 w-24">时长 (小时,0永久)
              <input className="sh-input font-mono" type="number" min={0} value={banHours} onChange={(e) => setBanHours(e.target.value)} />
            </label>
            <button className="sh-btn sh-btn-danger sh-btn-sm">拉黑 IP</button>
          </form>

          {(monitor?.security.rate_limited_ips.length ?? 0) > 0 && (
            <div className="flex flex-col gap-1.5">
              <div className="text-xs font-semibold" style={{ color: 'var(--amber)' }}>近 24h 触发限流的高频 IP</div>
              {monitor?.security.rate_limited_ips.map((row) => (
                <div key={row.ip} className="flex items-center gap-2 text-xs py-1 border-b" style={{ borderColor: 'var(--border)' }}>
                  <span className="font-mono font-semibold">{row.ip}</span>
                  <Pill tone="amber" mono>{row.count} 次 429</Pill>
                  <span className="flex-1" style={{ color: 'var(--text-muted)' }}>{formatTime(row.last_at)}</span>
                  {row.blocked
                    ? <Pill tone="red">已封禁</Pill>
                    : <button className="sh-btn sh-btn-danger sh-btn-sm" onClick={() => void blockAddress(row.ip, `24h 触发 ${row.count} 次限流`, 24)}>一键拉黑 24h</button>}
                </div>
              ))}
            </div>
          )}

          <div className="flex flex-col gap-1">
            <div className="text-xs font-semibold">当前黑名单（{blacklist.length}）</div>
            {blacklist.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>黑名单为空</p>}
            {blacklist.map((b) => (
              <div key={b.ip} className="flex items-center gap-2 text-xs py-1.5 border-b last:border-0 flex-wrap" style={{ borderColor: 'var(--border)' }}>
                <span className="font-mono font-semibold">{b.ip}</span>
                <span className="flex-1" style={{ color: 'var(--text-muted)' }}>{b.reason || '—'} · {b.expires_at ? `至 ${formatTime(b.expires_at)}` : '永久'}</span>
                <button className="sh-btn sh-btn-sm" onClick={() => void unblockAddress(b.ip)}>解封</button>
              </div>
            ))}
          </div>
        </div>

        <div className="sh-card lg:col-span-6 flex flex-col gap-3">
          <div className="font-semibold text-sm flex items-center gap-1.5"><Bell size={14} /> 异常告警通知推送</div>
          <form className="flex flex-col gap-2.5 text-xs" onSubmit={(e) => void addAlertChannel(e)}>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              <label className="flex flex-col gap-1">渠道名称
                <input className="sh-input" required placeholder="例如：运维飞书群" value={chName} onChange={(e) => setChName(e.target.value)} />
              </label>
              <label className="flex flex-col gap-1">通知类型
                <select className="sh-select" value={chKind} onChange={(e) => setChKind(e.target.value as AlertKind)}>
                  {ALERT_KINDS.map((k) => <option key={k.value} value={k.value}>{k.label}</option>)}
                </select>
              </label>
            </div>
            <label className="flex flex-col gap-1">Webhook / Bark URL
              <input className="sh-input font-mono" type="url" required placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/..." value={chURL} onChange={(e) => setChURL(e.target.value)} />
            </label>
            <div className="flex flex-wrap gap-2">
              {ALERT_EVENTS.map((ev) => (
                <label key={ev.value} className="flex items-center gap-1.5 border rounded-lg px-2 py-1 cursor-pointer" style={{ borderColor: 'var(--border)' }}>
                  <input type="checkbox" checked={chEvents.includes(ev.value)} onChange={() => toggleEvent(ev.value)} /> {ev.label}
                </label>
              ))}
            </div>
            <button className="sh-btn sh-btn-primary sh-btn-sm self-start" disabled={busyAlert || chEvents.length === 0}>
              <Plus size={12} /> 添加通知渠道
            </button>
          </form>

          <div className="flex flex-col gap-1.5">
            {alerts.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>尚未配置告警通知渠道</p>}
            {alerts.map((ch) => (
              <div key={ch.id} className="rounded-lg border p-2.5 text-xs flex flex-col gap-1.5" style={{ borderColor: 'var(--border)' }}>
                <div className="flex items-center gap-2 flex-wrap">
                  <strong>{ch.name}</strong>
                  <Pill tone="accent">{ALERT_KINDS.find((k) => k.value === ch.kind)?.label ?? ch.kind}</Pill>
                  <Pill tone={ch.enabled ? 'green' : 'muted'}>{ch.enabled ? '启用' : '停用'}</Pill>
                  <div className="ml-auto flex items-center gap-1.5">
                    <button className="sh-btn sh-btn-sm" onClick={async () => {
                      try {
                        const res = await apiClient.testAlertChannel(ch.id);
                        onReloadAlerts();
                        onNotify(res.ok ? `渠道「${ch.name}」测试推送成功` : `测试失败：${res.error}`, !res.ok);
                      } catch (e) { onNotify(errorText(e), true); }
                    }}>测试推送</button>
                    <button className="sh-btn sh-btn-danger sh-btn-sm" onClick={async () => {
                      try { await apiClient.deleteAlertChannel(ch.id); onReloadAlerts(); onNotify('已删除通知渠道'); }
                      catch (e) { onNotify(errorText(e), true); }
                    }}><Trash2 size={12} /></button>
                  </div>
                </div>
                <div className="font-mono truncate" style={{ color: 'var(--text-muted)' }}>{ch.webhook_url}</div>
                <div className="flex items-center gap-1.5 flex-wrap">
                  {ch.events.map((ev) => <Pill key={ev}>{ALERT_EVENTS.find((e) => e.value === ev)?.label ?? ev}</Pill>)}
                  {ch.last_sent_at && <span style={{ color: 'var(--text-muted)' }}>最近发送 {formatTime(ch.last_sent_at)}</span>}
                </div>
                {ch.last_error && <div style={{ color: 'var(--red)' }}>最近错误：{ch.last_error}</div>}
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}
