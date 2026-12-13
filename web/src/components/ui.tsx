import React, { useEffect, useId, useState } from 'react';
import { safeImageURL } from '../lib/utils';
import type { SyncJobItem } from '../types/shiphub';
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

export function Drawer({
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
      className="fixed inset-0 z-50 flex justify-end bg-black/60 backdrop-blur-[3px]"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="w-[640px] max-w-[95vw] h-full flex flex-col border-l shadow-2xl"
        style={{ background: 'var(--bg-elevated)', borderColor: 'var(--border)' }}
      >
        <div
          className="px-5 py-4 border-b flex items-center justify-between gap-3"
          style={{ borderColor: 'var(--border)' }}
        >
          <div>
            <div id={titleId} className="font-bold text-[15px]">{title}</div>
            {subtitle && (
              <div className="text-xs mt-0.5" style={{ color: 'var(--text-muted)' }}>
                {subtitle}
              </div>
            )}
          </div>
          <button className="sh-btn sh-btn-sm" onClick={onClose} aria-label="关闭">
            <X size={14} />
          </button>
        </div>
        <div className="p-5 overflow-y-auto flex-1 flex flex-col gap-3.5">{children}</div>
        {footer && (
          <div
            className="px-5 py-3 border-t flex justify-end gap-2"
            style={{ borderColor: 'var(--border)' }}
          >
            {footer}
          </div>
        )}
      </div>
    </div>
  );
}
