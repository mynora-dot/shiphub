import { useMemo, useState } from 'react';
import {
  Activity, AlertTriangle, ArrowUpCircle, Bell, CheckCircle2, ChevronDown, ChevronUp,
  Edit3, ExternalLink, Globe, HardDriveDownload, Lock, Pause, Play, Plus, Power, RefreshCw,
  ShieldAlert, Trash2, X, Zap,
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

function formatCompact(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(Math.round(n));
}

function maskWebhookURL(raw: string): string {
  try {
    const u = new URL(raw);
    const parts = u.pathname.split('/').filter(Boolean);
    if (parts.length === 0) return `${u.origin}${u.search ? '/?***' : ''}`;
    const last = parts[parts.length - 1];
    const maskedLast = last.length > 8 ? `${last.slice(0, 4)}…${last.slice(-4)}` : '****';
    const prefix = parts.length > 1 ? `/${parts.slice(0, -1).join('/')}/` : '/';
    return `${u.origin}${prefix}${maskedLast}${u.search ? '?***' : ''}`;
  } catch {
    return raw.length > 24 ? `${raw.slice(0, 14)}…${raw.slice(-6)}` : raw;
  }
}

type TrendMode = 'traffic' | 'counts';

function TrendChart({
  trends,
  mode,
}: {
  trends: SystemMonitor['trends'];
  mode: TrendMode;
}) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  if (!trends.length) {
    return <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无趋势数据</p>;
  }

  const width = 640;
  const height = 186;
  const padLeft = mode === 'traffic' ? 62 : 44;
  const padRight = 16;
  const padTop = 14;
  const padBottom = 24;
  const plotW = width - padLeft - padRight;
  const plotH = height - padTop - padBottom;

  const series = mode === 'traffic'
    ? [
      { key: 'total', label: '总流量', color: '#6366f1', dash: '', values: trends.map((t) => t.download_bytes) },
      { key: 'oss', label: 'OSS/CDN 流量', color: '#06b6d4', dash: '4 2', values: trends.map((t) => t.oss_download_bytes) },
      { key: 'local', label: '本机源站流量', color: '#f59e0b', dash: '', values: trends.map((t) => t.local_download_bytes) },
    ]
    : [
      { key: 'dl', label: '总下载', color: '#6366f1', dash: '', values: trends.map((t) => t.downloads) },
      { key: 'oss', label: 'OSS/CDN 分流', color: '#06b6d4', dash: '4 2', values: trends.map((t) => t.oss_downloads) },
      { key: 'upd', label: '更新检查', color: '#10b981', dash: '', values: trends.map((t) => t.updates) },
    ];

  const maxVal = Math.max(1, ...series.flatMap((s) => s.values));
  const stepX = trends.length > 1 ? plotW / (trends.length - 1) : 0;
  const xAt = (idx: number) => padLeft + idx * stepX;
  const yAt = (val: number) => padTop + plotH - (val / maxVal) * plotH;
  const fmt = (v: number) => (mode === 'traffic' ? formatBytes(v) : formatCompact(v));

  const totals = series.map((s) => s.values.reduce((acc, v) => acc + v, 0));
  const offloadRatio = totals[0] > 0 ? Math.round((totals[1] / totals[0]) * 100) : 0;

  const midIdx = Math.floor((trends.length - 1) / 2);
  const active = hoverIdx !== null ? trends[hoverIdx] : null;
  const activeX = hoverIdx !== null ? xAt(hoverIdx) : 0;

  function onMouseMove(e: React.MouseEvent<SVGSVGElement>) {
    const rect = e.currentTarget.getBoundingClientRect();
    if (!rect.width) return;
    const svgX = ((e.clientX - rect.left) / rect.width) * width;
    const clamped = Math.max(padLeft, Math.min(width - padRight, svgX));
    const idx = stepX > 0 ? Math.round((clamped - padLeft) / stepX) : 0;
    setHoverIdx(Math.max(0, Math.min(trends.length - 1, idx)));
  }

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-3 flex-wrap text-xs">
        {series.map((s, i) => (
          <span key={s.key} className="inline-flex items-center gap-1.5">
            <span className="w-2.5 h-2.5 rounded-full inline-block" style={{ background: s.color }} />
            {s.label} <strong className="font-mono">{mode === 'traffic' ? formatBytes(totals[i]) : totals[i].toLocaleString()}</strong>
          </span>
        ))}
        {totals[0] > 0 && (
          <Pill tone="cyan" mono>OSS 分流 {offloadRatio}%</Pill>
        )}
      </div>

      <div className="relative">
        <svg
          viewBox={`0 0 ${width} ${height}`}
          className="w-full h-48 overflow-visible select-none"
          onMouseMove={onMouseMove}
          onMouseLeave={() => setHoverIdx(null)}
        >
          {[0, 0.5, 1].map((r) => {
            const y = padTop + plotH - r * plotH;
            return (
              <g key={r}>
                <line x1={padLeft} y1={y} x2={width - padRight} y2={y} stroke="var(--border)" strokeDasharray="3 3" />
                <text x={padLeft - 6} y={y + 3.5} textAnchor="end" fontSize="10" fill="var(--text-muted)">
                  {fmt(maxVal * r)}
                </text>
              </g>
            );
          })}

          {/* Subtle area fill under primary series */}
          {trends.length > 1 && (
            <polygon
              fill="#6366f1"
              fillOpacity="0.08"
              points={`${xAt(0).toFixed(1)},${(padTop + plotH).toFixed(1)} ${series[0].values.map((v, i) => `${xAt(i).toFixed(1)},${yAt(v).toFixed(1)}`).join(' ')} ${xAt(trends.length - 1).toFixed(1)},${(padTop + plotH).toFixed(1)}`}
            />
          )}

          {series.slice().reverse().map((s) => (
            <polyline
              key={s.key}
              fill="none"
              stroke={s.color}
              strokeWidth={s.key === 'total' || s.key === 'dl' ? 2.2 : 1.9}
              strokeDasharray={s.dash || undefined}
              strokeLinejoin="round"
              strokeLinecap="round"
              points={s.values.map((v, i) => `${xAt(i).toFixed(1)},${yAt(v).toFixed(1)}`).join(' ')}
            />
          ))}

          {hoverIdx !== null && (
            <g>
              <line x1={activeX} y1={padTop} x2={activeX} y2={padTop + plotH} stroke="var(--text-muted)" strokeWidth="1" strokeDasharray="2 2" />
              {series.map((s) => (
                <circle
                  key={s.key}
                  cx={activeX}
                  cy={yAt(s.values[hoverIdx])}
                  r="3.5"
                  fill={s.color}
                  stroke="var(--bg-card, #111827)"
                  strokeWidth="1.5"
                />
              ))}
            </g>
          )}

          <text x={padLeft} y={height - 4} fontSize="10" fill="var(--text-muted)">{trends[0]?.day.slice(5)}</text>
          {trends.length > 2 && (
            <text x={xAt(midIdx)} y={height - 4} textAnchor="middle" fontSize="10" fill="var(--text-muted)">{trends[midIdx]?.day.slice(5)}</text>
          )}
          <text x={width - padRight} y={height - 4} textAnchor="end" fontSize="10" fill="var(--text-muted)">{trends[trends.length - 1]?.day.slice(5)}</text>
        </svg>

        {active && hoverIdx !== null && (
          <div
            className="pointer-events-none absolute top-1 z-10 rounded-lg border px-2.5 py-1.5 text-[11px] shadow-lg"
            style={{
              background: 'var(--bg-card, rgba(17,24,39,0.95))',
              borderColor: 'var(--border)',
              left: hoverIdx > trends.length * 0.6 ? undefined : `min(calc(${(activeX / width) * 100}% + 10px), calc(100% - 180px))`,
              right: hoverIdx > trends.length * 0.6 ? `min(calc(${((width - activeX) / width) * 100}% + 10px), calc(100% - 180px))` : undefined,
            }}
          >
            <div className="font-mono font-semibold mb-1">{active.day}</div>
            {mode === 'traffic' ? (
              <div className="flex flex-col gap-0.5 font-mono">
                <div className="flex justify-between gap-3"><span style={{ color: '#6366f1' }}>总流量</span><span>{formatBytes(active.download_bytes)}</span></div>
                <div className="flex justify-between gap-3"><span style={{ color: '#06b6d4' }}>OSS/CDN</span><span>{formatBytes(active.oss_download_bytes)}</span></div>
                <div className="flex justify-between gap-3"><span style={{ color: '#f59e0b' }}>本机源站</span><span>{formatBytes(active.local_download_bytes)}</span></div>
                <div className="flex justify-between gap-3" style={{ color: 'var(--text-muted)' }}><span>下载次数</span><span>{active.downloads}</span></div>
              </div>
            ) : (
              <div className="flex flex-col gap-0.5 font-mono">
                <div className="flex justify-between gap-3"><span style={{ color: '#6366f1' }}>总下载</span><span>{active.downloads}</span></div>
                <div className="flex justify-between gap-3"><span style={{ color: '#06b6d4' }}>OSS 分流</span><span>{active.oss_downloads}</span></div>
                <div className="flex justify-between gap-3"><span style={{ color: '#10b981' }}>更新检查</span><span>{active.updates}</span></div>
                <div className="flex justify-between gap-3" style={{ color: 'var(--text-muted)' }}><span>当日流量</span><span>{formatBytes(active.download_bytes)}</span></div>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

export function MonitorView({
  monitor, days, onDaysChange, autoRefresh, onAutoRefreshChange,
  versionInfo, checkingVersion,
  alerts, blacklist, onRefreshMonitor, onCheckVersion, onReloadAlerts, onReloadBlacklist, onNotify,
}: {
  monitor?: SystemMonitor;
  days: 7 | 30;
  onDaysChange: (d: 7 | 30) => void;
  autoRefresh: boolean;
  onAutoRefreshChange: (enabled: boolean) => void;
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
  const [trendMode, setTrendMode] = useState<TrendMode>('traffic');
  const [showNotes, setShowNotes] = useState(false);

  // Probe history filters
  const [probeProviderFilter, setProbeProviderFilter] = useState<string>('all');
  const [probeOnlyFailed, setProbeOnlyFailed] = useState(false);

  // IP Blacklist form
  const [banIP, setBanIP] = useState('');
  const [banReason, setBanReason] = useState('');
  const [banHours, setBanHours] = useState('24');
  const [busyIP, setBusyIP] = useState<string | null>(null);

  // Alert Channel create form
  const [chName, setChName] = useState('');
  const [chKind, setChKind] = useState<AlertKind>('feishu');
  const [chURL, setChURL] = useState('');
  const [chEvents, setChEvents] = useState<AlertEvent[]>(['sync_failed', 'ssl_expiring', 'cdn_probe_failed', 'rate_limit']);
  const [busyAlert, setBusyAlert] = useState(false);
  const [busyChannelId, setBusyChannelId] = useState<number | null>(null);

  // Alert Channel inline edit state
  const [editingId, setEditingId] = useState<number | null>(null);
  const [editName, setEditName] = useState('');
  const [editKind, setEditKind] = useState<AlertKind>('feishu');
  const [editURL, setEditURL] = useState('');
  const [editEvents, setEditEvents] = useState<AlertEvent[]>([]);
  const [editEnabled, setEditEnabled] = useState(true);

  const cacheRate = monitor && monitor.cache.max_bytes > 0
    ? Math.min(100, (monitor.cache.bytes / monitor.cache.max_bytes) * 100)
    : 0;

  const traffic = monitor?.traffic;
  const periodOffloadPct = traffic && traffic.period_bytes > 0
    ? Math.round((traffic.period_oss_bytes / traffic.period_bytes) * 100)
    : 0;

  const healthIssues = useMemo(() => {
    if (!monitor) return [];
    const issues: { tone: 'red' | 'amber'; label: string }[] = [];
    if (monitor.database.status !== 'ok') {
      issues.push({ tone: 'red', label: 'SQLite 数据库异常' });
    }
    const badSSL = monitor.ssl.filter((s) => s.status !== 'ok');
    if (badSSL.length > 0) {
      issues.push({ tone: badSSL.some((s) => s.status === 'expired' || s.status === 'critical' || s.status === 'error') ? 'red' : 'amber', label: `${badSSL.length} 个 SSL 证书需关注` });
    }
    const badProbes = (monitor.probe_summary ?? []).filter((p) => !p.last_ok);
    if (badProbes.length > 0) {
      issues.push({ tone: 'red', label: `${badProbes.length} 个存储驱动探活异常` });
    }
    if (monitor.sync.failed_24h > 0) {
      issues.push({ tone: 'amber', label: `24h 同步失败 ${monitor.sync.failed_24h} 次` });
    }
    if (cacheRate > 90) {
      issues.push({ tone: 'amber', label: `本地缓存已用 ${Math.round(cacheRate)}%` });
    }
    if (versionInfo?.has_update) {
      issues.push({ tone: 'amber', label: `发现新版本 ${versionInfo.latest_version}` });
    }
    return issues;
  }, [monitor, cacheRate, versionInfo]);

  const filteredProbes = useMemo(() => {
    const list = monitor?.probes ?? [];
    return list.filter((p) => {
      if (probeProviderFilter !== 'all' && p.provider_id !== probeProviderFilter) return false;
      if (probeOnlyFailed && p.ok) return false;
      return true;
    }).slice(0, 25);
  }, [monitor?.probes, probeProviderFilter, probeOnlyFailed]);

  const maxAssetTraffic = useMemo(() => {
    return Math.max(1, ...(monitor?.top_assets ?? []).map((a) => a.traffic_bytes || a.download_count));
  }, [monitor?.top_assets]);

  const maxIPTraffic = useMemo(() => {
    return Math.max(1, ...(monitor?.top_ips ?? []).map((ip) => ip.total_bytes || ip.downloads));
  }, [monitor?.top_ips]);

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
    setBusyIP(ip);
    try {
      await apiClient.blockIP({ ip, reason, ttl_hours: ttlHours });
      onReloadBlacklist();
      onRefreshMonitor();
      onNotify(`已封禁 IP ${ip}`);
    } catch (e) {
      onNotify(errorText(e), true);
    } finally {
      setBusyIP(null);
    }
  }

  async function unblockAddress(ip: string) {
    setBusyIP(ip);
    try {
      await apiClient.unblockIP(ip);
      onReloadBlacklist();
      onRefreshMonitor();
      onNotify(`已解封 IP ${ip}`);
    } catch (e) {
      onNotify(errorText(e), true);
    } finally {
      setBusyIP(null);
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

  function startEditChannel(ch: AlertChannel) {
    setEditingId(ch.id);
    setEditName(ch.name);
    setEditKind(ch.kind);
    setEditURL(ch.webhook_url);
    setEditEvents([...ch.events]);
    setEditEnabled(ch.enabled);
  }

  async function saveEditChannel(id: number) {
    if (!editName.trim() || !editURL.trim() || editEvents.length === 0) return;
    setBusyChannelId(id);
    try {
      await apiClient.updateAlertChannel(id, {
        name: editName.trim(),
        kind: editKind,
        webhook_url: editURL.trim(),
        events: editEvents,
        enabled: editEnabled,
      });
      setEditingId(null);
      onReloadAlerts();
      onNotify('已更新告警通知渠道');
    } catch (e) {
      onNotify(errorText(e), true);
    } finally {
      setBusyChannelId(null);
    }
  }

  async function toggleChannelEnabled(ch: AlertChannel) {
    setBusyChannelId(ch.id);
    try {
      await apiClient.updateAlertChannel(ch.id, {
        name: ch.name,
        kind: ch.kind,
        webhook_url: ch.webhook_url,
        events: ch.events,
        enabled: !ch.enabled,
      });
      onReloadAlerts();
      onNotify(ch.enabled ? `已停用渠道「${ch.name}」` : `已启用渠道「${ch.name}」`);
    } catch (e) {
      onNotify(errorText(e), true);
    } finally {
      setBusyChannelId(null);
    }
  }

  async function testChannel(ch: AlertChannel) {
    setBusyChannelId(ch.id);
    try {
      const res = await apiClient.testAlertChannel(ch.id);
      onReloadAlerts();
      onNotify(res.ok ? `渠道「${ch.name}」测试推送成功` : `测试失败：${res.error}`, !res.ok);
    } catch (e) {
      onNotify(errorText(e), true);
    } finally {
      setBusyChannelId(null);
    }
  }

  async function removeChannel(ch: AlertChannel) {
    if (!window.confirm(`确认删除告警渠道「${ch.name}」？`)) return;
    setBusyChannelId(ch.id);
    try {
      await apiClient.deleteAlertChannel(ch.id);
      if (editingId === ch.id) setEditingId(null);
      onReloadAlerts();
      onNotify('已删除通知渠道');
    } catch (e) {
      onNotify(errorText(e), true);
    } finally {
      setBusyChannelId(null);
    }
  }

  function toggleEvent(ev: AlertEvent) {
    setChEvents((prev) => prev.includes(ev) ? prev.filter((x) => x !== ev) : [...prev, ev]);
  }

  function toggleEditEvent(ev: AlertEvent) {
    setEditEvents((prev) => prev.includes(ev) ? prev.filter((x) => x !== ev) : [...prev, ev]);
  }

  const probeProviders = useMemo(() => {
    const ids = new Set<string>();
    (monitor?.probe_summary ?? []).forEach((s) => ids.add(s.provider_id));
    (monitor?.probes ?? []).forEach((p) => ids.add(p.provider_id));
    return Array.from(ids).sort();
  }, [monitor?.probe_summary, monitor?.probes]);

  return (
    <div className="flex flex-col gap-3.5">
      {/* Row 0: Health Summary Banner */}
      {monitor && (
        <div
          className="sh-card flex items-center justify-between gap-2.5 flex-wrap py-2.5"
          style={{
            borderColor: healthIssues.some((i) => i.tone === 'red')
              ? 'var(--red)'
              : healthIssues.length > 0
                ? 'var(--amber)'
                : 'var(--border)',
          }}
        >
          <div className="flex items-center gap-2 flex-wrap text-xs">
            {healthIssues.length === 0 ? (
              <>
                <CheckCircle2 size={15} style={{ color: 'var(--green, #10b981)' }} />
                <span className="font-semibold">系统运行健康</span>
                <span style={{ color: 'var(--text-muted)' }}>数据库、SSL 证书、远程存储探活与同步任务均正常</span>
              </>
            ) : (
              <>
                <AlertTriangle size={15} style={{ color: healthIssues.some((i) => i.tone === 'red') ? 'var(--red)' : 'var(--amber)' }} />
                <span className="font-semibold">检测到 {healthIssues.length} 项待关注指标：</span>
                {healthIssues.map((item) => (
                  <Pill key={item.label} tone={item.tone}>{item.label}</Pill>
                ))}
              </>
            )}
          </div>
          <div className="flex items-center gap-2 text-xs">
            <span style={{ color: 'var(--text-muted)' }}>更新于 {formatTime(monitor.checked_at)}</span>
            <button
              className="sh-btn sh-btn-sm"
              title={autoRefresh ? '点击暂停自动刷新（每 10 秒）' : '点击开启自动刷新'}
              onClick={() => onAutoRefreshChange(!autoRefresh)}
            >
              {autoRefresh ? <Pause size={12} /> : <Play size={12} />}
              {autoRefresh ? '自动刷新' : '已暂停'}
            </button>
            <button className="sh-btn sh-btn-sm" onClick={onRefreshMonitor}><RefreshCw size={12} /> 刷新</button>
          </div>
        </div>
      )}

      {/* Row 1: Runtime Health & Version Check */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
        <div className="sh-card lg:col-span-8 flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="font-semibold text-sm flex items-center gap-1.5"><Activity size={15} /> 运行监控与健康状态</div>
            {!monitor && <button className="sh-btn sh-btn-sm" onClick={onRefreshMonitor}><RefreshCw size={12} /> 刷新</button>}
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
                <div style={{ color: 'var(--text-muted)' }}>同步任务 / 限流拦截</div>
                <div className="font-mono font-semibold mt-1">
                  成功 {monitor.sync.success_24h} · 失败 <span style={{ color: monitor.sync.failed_24h > 0 ? 'var(--red)' : undefined }}>{monitor.sync.failed_24h}</span>
                </div>
                <div className="font-mono text-[11px] mt-0.5" style={{ color: (monitor.sync.running > 0 || monitor.sync.queued > 0) ? 'var(--cyan)' : 'var(--text-muted)' }}>
                  运行 {monitor.sync.running} · 排队 {monitor.sync.queued}
                </div>
                <div className="font-mono text-[11px] mt-0.5" style={{ color: monitor.security.rate_limited_24h > 0 ? 'var(--amber)' : 'var(--text-muted)' }}>
                  429 拦截 {monitor.security.rate_limited_24h} · 黑名单 {monitor.security.blacklist_count}
                </div>
              </div>
            </div>
            <div className="flex flex-col gap-1.5 text-xs">
              <div className="flex items-center justify-between flex-wrap gap-1">
                <span style={{ color: 'var(--text-muted)' }}>本地缓存占用</span>
                <span className="font-mono">{formatBytes(monitor.cache.bytes)} / {formatBytes(monitor.cache.max_bytes)} ({Math.round(cacheRate)}%)</span>
              </div>
              <div className="h-1.5 rounded-full overflow-hidden" style={{ background: 'var(--bg-hover)' }}>
                <div className="h-full rounded-full" style={{ width: `${cacheRate}%`, background: cacheRate > 85 ? 'var(--amber)' : 'var(--cyan)' }} />
              </div>
              {monitor.sync.last_job_at && (
                <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>最近同步任务：{formatTime(monitor.sync.last_job_at)}</div>
              )}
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
          {versionInfo?.notes && (
            <div className="text-xs">
              <button
                className="inline-flex items-center gap-1 text-[11px] cursor-pointer"
                style={{ color: 'var(--cyan)' }}
                onClick={() => setShowNotes((v) => !v)}
              >
                {showNotes ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
                {showNotes ? '收起更新日志' : '查看更新日志'}
              </button>
              {showNotes && (
                <pre className="mt-1.5 p-2 rounded-lg border text-[11px] whitespace-pre-wrap max-h-32 overflow-y-auto font-mono" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                  {versionInfo.notes}
                </pre>
              )}
            </div>
          )}
          {versionInfo?.release_url && (
            <a href={versionInfo.release_url} target="_blank" rel="noreferrer" className="sh-btn sh-btn-sm self-start inline-flex items-center gap-1.5 mt-auto">
              <ExternalLink size={12} /> 查看 GitHub 版本页
            </a>
          )}
        </div>
      </div>

      {/* Row 1.5: Download Traffic Statistics */}
      {traffic && (
        <div className="sh-card flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="font-semibold text-sm flex items-center gap-1.5">
              <HardDriveDownload size={15} /> 下载流量统计
            </div>
            <span className="text-xs" style={{ color: 'var(--text-muted)' }}>
              本机源站按实际发送字节统计，OSS/CDN 分流按产物大小估算
            </span>
          </div>
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-2.5 text-xs">
            <div className="rounded-lg border p-2.5" style={{ borderColor: 'var(--border)' }}>
              <div style={{ color: 'var(--text-muted)' }}>今日下载流量</div>
              <div className="font-mono font-semibold text-sm mt-1">{formatBytes(traffic.today_bytes)}</div>
              <div className="font-mono text-[11px] mt-0.5" style={{ color: 'var(--text-muted)' }}>
                OSS {formatBytes(traffic.today_oss_bytes)} · 源站 {formatBytes(traffic.today_local_bytes)}
              </div>
            </div>
            <div className="rounded-lg border p-2.5" style={{ borderColor: 'var(--border)' }}>
              <div style={{ color: 'var(--text-muted)' }}>近 {days} 天总流量</div>
              <div className="font-mono font-semibold text-sm mt-1">{formatBytes(traffic.period_bytes)}</div>
              <div className="font-mono text-[11px] mt-0.5" style={{ color: 'var(--text-muted)' }}>
                OSS {formatBytes(traffic.period_oss_bytes)} · 源站 {formatBytes(traffic.period_local_bytes)}
              </div>
            </div>
            <div className="rounded-lg border p-2.5" style={{ borderColor: 'var(--border)' }}>
              <div style={{ color: 'var(--text-muted)' }}>累计历史流量</div>
              <div className="font-mono font-semibold text-sm mt-1">{formatBytes(traffic.total_bytes)}</div>
              <div className="font-mono text-[11px] mt-0.5" style={{ color: 'var(--text-muted)' }}>
                OSS {formatBytes(traffic.total_oss_bytes)} · 源站 {formatBytes(traffic.total_local_bytes)}
              </div>
            </div>
            <div className="rounded-lg border p-2.5 flex flex-col justify-between" style={{ borderColor: 'var(--border)' }}>
              <div className="flex items-center justify-between">
                <span style={{ color: 'var(--text-muted)' }}>近 {days} 天 OSS 分流占比</span>
                <strong className="font-mono" style={{ color: 'var(--cyan)' }}>{periodOffloadPct}%</strong>
              </div>
              <div className="h-1.5 rounded-full overflow-hidden my-1.5" style={{ background: 'var(--bg-hover)' }}>
                <div className="h-full rounded-full" style={{ width: `${periodOffloadPct}%`, background: '#06b6d4' }} />
              </div>
              <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                节省源站带宽 {formatBytes(traffic.period_oss_bytes)}
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Row 2: 7/30-day Trends & Top Downloaded Assets */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
        <div className="sh-card lg:col-span-7 flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="font-semibold text-sm">下载流量与请求趋势</div>
            <div className="flex items-center gap-2 flex-wrap">
              <div className="flex items-center gap-1">
                <button className={`sh-btn sh-btn-sm ${trendMode === 'traffic' ? 'sh-btn-primary' : ''}`} onClick={() => setTrendMode('traffic')}>下载流量</button>
                <button className={`sh-btn sh-btn-sm ${trendMode === 'counts' ? 'sh-btn-primary' : ''}`} onClick={() => setTrendMode('counts')}>下载/更新次数</button>
              </div>
              <div className="flex items-center gap-1">
                <button className={`sh-btn sh-btn-sm ${days === 7 ? 'sh-btn-primary' : ''}`} onClick={() => onDaysChange(7)}>近 7 天</button>
                <button className={`sh-btn sh-btn-sm ${days === 30 ? 'sh-btn-primary' : ''}`} onClick={() => onDaysChange(30)}>近 30 天</button>
              </div>
            </div>
          </div>
          <TrendChart trends={monitor?.trends ?? []} mode={trendMode} />
        </div>
        <div className="sh-card lg:col-span-5 flex flex-col gap-2">
          <div className="font-semibold text-sm">热门下载产物 Top 10</div>
          {(monitor?.top_assets.length ?? 0) === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无下载记录</p>}
          {monitor?.top_assets.map((a, idx) => {
            const metricVal = a.traffic_bytes || a.download_count;
            const pct = Math.max(4, Math.round((metricVal / maxAssetTraffic) * 100));
            return (
              <div key={`${a.app_id}:${a.file_name}:${idx}`} className="flex flex-col gap-1 text-xs border-b last:border-0 py-1.5" style={{ borderColor: 'var(--border)' }}>
                <div className="flex items-center gap-1.5 min-w-0">
                  <Pill mono>{a.app_id}</Pill>
                  <span className="font-mono flex-1 truncate" title={a.file_name}>{a.file_name}</span>
                  {(a.platform || a.arch) && (
                    <span className="font-mono text-[10px] shrink-0" style={{ color: 'var(--text-muted)' }}>
                      {[a.platform, a.arch].filter(Boolean).join('/')}
                    </span>
                  )}
                  <Pill tone="cyan" mono>{a.storage_provider}</Pill>
                </div>
                <div className="flex items-center gap-2">
                  <div className="h-1 flex-1 rounded-full overflow-hidden" style={{ background: 'var(--bg-hover)' }}>
                    <div className="h-full rounded-full" style={{ width: `${pct}%`, background: '#6366f1' }} />
                  </div>
                  <span className="font-mono text-[11px] shrink-0" style={{ color: 'var(--text-muted)' }}>
                    {a.traffic_bytes > 0 ? formatBytes(a.traffic_bytes) : '—'}
                  </span>
                  <strong className="font-mono shrink-0">↓{a.download_count}</strong>
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {/* Row 2.5: Per-IP Download Traffic Summary */}
      <div className="sh-card flex flex-col gap-3">
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <div className="font-semibold text-sm flex items-center gap-1.5">
            <Globe size={15} /> IP 流量消耗排行 Top 20（近 {days} 天）
          </div>
          <span className="text-xs" style={{ color: 'var(--text-muted)' }}>
            按累计下载流量降序排列，异常拉流 IP 可直接拉黑
          </span>
        </div>
        {(monitor?.top_ips?.length ?? 0) === 0 ? (
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>近 {days} 天暂无 IP 下载流量记录</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-xs border-collapse">
              <thead>
                <tr className="border-b text-left" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                  <th className="py-1.5 pr-3 font-medium">客户端 IP</th>
                  <th className="py-1.5 pr-3 font-medium">总流量 / 占比</th>
                  <th className="py-1.5 pr-3 font-medium">OSS / 源站</th>
                  <th className="py-1.5 pr-3 font-medium">下载次数</th>
                  <th className="py-1.5 pr-3 font-medium">最近下载产物</th>
                  <th className="py-1.5 pr-3 font-medium">最近活跃</th>
                  <th className="py-1.5 text-right font-medium">操作</th>
                </tr>
              </thead>
              <tbody>
                {monitor?.top_ips.map((row) => {
                  const metricVal = row.total_bytes || row.downloads;
                  const barPct = Math.max(4, Math.round((metricVal / maxIPTraffic) * 100));
                  const sharePct = traffic && traffic.period_bytes > 0
                    ? ((row.total_bytes / traffic.period_bytes) * 100).toFixed(1)
                    : null;
                  return (
                    <tr key={row.ip} className="border-b last:border-0" style={{ borderColor: 'var(--border)' }}>
                      <td className="py-2 pr-3 font-mono font-semibold whitespace-nowrap">{row.ip}</td>
                      <td className="py-2 pr-3 min-w-[140px]">
                        <div className="flex items-center justify-between gap-2 font-mono">
                          <strong>{formatBytes(row.total_bytes)}</strong>
                          {sharePct && <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{sharePct}%</span>}
                        </div>
                        <div className="h-1 mt-1 rounded-full overflow-hidden" style={{ background: 'var(--bg-hover)' }}>
                          <div className="h-full rounded-full" style={{ width: `${barPct}%`, background: row.blocked ? 'var(--red)' : '#6366f1' }} />
                        </div>
                      </td>
                      <td className="py-2 pr-3 font-mono whitespace-nowrap" style={{ color: 'var(--text-muted)' }}>
                        {formatBytes(row.oss_bytes)} / {formatBytes(row.local_bytes)}
                      </td>
                      <td className="py-2 pr-3 font-mono whitespace-nowrap">↓{row.downloads}</td>
                      <td className="py-2 pr-3 max-w-[220px]">
                        {row.last_file ? (
                          <div className="flex items-center gap-1.5 min-w-0">
                            {row.last_app_id && <Pill mono>{row.last_app_id}</Pill>}
                            <span className="font-mono truncate" title={row.last_file}>{row.last_file}</span>
                          </div>
                        ) : <span style={{ color: 'var(--text-muted)' }}>—</span>}
                      </td>
                      <td className="py-2 pr-3 font-mono whitespace-nowrap" style={{ color: 'var(--text-muted)' }}>
                        {row.last_at ? formatTime(row.last_at) : '—'}
                      </td>
                      <td className="py-2 text-right whitespace-nowrap">
                        {row.blocked ? (
                          <Pill tone="red">已封禁</Pill>
                        ) : (
                          <button
                            className="sh-btn sh-btn-danger sh-btn-sm"
                            disabled={busyIP === row.ip}
                            onClick={() => void blockAddress(row.ip, `近 ${days} 天拉取流量 ${formatBytes(row.total_bytes)}（${row.downloads} 次）`, 24)}
                          >
                            拉黑 24h
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* Row 3: SSL Cert Monitor & Periodic CDN/OSS Probe History */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
        <div className="sh-card lg:col-span-5 flex flex-col gap-3">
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

        <div className="sh-card lg:col-span-7 flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="font-semibold text-sm flex items-center gap-1.5"><Zap size={14} /> CDN / OSS 自动探活（每 30 分钟）</div>
            <button className="sh-btn sh-btn-sm" disabled={probingAll} onClick={() => void runProbeAll()}>
              <Zap size={12} /> {probingAll ? '探活中…' : '立即全量探活'}
            </button>
          </div>

          {/* Per-provider current health summary */}
          {(monitor?.probe_summary?.length ?? 0) > 0 && (
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-xs">
              {monitor?.probe_summary.map((s) => (
                <div key={s.provider_id} className="rounded-lg border p-2 flex flex-col gap-1" style={{ borderColor: s.last_ok ? 'var(--border)' : 'var(--red)' }}>
                  <div className="flex items-center justify-between gap-1.5">
                    <span className="font-mono font-semibold truncate">{s.provider_id}</span>
                    <Pill tone={s.last_ok ? 'green' : 'red'} mono>{s.last_ok ? `${s.last_latency_ms} ms` : '异常'}</Pill>
                  </div>
                  <div className="flex items-center justify-between text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    <span>24h 可用率 <strong className="font-mono" style={{ color: s.availability_pct < 95 ? 'var(--amber)' : undefined }}>{s.availability_pct.toFixed(1)}%</strong> ({s.ok_24h}/{s.total_24h})</span>
                    <span className="font-mono">{formatTime(s.last_checked_at)}</span>
                  </div>
                  {s.last_error && <div className="text-[11px] truncate" title={s.last_error} style={{ color: 'var(--red)' }}>{s.last_error}</div>}
                </div>
              ))}
            </div>
          )}

          {/* Filter bar */}
          {(monitor?.probes.length ?? 0) > 0 && (
            <div className="flex items-center gap-2 flex-wrap text-xs">
              <select className="sh-select py-1 text-xs" value={probeProviderFilter} onChange={(e) => setProbeProviderFilter(e.target.value)}>
                <option value="all">全部驱动</option>
                {probeProviders.map((id) => <option key={id} value={id}>{id}</option>)}
              </select>
              <label className="inline-flex items-center gap-1.5 cursor-pointer" style={{ color: 'var(--text-muted)' }}>
                <input type="checkbox" checked={probeOnlyFailed} onChange={(e) => setProbeOnlyFailed(e.target.checked)} />
                仅看异常
              </label>
              <span className="ml-auto text-[11px]" style={{ color: 'var(--text-muted)' }}>显示 {filteredProbes.length} 条记录</span>
            </div>
          )}

          {(monitor?.probes.length ?? 0) === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>暂无探活记录，可点击上方按钮立即执行。</p>}
          {(monitor?.probes.length ?? 0) > 0 && filteredProbes.length === 0 && (
            <p className="text-xs" style={{ color: 'var(--text-muted)' }}>当前筛选条件下无探活记录。</p>
          )}
          <div className="max-h-52 overflow-y-auto flex flex-col">
            {filteredProbes.map((p) => (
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
            <button className="sh-btn sh-btn-danger sh-btn-sm" disabled={busyIP !== null}>拉黑 IP</button>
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
                    : <button className="sh-btn sh-btn-danger sh-btn-sm" disabled={busyIP === row.ip} onClick={() => void blockAddress(row.ip, `24h 触发 ${row.count} 次限流`, 24)}>一键拉黑 24h</button>}
                </div>
              ))}
            </div>
          )}

          <div className="flex flex-col gap-1">
            <div className="text-xs font-semibold">当前有效黑名单（{blacklist.length}）</div>
            {blacklist.length === 0 && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>黑名单为空</p>}
            {blacklist.map((b) => (
              <div key={b.ip} className="flex items-center gap-2 text-xs py-1.5 border-b last:border-0 flex-wrap" style={{ borderColor: 'var(--border)' }}>
                <span className="font-mono font-semibold">{b.ip}</span>
                <span className="flex-1" style={{ color: 'var(--text-muted)' }}>{b.reason || '—'} · {b.expires_at ? `至 ${formatTime(b.expires_at)}` : '永久'}</span>
                <button className="sh-btn sh-btn-sm" disabled={busyIP === b.ip} onClick={() => void unblockAddress(b.ip)}>解封</button>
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
            {alerts.map((ch) => {
              const isBusy = busyChannelId === ch.id;
              const isEditing = editingId === ch.id;
              return (
                <div key={ch.id} className="rounded-lg border p-2.5 text-xs flex flex-col gap-1.5" style={{ borderColor: 'var(--border)' }}>
                  {isEditing ? (
                    <div className="flex flex-col gap-2">
                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                        <input className="sh-input" value={editName} onChange={(e) => setEditName(e.target.value)} placeholder="渠道名称" />
                        <select className="sh-select" value={editKind} onChange={(e) => setEditKind(e.target.value as AlertKind)}>
                          {ALERT_KINDS.map((k) => <option key={k.value} value={k.value}>{k.label}</option>)}
                        </select>
                      </div>
                      <input className="sh-input font-mono" type="url" value={editURL} onChange={(e) => setEditURL(e.target.value)} placeholder="Webhook URL" />
                      <div className="flex flex-wrap gap-1.5">
                        {ALERT_EVENTS.map((ev) => (
                          <label key={ev.value} className="flex items-center gap-1 border rounded px-2 py-0.5 cursor-pointer" style={{ borderColor: 'var(--border)' }}>
                            <input type="checkbox" checked={editEvents.includes(ev.value)} onChange={() => toggleEditEvent(ev.value)} /> {ev.label}
                          </label>
                        ))}
                      </div>
                      <div className="flex items-center gap-2">
                        <label className="inline-flex items-center gap-1.5 cursor-pointer">
                          <input type="checkbox" checked={editEnabled} onChange={(e) => setEditEnabled(e.target.checked)} /> 启用该渠道
                        </label>
                        <div className="ml-auto flex items-center gap-1.5">
                          <button className="sh-btn sh-btn-sm" onClick={() => setEditingId(null)}><X size={12} /> 取消</button>
                          <button
                            className="sh-btn sh-btn-primary sh-btn-sm"
                            disabled={isBusy || !editName.trim() || !editURL.trim() || editEvents.length === 0}
                            onClick={() => void saveEditChannel(ch.id)}
                          >
                            保存
                          </button>
                        </div>
                      </div>
                    </div>
                  ) : (
                    <>
                      <div className="flex items-center gap-2 flex-wrap">
                        <strong>{ch.name}</strong>
                        <Pill tone="accent">{ALERT_KINDS.find((k) => k.value === ch.kind)?.label ?? ch.kind}</Pill>
                        <Pill tone={ch.enabled ? 'green' : 'muted'}>{ch.enabled ? '启用' : '停用'}</Pill>
                        <div className="ml-auto flex items-center gap-1.5">
                          <button className="sh-btn sh-btn-sm" disabled={isBusy} title={ch.enabled ? '停用渠道' : '启用渠道'} onClick={() => void toggleChannelEnabled(ch)}>
                            <Power size={12} /> {ch.enabled ? '停用' : '启用'}
                          </button>
                          <button className="sh-btn sh-btn-sm" disabled={isBusy} title="编辑渠道" onClick={() => startEditChannel(ch)}>
                            <Edit3 size={12} />
                          </button>
                          <button className="sh-btn sh-btn-sm" disabled={isBusy} onClick={() => void testChannel(ch)}>
                            {isBusy ? '处理中…' : '测试推送'}
                          </button>
                          <button className="sh-btn sh-btn-danger sh-btn-sm" disabled={isBusy} title="删除渠道" onClick={() => void removeChannel(ch)}>
                            <Trash2 size={12} />
                          </button>
                        </div>
                      </div>
                      <div className="font-mono truncate" style={{ color: 'var(--text-muted)' }} title="已脱敏显示，点击编辑可查看或修改完整地址">
                        {maskWebhookURL(ch.webhook_url)}
                      </div>
                      <div className="flex items-center gap-1.5 flex-wrap">
                        {ch.events.map((ev) => <Pill key={ev}>{ALERT_EVENTS.find((e) => e.value === ev)?.label ?? ev}</Pill>)}
                        {ch.last_sent_at && <span style={{ color: 'var(--text-muted)' }}>最近发送 {formatTime(ch.last_sent_at)}</span>}
                      </div>
                      {ch.last_error && <div style={{ color: 'var(--red)' }}>最近错误：{ch.last_error}</div>}
                    </>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
