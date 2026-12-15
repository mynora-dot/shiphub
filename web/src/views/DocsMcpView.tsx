import { useCallback, useState } from 'react';
import { BookOpen, Code2, Copy, ExternalLink, Eye, Maximize2, Search, Terminal, X } from 'lucide-react';
import { apiClient } from '../api/client';
import { useResource } from '../api/useResource';
import { Pill, ResourceNotice } from '../components/ui';
import { formatTime } from '../lib/utils';
import type { DocFileRef, DocProject } from '../types/shiphub';

const docKey = (doc: DocFileRef) => `${doc.project_id}:${doc.path}`;
const isHTMLPath = (p?: string) => !!p && /\.(html?)$/i.test(p);
const entities: Record<string, string> = { '&amp;': '&', '&lt;': '<', '&gt;': '>', '&#34;': '"', '&#39;': "'" };

function HighlightedSnippet({ snippet }: { snippet: string }) {
  let highlighted = false;
  return <>{snippet.split(/(<mark>|<\/mark>)/g).map((part, index) => {
    if (part === '<mark>' || part === '</mark>') {
      highlighted = part === '<mark>';
      return null;
    }
    const text = part.replace(/&(?:amp|lt|gt|#34|#39);/g, (entity) => entities[entity] ?? entity);
    return highlighted ? <mark key={index}>{text}</mark> : text;
  })}</>;
}

export function DocsMcpView({ projects, onOpenDocSources, onOpenMcpConfig, onOpenMcpSandbox }: {
  projects?: DocProject[];
  onOpenDocSources: () => void;
  onOpenMcpConfig: () => void;
  onOpenMcpSandbox: () => void;
}) {
  const [input, setInput] = useState('');
  const [query, setQuery] = useState('');
  const [project, setProject] = useState('');
  const [selected, setSelected] = useState('');
  const [htmlViewMode, setHtmlViewMode] = useState<'preview' | 'source'>('preview');
  const [fullscreenPreview, setFullscreenPreview] = useState(false);

  const loadSearch = useCallback((signal: AbortSignal) => apiClient.searchDocs(query, project, signal), [query, project]);
  const search = useResource(query ? JSON.stringify([query, project]) : null, loadSearch);
  const files: DocFileRef[] | undefined = query ? search.data : projects
    ?.filter((item) => !project || item.project_id === project)
    .flatMap((item) => (item.files ?? []).map((file) => ({ ...file, project_id: item.project_id })));
  const current = files?.find((file) => docKey(file) === selected) ?? files?.[0];
  const currentProject = current?.project_id;
  const currentPath = current?.path;
  const loadContent = useCallback((signal: AbortSignal) => apiClient.docContent({
    project_id: currentProject ?? '', path: currentPath ?? '', title: '',
  }, signal), [currentProject, currentPath]);
  const content = useResource(current ? docKey(current) : null, loadContent);
  const activeDoc = content.data;
  const projectOptions = projects?.map((item) => item.project_id) ?? [];
  const activeIsHTML = isHTMLPath(activeDoc?.path);
  const rawText = activeDoc ? activeDoc.lines.join('\n') : '';

  function openInNewTab() {
    if (!rawText) return;
    const blob = new Blob([rawText], { type: 'text/html;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    window.open(url, '_blank', 'noopener,noreferrer');
    window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
  }

  return <div className="flex flex-col gap-3.5">
    <div className="sh-card flex items-center justify-between gap-3 flex-wrap" style={{ background: 'var(--accent-soft)' }}>
      <div><strong className="text-sm">远程 MCP Server</strong> <Pill tone="cyan">Streamable HTTP + SSE</Pill>
        <div className="text-xs mt-1 font-mono">{`${window.location.origin}/mcp`}</div>
      </div>
      <div className="flex items-center gap-2 flex-wrap">
        <button className="sh-btn sh-btn-sm" onClick={onOpenDocSources}><BookOpen size={12} /> 文档仓库源</button>
        <button className="sh-btn sh-btn-sm" onClick={onOpenMcpConfig}><Copy size={12} /> AI 工具配置</button>
        <button className="sh-btn sh-btn-primary sh-btn-sm" onClick={onOpenMcpSandbox}><Terminal size={12} /> MCP 联调沙盒</button>
      </div>
    </div>
    <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5 min-h-[480px]">
      <div className="sh-card lg:col-span-4 flex flex-col gap-2">
        <form className="flex gap-2" onSubmit={(event) => {
          event.preventDefault();
          if (input.trim() === query) search.reload();
          setQuery(input.trim());
          setSelected('');
        }}>
          <input aria-label="全文检索关键词" className="sh-input flex-1 min-w-0" placeholder="FTS5 全文检索（支持 MD / HTML）" maxLength={128}
            value={input} onChange={(e) => setInput(e.target.value)} />
          <button className="sh-btn sh-btn-sm"><Search size={13} /> 搜索</button>
        </form>
        <select aria-label="文档项目" className="sh-select" value={project} onChange={(e) => { setProject(e.target.value); setSelected(''); }}>
          <option value="">全部项目</option>{projectOptions.map((id) => <option key={id} value={id}>{id}</option>)}
        </select>
        {query && <button className="sh-btn sh-btn-sm self-start" onClick={() => { setInput(''); setQuery(''); setSelected(''); }}>清除搜索</button>}
        <ResourceNotice loading={search.loading} error={search.error} retry={search.reload} />
        {files?.length === 0 && <p className="text-xs py-2" style={{ color: 'var(--text-muted)' }}>{query ? '没有匹配的文档' : '暂无已索引文档，可先同步文档仓库。'}</p>}
        <div className="flex flex-col gap-1 max-h-[560px] overflow-y-auto">
          {files?.map((file) => {
            const id = docKey(file);
            const active = current && docKey(current) === id;
            const html = isHTMLPath(file.path);
            return <button key={id} className="text-left p-2.5 rounded-lg border cursor-pointer" onClick={() => { setSelected(id); setHtmlViewMode('preview'); }}
              style={{ background: active ? 'var(--accent-soft)' : 'transparent', borderColor: active ? 'var(--accent)' : 'transparent' }}>
              <div className="flex items-center gap-1.5 flex-wrap">
                <Pill mono>{file.project_id}</Pill>
                {html && <Pill tone="purple">HTML 原型</Pill>}
              </div>
              <div className="font-semibold text-xs mt-1">{file.title}</div>
              <div className="font-mono text-xs break-all" style={{ color: 'var(--text-muted)' }}>{file.path}</div>
              {file.snippet && <p className="text-xs mt-1 line-clamp-3"><HighlightedSnippet snippet={file.snippet} /></p>}
            </button>;
          })}
        </div>
      </div>
      <div className="sh-card lg:col-span-8 min-w-0 flex flex-col">
        <ResourceNotice loading={content.loading} error={content.error} retry={content.reload} />
        {activeDoc && <>
          <div className="flex flex-wrap items-center gap-2 pb-3 mb-3 border-b text-xs" style={{ borderColor: 'var(--border)' }}>
            <Pill tone="accent" mono>{activeDoc.project_id}</Pill>
            {activeIsHTML && <Pill tone="purple">HTML 原型</Pill>}
            <span className="font-mono">{activeDoc.path}</span>
            <span style={{ color: 'var(--text-muted)' }}>{activeDoc.commit_sha.slice(0, 12)} · {activeDoc.lines.length} 行 · {formatTime(activeDoc.updated_at)}</span>
            {activeIsHTML && (
              <div className="ml-auto flex items-center gap-1.5 flex-wrap">
                <button className={`sh-btn sh-btn-sm ${htmlViewMode === 'preview' ? 'sh-btn-primary' : ''}`} onClick={() => setHtmlViewMode('preview')}>
                  <Eye size={12} /> 原型预览
                </button>
                <button className={`sh-btn sh-btn-sm ${htmlViewMode === 'source' ? 'sh-btn-primary' : ''}`} onClick={() => setHtmlViewMode('source')}>
                  <Code2 size={12} /> 查看源码
                </button>
                <button className="sh-btn sh-btn-sm" onClick={() => setFullscreenPreview(true)} title="全屏弹窗预览">
                  <Maximize2 size={12} /> 全屏
                </button>
                <button className="sh-btn sh-btn-sm" onClick={openInNewTab} title="在新标签页打开">
                  <ExternalLink size={12} /> 新窗口
                </button>
              </div>
            )}
          </div>
          {activeIsHTML && htmlViewMode === 'preview' ? (
            <div className="flex-1 flex flex-col gap-2 min-h-[540px]">
              <iframe
                key={`${activeDoc.project_id}:${activeDoc.path}:${activeDoc.commit_sha}`}
                title={activeDoc.title || activeDoc.path}
                srcDoc={rawText}
                sandbox="allow-scripts allow-forms allow-modals allow-popups"
                className="w-full flex-1 min-h-[540px] rounded-xl border bg-white"
                style={{ borderColor: 'var(--border)' }}
              />
              <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                已在安全隔离沙盒中运行 HTML 与 JavaScript（无法访问管理后台 Cookie 与 API）。
              </p>
            </div>
          ) : (
            <pre className="sh-code whitespace-pre-wrap break-words flex-1">{rawText}</pre>
          )}
        </>}
        {!current && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>选择文档或 HTML 原型图查看正文与交互预览。</p>}
      </div>
    </div>

    {fullscreenPreview && activeDoc && activeIsHTML && (
      <div
        className="fixed inset-0 z-[75] flex items-center justify-center bg-black/75 backdrop-blur-[3px] p-4"
        onClick={(e) => { if (e.target === e.currentTarget) setFullscreenPreview(false); }}
      >
        <div
          role="dialog"
          aria-modal="true"
          className="w-[95vw] h-[92vh] rounded-2xl border shadow-2xl flex flex-col overflow-hidden"
          style={{ background: 'var(--bg-elevated)', borderColor: 'var(--border-strong)' }}
        >
          <div className="px-4 py-3 border-b flex items-center justify-between gap-2" style={{ borderColor: 'var(--border)' }}>
            <div className="flex items-center gap-2 min-w-0 text-xs">
              <Pill tone="purple">HTML 原型预览</Pill>
              <strong className="truncate">{activeDoc.title || activeDoc.path}</strong>
              <span className="font-mono truncate" style={{ color: 'var(--text-muted)' }}>{activeDoc.path}</span>
            </div>
            <div className="flex items-center gap-1.5 shrink-0">
              <button className="sh-btn sh-btn-sm" onClick={openInNewTab}><ExternalLink size={12} /> 新窗口打开</button>
              <button className="sh-btn sh-btn-sm" onClick={() => setFullscreenPreview(false)} aria-label="关闭"><X size={14} /></button>
            </div>
          </div>
          <iframe
            title={`fullscreen-${activeDoc.path}`}
            srcDoc={rawText}
            sandbox="allow-scripts allow-forms allow-modals allow-popups"
            className="w-full flex-1 bg-white"
          />
        </div>
      </div>
    )}
  </div>;
}
