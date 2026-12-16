import React, { useMemo, useState } from 'react';
import { Check, Copy, ListTree } from 'lucide-react';

export interface MarkdownHeading {
  level: number;
  text: string;
  id: string;
}

type Align = 'left' | 'center' | 'right';

type Block =
  | { type: 'heading'; level: number; text: string; id: string }
  | { type: 'code'; lang: string; content: string }
  | { type: 'hr' }
  | { type: 'blockquote'; lines: string[]; alert?: 'NOTE' | 'TIP' | 'IMPORTANT' | 'WARNING' | 'CAUTION' }
  | { type: 'table'; headers: string[]; aligns: Align[]; rows: string[][] }
  | { type: 'list'; ordered: boolean; items: { text: string; checked?: boolean; indent: number }[] }
  | { type: 'paragraph'; text: string };

function slugify(text: string, seen: Map<string, number>): string {
  const base = text
    .toLowerCase()
    .replace(/[`*_~[\]()]/g, '')
    .replace(/[^\p{L}\p{N}\s-]/gu, '')
    .trim()
    .replace(/\s+/g, '-') || 'section';
  const count = seen.get(base) ?? 0;
  seen.set(base, count + 1);
  return count === 0 ? base : `${base}-${count}`;
}

function splitTableRow(line: string): string[] {
  let trimmed = line.trim();
  if (trimmed.startsWith('|')) trimmed = trimmed.slice(1);
  if (trimmed.endsWith('|')) trimmed = trimmed.slice(0, -1);
  const cells: string[] = [];
  let cur = '';
  let inCode = false;
  for (let i = 0; i < trimmed.length; i++) {
    const ch = trimmed[i];
    if (ch === '\\' && i + 1 < trimmed.length && trimmed[i + 1] === '|') {
      cur += '|';
      i++;
      continue;
    }
    if (ch === '`') {
      inCode = !inCode;
      cur += ch;
      continue;
    }
    if (ch === '|' && !inCode) {
      cells.push(cur.trim());
      cur = '';
      continue;
    }
    cur += ch;
  }
  cells.push(cur.trim());
  return cells;
}

function isTableSeparator(line: string): Align[] | null {
  const trimmed = line.trim();
  if (!trimmed.includes('|') || !trimmed.includes('-')) return null;
  const cells = splitTableRow(trimmed);
  if (cells.length === 0) return null;
  const aligns: Align[] = [];
  for (const cell of cells) {
    if (!/^:?-{3,}:?$/.test(cell)) return null;
    if (cell.startsWith(':') && cell.endsWith(':')) aligns.push('center');
    else if (cell.endsWith(':')) aligns.push('right');
    else aligns.push('left');
  }
  return aligns;
}

function isBlockStart(lines: string[], idx: number): boolean {
  const line = lines[idx];
  const trimmed = line.trim();
  if (!trimmed) return true;
  if (/^#{1,6}\s+/.test(trimmed)) return true;
  if (/^(`{3,}|~{3,})/.test(trimmed)) return true;
  if (/^(\*{3,}|-{3,}|_{3,})$/.test(trimmed)) return true;
  if (/^>\s?/.test(trimmed)) return true;
  if (/^\s*([-*+]|\d+\.)\s+/.test(line)) return true;
  if (idx + 1 < lines.length && trimmed.includes('|') && isTableSeparator(lines[idx + 1]) !== null) return true;
  return false;
}

function parseMarkdown(source: string): { blocks: Block[]; headings: MarkdownHeading[] } {
  const lines = source.replace(/\r\n/g, '\n').split('\n');
  const blocks: Block[] = [];
  const headings: MarkdownHeading[] = [];
  const seenSlugs = new Map<string, number>();

  let i = 0;
  while (i < lines.length) {
    const raw = lines[i];
    const trimmed = raw.trim();

    if (!trimmed) {
      i++;
      continue;
    }

    // Fenced code block
    const fence = trimmed.match(/^(`{3,}|~{3,})(.*)$/);
    if (fence) {
      const marker = fence[1];
      const lang = fence[2].trim().split(/\s+/)[0] ?? '';
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !lines[i].trim().startsWith(marker)) {
        codeLines.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      blocks.push({ type: 'code', lang, content: codeLines.join('\n') });
      continue;
    }

    // Heading
    const heading = trimmed.match(/^(#{1,6})\s+(.+?)\s*#*$/);
    if (heading) {
      const level = heading[1].length;
      const text = heading[2].trim();
      const id = slugify(text, seenSlugs);
      headings.push({ level, text, id });
      blocks.push({ type: 'heading', level, text, id });
      i++;
      continue;
    }

    // Horizontal rule
    if (/^(\*{3,}|-{3,}|_{3,})$/.test(trimmed)) {
      blocks.push({ type: 'hr' });
      i++;
      continue;
    }

    // GFM Table
    if (i + 1 < lines.length && trimmed.includes('|')) {
      const aligns = isTableSeparator(lines[i + 1]);
      if (aligns) {
        const headers = splitTableRow(raw);
        i += 2;
        const rows: string[][] = [];
        while (i < lines.length && lines[i].trim() !== '' && lines[i].includes('|')) {
          rows.push(splitTableRow(lines[i]));
          i++;
        }
        blocks.push({ type: 'table', headers, aligns, rows });
        continue;
      }
    }

    // Blockquote / GitHub Alert
    if (/^>\s?/.test(trimmed)) {
      const qLines: string[] = [];
      while (i < lines.length && /^>\s?/.test(lines[i].trim())) {
        qLines.push(lines[i].trim().replace(/^>\s?/, ''));
        i++;
      }
      let alert: 'NOTE' | 'TIP' | 'IMPORTANT' | 'WARNING' | 'CAUTION' | undefined;
      const alertMatch = qLines[0]?.match(/^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]$/i);
      if (alertMatch) {
        alert = alertMatch[1].toUpperCase() as typeof alert;
        qLines.shift();
      }
      blocks.push({ type: 'blockquote', lines: qLines, alert });
      continue;
    }

    // Lists (unordered / ordered / task lists)
    const ulMatch = raw.match(/^(\s*)[-*+]\s+(.*)$/);
    const olMatch = raw.match(/^(\s*)\d+\.\s+(.*)$/);
    if (ulMatch || olMatch) {
      const ordered = Boolean(olMatch);
      const items: { text: string; checked?: boolean; indent: number }[] = [];
      while (i < lines.length) {
        const m = ordered
          ? lines[i].match(/^(\s*)\d+\.\s+(.*)$/)
          : lines[i].match(/^(\s*)[-*+]\s+(.*)$/);
        if (!m) break;
        const indent = Math.floor(m[1].length / 2);
        let text = m[2];
        let checked: boolean | undefined;
        const task = text.match(/^\[([ xX])\]\s+(.*)$/);
        if (task) {
          checked = task[1].toLowerCase() === 'x';
          text = task[2];
        }
        items.push({ text, checked, indent });
        i++;
      }
      blocks.push({ type: 'list', ordered, items });
      continue;
    }

    // Paragraph
    const para: string[] = [trimmed];
    i++;
    while (i < lines.length && !isBlockStart(lines, i)) {
      para.push(lines[i].trim());
      i++;
    }
    blocks.push({ type: 'paragraph', text: para.join(' ') });
  }

  return { blocks, headings };
}

function isSafeHref(href: string): boolean {
  const trimmed = href.trim().toLowerCase();
  if (!trimmed) return false;
  if (trimmed.startsWith('javascript:') || trimmed.startsWith('data:') || trimmed.startsWith('vbscript:')) return false;
  return true;
}

function renderInline(
  text: string,
  onNavigateLink?: (href: string) => boolean,
  keyPrefix = '',
): React.ReactNode[] {
  const nodes: React.ReactNode[] = [];
  // Match inline code, image, link, bold, strikethrough, italic
  const pattern = /(`[^`]+`|!\[[^\]]*\]\([^)]+\)|\[[^\]]+\]\([^)]+\)|\*\*[^*]+\*\*|__[^_]+__|~~[^~]+~~|\*[^*\n]+\*)/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let idx = 0;

  while ((match = pattern.exec(text)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }
    const token = match[0];
    const key = `${keyPrefix}-${idx++}`;

    if (token.startsWith('`') && token.endsWith('`')) {
      nodes.push(<code key={key} className="sh-md-inline-code">{token.slice(1, -1)}</code>);
    } else if (token.startsWith('![')) {
      const m = token.match(/^!\[([^\]]*)\]\(([^)]+)\)$/);
      if (m && isSafeHref(m[2])) {
        nodes.push(<img key={key} src={m[2].trim()} alt={m[1]} className="max-w-full rounded-lg my-2 border" style={{ borderColor: 'var(--border)' }} />);
      } else {
        nodes.push(token);
      }
    } else if (token.startsWith('[')) {
      const m = token.match(/^\[([^\]]+)\]\(([^)]+)\)$/);
      if (m && isSafeHref(m[2])) {
        const label = m[1];
        const href = m[2].trim();
        const isExternal = /^https?:\/\//i.test(href);
        const isAnchor = href.startsWith('#');
        nodes.push(
          <a
            key={key}
            href={href}
            target={isExternal ? '_blank' : undefined}
            rel={isExternal ? 'noreferrer noopener' : undefined}
            className="sh-md-link"
            onClick={(e) => {
              if (isAnchor) {
                e.preventDefault();
                const targetEl = document.getElementById(href.slice(1));
                targetEl?.scrollIntoView({ behavior: 'smooth', block: 'start' });
                return;
              }
              if (!isExternal && onNavigateLink && onNavigateLink(href)) {
                e.preventDefault();
              } else if (!isExternal) {
                e.preventDefault();
              }
            }}
          >
            {renderInline(label, onNavigateLink, `${key}-l`)}
          </a>,
        );
      } else {
        nodes.push(token);
      }
    } else if ((token.startsWith('**') && token.endsWith('**')) || (token.startsWith('__') && token.endsWith('__'))) {
      nodes.push(<strong key={key}>{renderInline(token.slice(2, -2), onNavigateLink, `${key}-b`)}</strong>);
    } else if (token.startsWith('~~') && token.endsWith('~~')) {
      nodes.push(<del key={key} className="opacity-70">{renderInline(token.slice(2, -2), onNavigateLink, `${key}-s`)}</del>);
    } else if (token.startsWith('*') && token.endsWith('*')) {
      nodes.push(<em key={key}>{renderInline(token.slice(1, -1), onNavigateLink, `${key}-i`)}</em>);
    } else {
      nodes.push(token);
    }
    lastIndex = match.index + token.length;
  }

  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }
  return nodes;
}

function CodeBlock({ lang, content }: { lang: string; content: string }) {
  const [copied, setCopied] = useState(false);

  async function copyCode() {
    try {
      await navigator.clipboard.writeText(content);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      /* ignore clipboard error */
    }
  }

  return (
    <div className="sh-md-codeblock">
      <div className="sh-md-codebar">
        <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>{lang || 'text'}</span>
        <button type="button" className="sh-btn sh-btn-sm py-0.5 px-2 text-[11px]" onClick={() => void copyCode()}>
          {copied ? <><Check size={11} /> 已复制</> : <><Copy size={11} /> 复制</>}
        </button>
      </div>
      <pre className="sh-md-pre"><code>{content}</code></pre>
    </div>
  );
}

const ALERT_META: Record<string, { label: string; color: string; bg: string }> = {
  NOTE: { label: '说明', color: 'var(--cyan)', bg: 'var(--cyan-soft)' },
  TIP: { label: '提示', color: 'var(--green)', bg: 'var(--green-soft)' },
  IMPORTANT: { label: '重要', color: 'var(--purple)', bg: 'var(--purple-soft)' },
  WARNING: { label: '注意', color: 'var(--amber)', bg: 'var(--amber-soft)' },
  CAUTION: { label: '警告', color: 'var(--red)', bg: 'var(--red-soft)' },
};

export function MarkdownViewer({
  content,
  onNavigateLink,
}: {
  content: string;
  onNavigateLink?: (href: string) => boolean;
}) {
  const { blocks, headings } = useMemo(() => parseMarkdown(content), [content]);
  const [showToc, setShowToc] = useState(false);

  return (
    <div className="flex flex-col gap-3 min-w-0">
      {headings.length >= 3 && (
        <div className="rounded-lg border px-3 py-2 text-xs" style={{ borderColor: 'var(--border)', background: 'var(--bg-input)' }}>
          <button
            type="button"
            className="flex items-center gap-1.5 font-semibold cursor-pointer w-full text-left"
            onClick={() => setShowToc((v) => !v)}
          >
            <ListTree size={13} style={{ color: 'var(--accent)' }} />
            <span>目录大纲（{headings.length}）</span>
            <span className="ml-auto text-[11px] font-normal" style={{ color: 'var(--text-muted)' }}>
              {showToc ? '收起' : '展开'}
            </span>
          </button>
          {showToc && (
            <nav className="mt-2 pt-2 border-t flex flex-col gap-1 max-h-48 overflow-y-auto" style={{ borderColor: 'var(--border)' }}>
              {headings.map((h) => (
                <a
                  key={h.id}
                  href={`#${h.id}`}
                  className="hover:underline truncate"
                  style={{
                    paddingLeft: `${Math.max(0, h.level - 1) * 12}px`,
                    color: h.level <= 2 ? 'var(--text)' : 'var(--text-muted)',
                  }}
                  onClick={(e) => {
                    e.preventDefault();
                    document.getElementById(h.id)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
                  }}
                >
                  {h.text}
                </a>
              ))}
            </nav>
          )}
        </div>
      )}

      <article className="sh-md">
        {blocks.map((block, idx) => {
          switch (block.type) {
            case 'heading': {
              const Tag = (`h${block.level}` as 'h1' | 'h2' | 'h3' | 'h4' | 'h5' | 'h6');
              return (
                <Tag key={idx} id={block.id} className={`sh-md-h${block.level}`}>
                  {renderInline(block.text, onNavigateLink, `h${idx}`)}
                </Tag>
              );
            }
            case 'hr':
              return <hr key={idx} className="sh-md-hr" />;
            case 'code':
              return <CodeBlock key={idx} lang={block.lang} content={block.content} />;
            case 'blockquote': {
              const meta = block.alert ? ALERT_META[block.alert] : null;
              return (
                <blockquote
                  key={idx}
                  className="sh-md-quote"
                  style={meta ? { borderLeftColor: meta.color, background: meta.bg } : undefined}
                >
                  {meta && <div className="font-semibold text-xs mb-1" style={{ color: meta.color }}>{meta.label}</div>}
                  {block.lines.map((line, li) => (
                    <p key={li} className="my-1 first:mt-0 last:mb-0">{renderInline(line, onNavigateLink, `q${idx}-${li}`)}</p>
                  ))}
                </blockquote>
              );
            }
            case 'table':
              return (
                <div key={idx} className="sh-md-table-wrap">
                  <table className="sh-md-table">
                    <thead>
                      <tr>
                        {block.headers.map((h, ci) => (
                          <th key={ci} style={{ textAlign: block.aligns[ci] ?? 'left' }}>
                            {renderInline(h, onNavigateLink, `th${idx}-${ci}`)}
                          </th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {block.rows.map((row, ri) => (
                        <tr key={ri}>
                          {block.headers.map((_, ci) => (
                            <td key={ci} style={{ textAlign: block.aligns[ci] ?? 'left' }}>
                              {renderInline(row[ci] ?? '', onNavigateLink, `td${idx}-${ri}-${ci}`)}
                            </td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              );
            case 'list': {
              const ListTag = block.ordered ? 'ol' : 'ul';
              return (
                <ListTag key={idx} className={block.ordered ? 'sh-md-ol' : 'sh-md-ul'}>
                  {block.items.map((item, li) => (
                    <li
                      key={li}
                      style={{ marginLeft: item.indent > 0 ? `${item.indent * 16}px` : undefined }}
                      className={item.checked !== undefined ? 'list-none flex items-start gap-2' : undefined}
                    >
                      {item.checked !== undefined && (
                        <input type="checkbox" readOnly checked={item.checked} className="mt-1 accent-indigo-500" />
                      )}
                      <span>{renderInline(item.text, onNavigateLink, `li${idx}-${li}`)}</span>
                    </li>
                  ))}
                </ListTag>
              );
            }
            case 'paragraph':
              return <p key={idx} className="sh-md-p">{renderInline(block.text, onNavigateLink, `p${idx}`)}</p>;
          }
        })}
      </article>
    </div>
  );
}
