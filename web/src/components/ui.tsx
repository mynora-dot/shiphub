import React, { useEffect, useId, useState } from 'react';
import { formatBytes, safeImageURL } from '../lib/utils';
import type { SyncJobItem, SyncJobProgress } from '../types/shiphub';
import {
  Disc3,
  MicVocal,
  Mail,
  ShieldHalf,
  MoonStar,
  Type,
  Puzzle,
  Sliders,
  ShieldCheck,
  Sparkles,
  Terminal,
  Package,
  AlertTriangle,
  X,
} from 'lucide-react';

export type PillTone = 'accent' | 'cyan' | 'green' | 'amber' | 'purple' | 'red' | 'muted';

const TONE_STYLES: Record<PillTone, React.CSSProperties> = {
  accent: { background: 'var(--accent-soft)', color: 'var(--accent)', borderColor: 'rgba(99,102,241,0.28)' },
  cyan: { background: 'var(--cyan-soft)', color: 'var(--cyan)', borderColor: 'rgba(6,182,212,0.28)' },
  green: { background: 'var(--green-soft)', color: 'var(--green)', borderColor: 'rgba(16,185,129,0.28)' },
  amber: { background: 'var(--amber-soft)', color: 'var(--amber)', borderColor: 'rgba(245,158,11,0.28)' },
  purple: { background: 'var(--purple-soft)', color: 'var(--purple)', borderColor: 'rgba(168,85,247,0.28)' },
  red: { background: 'var(--red-soft)', color: 'var(--red)', borderColor: 'rgba(239,68,68,0.28)' },
  muted: { background: 'var(--bg-hover)', color: 'var(--text-muted)', borderColor: 'var(--border)' },
};

export function Pill({
  children,
  tone = 'muted',
  mono = false,
}: {
  children: React.ReactNode;
  tone?: PillTone;
  mono?: boolean;
}) {
  return (
    <span
      className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-medium border whitespace-nowrap ${
        mono ? 'font-mono' : ''
      }`}
      style={TONE_STYLES[tone]}
    >
      {children}
    </span>
  );
}

export function AppIcon({ name, size = 18 }: { name: string; size?: number }) {
  switch (name) {
    case 'disc-3':
      return <Disc3 size={size} />;
    case 'mic-vocal':
      return <MicVocal size={size} />;
    case 'mail':
      return <Mail size={size} />;
    case 'shield-half':
      return <ShieldHalf size={size} />;
    case 'moon-star':
      return <MoonStar size={size} />;
    case 'type':
      return <Type size={size} />;
    case 'puzzle':
      return <Puzzle size={size} />;
    case 'sliders':
      return <Sliders size={size} />;
    case 'shield-check':
      return <ShieldCheck size={size} />;
    case 'sparkles':
      return <Sparkles size={size} />;
    case 'terminal':
      return <Terminal size={size} />;
    default:
      return <Package size={size} />;
  }
}

export function ItemIcon({ name, url, size = 18 }: { name: string; url?: string; size?: number }) {
  const source = safeImageURL(url);
  const [broken, setBroken] = useState<string>();
  return source && source !== broken
    ? <img src={source} width={size} height={size} alt="" className="object-contain rounded" onError={() => setBroken(source)} />
    : <AppIcon name={name} size={size} />;
}

export function ResourceNotice({ loading, error, retry }: { loading?: boolean; error?: string; retry?: () => void }) {
  if (error) return (
    <div role="alert" className="sh-card flex items-center justify-between gap-2 text-xs" style={{ color: 'var(--red)' }}>
      <span>{error}</span>
      {retry && <button className="sh-btn sh-btn-sm" onClick={retry}>重试</button>}
    </div>
  );
  return loading ? <p role="status" className="text-xs" style={{ color: 'var(--text-muted)' }}>正在加载…</p> : null;
}

export function Pagination({ page, total, size, onPage }: {
  page: number; total: number; size: number; onPage: (page: number) => void;
}) {
  const pages = Math.max(1, Math.ceil(total / size));
  return (
    <nav aria-label="分页" className="flex items-center justify-end gap-2 text-xs">
      <button className="sh-btn sh-btn-sm" disabled={page <= 1} onClick={() => onPage(page - 1)}>上一页</button>
      <span>{page} / {pages} 页 · 共 {total} 条</span>
      <button className="sh-btn sh-btn-sm" disabled={page >= pages} onClick={() => onPage(page + 1)}>下一页</button>
    </nav>
  );
}

export function JobStatus({ status }: { status: SyncJobItem['status'] }) {
  const value = {
    queued: { tone: 'muted', label: '排队中' },
    running: { tone: 'amber', label: '执行中' },
    success: { tone: 'green', label: '成功' },
    failed: { tone: 'red', label: '失败' },
  }[status] as { tone: PillTone; label: string } | undefined;
  return <Pill tone={value?.tone}>{value?.label ?? status}</Pill>;
}

export function Modal({
  open,
  title,
  subtitle,
  onClose,
  footer,
  children,
}: {
  open: boolean;
  title: string;
  subtitle?: string;
  onClose: () => void;
  footer?: React.ReactNode;
  children: React.ReactNode;
}) {
  const titleId = useId();
  useEffect(() => {
    if (!open) return;
    const handleKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', handleKey);
    return () => window.removeEventListener('keydown', handleKey);
  }, [open, onClose]);
  if (!open) return null;
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 backdrop-blur-[3px] p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="w-full max-w-[700px] max-h-[88vh] rounded-2xl flex flex-col border shadow-2xl overflow-hidden"
        style={{ background: 'var(--bg-elevated)', borderColor: 'var(--border-strong)' }}
      >
        <div
          className="px-5 py-4 border-b flex items-center justify-between gap-3 shrink-0"
          style={{ borderColor: 'var(--border)' }}
        >
          <div className="min-w-0">
            <div id={titleId} className="font-bold text-[15px] truncate">{title}</div>
            {subtitle && (
              <div className="text-xs mt-0.5 truncate" style={{ color: 'var(--text-muted)' }}>
                {subtitle}
              </div>
            )}
          </div>
          <button className="sh-btn sh-btn-sm shrink-0" onClick={onClose} aria-label="关闭">
            <X size={14} />
          </button>
        </div>
        <div className="p-5 overflow-y-auto flex-1 flex flex-col gap-3.5">{children}</div>
        {footer && (
          <div
            className="px-5 py-3 border-t flex justify-end gap-2 shrink-0"
            style={{ borderColor: 'var(--border)' }}
          >
            {footer}
          </div>
        )}
      </div>
    </div>
  );
}

export const Drawer = Modal;

export function ConfirmDialog({
  open,
  title,
  description,
  confirmText = '确认修改',
  cancelText = '取消',
  danger = false,
  busy = false,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  title: string;
  description: string;
  confirmText?: string;
  cancelText?: string;
  danger?: boolean;
  busy?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const titleId = useId();
  useEffect(() => {
    if (!open) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !busy) onCancel();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, busy, onCancel]);

  if (!open) return null;
  return (
    <div
      className="fixed inset-0 z-[70] flex items-center justify-center bg-black/65 backdrop-blur-[3px] p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onCancel();
      }}
    >
      <div
        role="alertdialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="w-full max-w-[420px] rounded-xl border p-5 shadow-2xl flex flex-col gap-3.5"
        style={{ background: 'var(--bg-elevated)', borderColor: 'var(--border-strong)' }}
      >
        <div className="flex items-start gap-3">
          <div
            className="w-9 h-9 rounded-lg flex items-center justify-center shrink-0 border"
            style={{
              background: danger ? 'var(--red-soft)' : 'var(--amber-soft)',
              color: danger ? 'var(--red)' : 'var(--amber)',
              borderColor: danger ? 'rgba(239,68,68,0.3)' : 'rgba(245,158,11,0.3)',
            }}
          >
            <AlertTriangle size={18} />
          </div>
          <div className="flex-1 min-w-0">
            <div id={titleId} className="font-bold text-sm">
              {title}
            </div>
            <p className="text-xs mt-1 leading-relaxed" style={{ color: 'var(--text-muted)' }}>
              {description}
            </p>
          </div>
        </div>
        <div className="flex justify-end gap-2 pt-2 border-t" style={{ borderColor: 'var(--border)' }}>
          <button type="button" className="sh-btn sh-btn-sm" disabled={busy} onClick={onCancel}>
            {cancelText}
          </button>
          <button
            type="button"
            className={`sh-btn sh-btn-sm ${danger ? 'sh-btn-danger' : 'sh-btn-primary'}`}
            disabled={busy}
            onClick={onConfirm}
          >
            {busy ? '处理中…' : confirmText}
          </button>
        </div>
      </div>
    </div>
  );
}

export function SyncJobProgressBar({ progress }: { progress?: SyncJobProgress }) {
  if (!progress) return null;
  const pct = Math.max(0, Math.min(100, progress.percent || 0));
  const hasBytes = (progress.bytes_total ?? 0) > 0;
  const hasItems = (progress.total_items ?? 0) > 0;
  return (
    <div className="w-full flex flex-col gap-1 pt-1.5 pl-0.5 text-[11px]">
      <div className="flex items-center gap-2 flex-wrap">
        <Pill tone="cyan">{progress.stage || '执行中'}</Pill>
        {progress.current_item && (
          <span className="font-mono truncate max-w-[340px]" title={progress.current_item} style={{ color: 'var(--text-primary)' }}>
            {progress.current_item}
          </span>
        )}
        <div className="ml-auto flex items-center gap-2.5 font-mono" style={{ color: 'var(--text-muted)' }}>
          {hasItems && <span>产物 {progress.done_items ?? 0}/{progress.total_items}</span>}
          {hasBytes && (
            <span>
              {formatBytes(progress.bytes_done ?? 0)} / {formatBytes(progress.bytes_total ?? 0)}
            </span>
          )}
          {(progress.speed_bps ?? 0) > 0 && (
            <span style={{ color: 'var(--cyan)' }}>{formatBytes(progress.speed_bps ?? 0)}/s</span>
          )}
          {(hasBytes || hasItems || pct > 0) && <strong style={{ color: 'var(--text-primary)' }}>{pct}%</strong>}
        </div>
      </div>
      <div className="h-1.5 rounded-full overflow-hidden" style={{ background: 'var(--bg-hover)' }}>
        <div
          className="h-full rounded-full transition-all duration-300"
          style={{
            width: `${hasBytes || hasItems || pct > 0 ? Math.max(3, pct) : 25}%`,
            background: 'linear-gradient(90deg, #6366f1, #06b6d4)',
          }}
        />
      </div>
    </div>
  );
}
