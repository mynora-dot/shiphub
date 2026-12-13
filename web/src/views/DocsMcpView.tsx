import { useCallback, useState } from 'react';
import { BookOpen, Copy, Search, Terminal } from 'lucide-react';
import { apiClient } from '../api/client';
import { useResource } from '../api/useResource';
import { Pill, ResourceNotice } from '../components/ui';
import { formatTime } from '../lib/utils';
import type { DocFileItem, DocFileRef, DocProject } from '../types/shiphub';

const docKey = (doc: DocFileRef) => `${doc.project_id}:${doc.path}`;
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

export function DocsMcpView({ projects, mockDocs, mock, onOpenDocSources, onOpenMcpConfig, onOpenMcpSandbox }: {
  projects?: DocProject[];
  mockDocs: DocFileItem[];
  mock: boolean;
  onOpenDocSources: () => void;
  onOpenMcpConfig: () => void;
  onOpenMcpSandbox: () => void;
}) {
  const [input, setInput] = useState('');
  const [query, setQuery] = useState('');
  const [project, setProject] = useState('');
  const [selected, setSelected] = useState('');
  const loadSearch = useCallback((signal: AbortSignal) => apiClient.searchDocs(query, project, signal), [query, project]);
  const search = useResource(!mock && query ? JSON.stringify([query, project]) : null, loadSearch);
  const mockFiles = mockDocs.filter((doc) => (!project || doc.project_id === project) && (!query ||
    `${doc.title} ${doc.path} ${doc.lines.join(' ')}`.toLowerCase().includes(query.toLowerCase())));
  const files: DocFileRef[] | undefined = mock ? mockFiles : query ? search.data : projects
    ?.filter((item) => !project || item.project_id === project)
    .flatMap((item) => (item.files ?? []).map((file) => ({ ...file, project_id: item.project_id })));
  const current = files?.find((file) => docKey(file) === selected) ?? files?.[0];
  const currentProject = current?.project_id;
  const currentPath = current?.path;
  const loadContent = useCallback((signal: AbortSignal) => apiClient.docContent({
    project_id: currentProject ?? '', path: currentPath ?? '', title: '',
  }, signal), [currentProject, currentPath]);
  const content = useResource(!mock && current ? docKey(current) : null, loadContent);
  const activeDoc = mock ? mockFiles.find((file) => current && docKey(file) === docKey(current)) : content.data;
  const projectOptions = mock ? Array.from(new Set(mockDocs.map((doc) => doc.project_id))) : projects?.map((item) => item.project_id) ?? [];

  return <div className="flex flex-col gap-3.5">
    <div className="sh-card flex items-center justify-between gap-3 flex-wrap" style={{ background: 'var(--accent-soft)' }}>
      <div><strong className="text-sm">远程 MCP Server</strong> <Pill tone="cyan">Streamable HTTP + SSE</Pill>
        <div className="text-xs mt-1 font-mono">{mock ? 'Mock · /mcp' : `${window.location.origin}/mcp`}</div>
      </div>
      <div className="flex items-center gap-2 flex-wrap">
        <button className="sh-btn sh-btn-sm" onClick={onOpenDocSources}><BookOpen size={12} /> 文档仓库源</button>
        <button className="sh-btn sh-btn-sm" onClick={onOpenMcpConfig}><Copy size={12} /> AI 工具配置</button>
        <button className="sh-btn sh-btn-primary sh-btn-sm" onClick={onOpenMcpSandbox}><Terminal size={12} /> MCP 联调沙盒</button>
      </div>
    </div>
    <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5 min-h-[450px]">
      <div className="sh-card lg:col-span-4 flex flex-col gap-2">
        <form className="flex gap-2" onSubmit={(event) => {
          event.preventDefault();
          if (input.trim() === query) search.reload();
          setQuery(input.trim());
          setSelected('');
        }}>
          <input aria-label="全文检索关键词" className="sh-input flex-1 min-w-0" placeholder="FTS5 全文检索" maxLength={128}
            value={input} onChange={(e) => setInput(e.target.value)} />
          <button className="sh-btn sh-btn-sm"><Search size={13} /> 搜索</button>
        </form>
        <select aria-label="文档项目" className="sh-select" value={project} onChange={(e) => { setProject(e.target.value); setSelected(''); }}>
          <option value="">全部项目</option>{projectOptions.map((id) => <option key={id} value={id}>{id}</option>)}
        </select>
        {query && <button className="sh-btn sh-btn-sm self-start" onClick={() => { setInput(''); setQuery(''); setSelected(''); }}>清除搜索</button>}
        <ResourceNotice loading={search.loading} error={search.error} retry={search.reload} />
        {files?.length === 0 && <p className="text-xs py-2" style={{ color: 'var(--text-muted)' }}>{query ? '没有匹配的文档' : '暂无已索引文档，可先同步文档仓库。'}</p>}
        <div className="flex flex-col gap-1 max-h-[520px] overflow-y-auto">
          {files?.map((file) => {
            const id = docKey(file);
            const active = current && docKey(current) === id;
            return <button key={id} className="text-left p-2.5 rounded-lg border cursor-pointer" onClick={() => setSelected(id)}
              style={{ background: active ? 'var(--accent-soft)' : 'transparent', borderColor: active ? 'var(--accent)' : 'transparent' }}>
              <Pill mono>{file.project_id}</Pill>
              <div className="font-semibold text-xs mt-1">{file.title}</div>
              <div className="font-mono text-xs break-all" style={{ color: 'var(--text-muted)' }}>{file.path}</div>
              {file.snippet && <p className="text-xs mt-1 line-clamp-3"><HighlightedSnippet snippet={file.snippet} /></p>}
            </button>;
          })}
        </div>
      </div>
      <div className="sh-card lg:col-span-8 min-w-0">
        <ResourceNotice loading={content.loading} error={content.error} retry={content.reload} />
        {activeDoc && <>
          <div className="flex flex-wrap items-center gap-2 pb-3 mb-3 border-b text-xs" style={{ borderColor: 'var(--border)' }}>
            <Pill tone="accent" mono>{activeDoc.project_id}</Pill><span className="font-mono">{activeDoc.path}</span>
            <span style={{ color: 'var(--text-muted)' }}>{activeDoc.commit_sha.slice(0, 12)} · {activeDoc.lines.length} 行 · {formatTime(activeDoc.updated_at)}</span>
          </div>
          <pre className="sh-code whitespace-pre-wrap break-words">{activeDoc.lines.join('\n')}</pre>
        </>}
        {!current && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>选择文档查看正文。</p>}
      </div>
    </div>
  </div>;
}
