import { useCallback, useState } from 'react';
import { apiClient, errorText, formatResponse, publicApp } from '../api/client';
import { useResource } from '../api/useResource';
import { ConfirmDialog, Pill, ResourceNotice } from '../components/ui';
import { formatTime } from '../lib/utils';
import type { AppItem, RemoteConfigItem } from '../types/shiphub';

export function RemoteConfigView({ apps, configs, mock, onSaveConfig, onNotify }: {
  apps: AppItem[];
  configs: Record<string, RemoteConfigItem>;
  mock: boolean;
  onSaveConfig: (appId: string, data: Record<string, unknown>) => Promise<RemoteConfigItem>;
  onNotify: (message: string, error?: boolean) => void;
}) {
  const [selected, setSelected] = useState('');
  const app = apps.find((item) => item.id === selected) ?? apps[0];
  return <div className="flex flex-col gap-3.5">
    <div className="sh-card flex items-center justify-between gap-2">
      <strong>远程配置与功能开关</strong>
      <select aria-label="远程配置应用" className="sh-select font-mono" value={app?.id ?? ''} disabled={!app} onChange={(e) => setSelected(e.target.value)}>
        {!app && <option value="">暂无应用</option>}
        {apps.map((item) => <option key={item.id} value={item.id}>{item.name} ({item.id})</option>)}
      </select>
    </div>
    {app && <ConfigEditor key={app.id} app={app} mock={mock} mockConfig={configs[app.id]} onSaveConfig={onSaveConfig} onNotify={onNotify} />}
  </div>;
}

function ConfigEditor({ app, mock, mockConfig, onSaveConfig, onNotify }: {
  app: AppItem;
  mock: boolean;
  mockConfig?: RemoteConfigItem;
  onSaveConfig: (appId: string, data: Record<string, unknown>) => Promise<RemoteConfigItem>;
  onNotify: (message: string, error?: boolean) => void;
}) {
  const read = useCallback((signal: AbortSignal) => apiClient.config(app.id, signal), [app.id]);
  const resource = useResource(mock ? null : app.id, read);
  const [saved, setSaved] = useState<RemoteConfigItem>();
  const current = saved ?? (mock ? mockConfig : resource.data);
  const [draft, setDraft] = useState<string>();
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const [confirmSave, setConfirmSave] = useState(false);
  const [ifNoneMatch, setIfNoneMatch] = useState('');
  const [probeResult, setProbeResult] = useState('');
  const [probing, setProbing] = useState(false);
  const text = draft ?? JSON.stringify(current?.data ?? {}, null, 2);
  const enabled = mock || app.enabled && !!app.modules?.remote_config;

  function parse(): Record<string, unknown> {
    const data: unknown = JSON.parse(text);
    if (data === null || typeof data !== 'object' || Array.isArray(data)) throw new Error('远程配置必须是 JSON 对象');
    return data as Record<string, unknown>;
  }

  function requestSave() {
    try {
      parse();
      setError('');
      setConfirmSave(true);
    } catch (err) {
      const msg = errorText(err);
      setError(msg);
      onNotify(`JSON 校验失败：${msg}`, true);
    }
  }

  async function save() {
    setSaving(true);
    setError('');
    try {
      const result = await onSaveConfig(app.id, parse());
      setSaved(result);
      setDraft(undefined);
      setProbeResult('');
      setConfirmSave(false);
      onNotify(`已发布 ${app.id} 远程配置 v${result.version}（新 ETag: ${result.etag}）`);
    } catch (error) {
      const msg = errorText(error);
      setError(msg);
      setConfirmSave(false);
      onNotify(`保存远程配置失败：${msg}`, true);
    } finally {
      setSaving(false);
    }
  }

  async function probe() {
    setProbing(true);
    try {
      if (!mock) setProbeResult(formatResponse(await apiClient.publicConfig(app.id, ifNoneMatch.trim())));
      else if (ifNoneMatch.trim() && ifNoneMatch.trim() === current?.etag) setProbeResult(`Mock · HTTP 304 Not Modified\nETag: ${current.etag}`);
      else setProbeResult(`Mock · HTTP 200 OK\nETag: ${current?.etag ?? '—'}\n\n${JSON.stringify(current?.data ?? {}, null, 2)}`);
    } catch (error) {
      setProbeResult(errorText(error));
    } finally {
      setProbing(false);
    }
  }

  return <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
    <div className="sh-card lg:col-span-7 flex flex-col gap-3">
      <ResourceNotice loading={resource.loading && !current} error={resource.error} retry={resource.reload} />
      {current && <div className="flex flex-wrap items-center gap-2 text-xs">
        <Pill tone="accent" mono>v{current.version}</Pill><Pill tone="cyan" mono>ETag: {current.etag}</Pill>
        <span>更新于 {formatTime(current.updated_at)}</span>
      </div>}
      <textarea aria-label="远程配置 JSON" className="sh-textarea font-mono text-xs" rows={15} value={text}
        disabled={saving || (!mock && !current)} onChange={(e) => { setDraft(e.target.value); setError(''); }} />
      <ResourceNotice error={error} />
      <div className="flex justify-end gap-2">
        <button className="sh-btn sh-btn-sm" disabled={saving || (!mock && !current)} onClick={() => {
          try { setDraft(JSON.stringify(parse(), null, 2)); setError(''); onNotify('JSON 格式化完成'); } catch (error) { setError(errorText(error)); }
        }}>格式化 JSON</button>
        <button className="sh-btn sh-btn-primary sh-btn-sm" disabled={saving || (!mock && !current)} onClick={requestSave}>
          {saving ? '正在保存…' : '保存并发布新 ETag'}
        </button>
      </div>
      <ConfirmDialog
        open={confirmSave}
        title={`确认发布「${app.name} (${app.id})」的远程配置？`}
        description="保存后版本号将自动递增并生成新的 ETag，客户端下次轮询将立即拉取到最新配置。"
        confirmText="确认发布"
        busy={saving}
        onCancel={() => setConfirmSave(false)}
        onConfirm={() => void save()}
      />
    </div>
    <div className="sh-card lg:col-span-5 flex flex-col gap-3">
      <strong className="text-sm">ETag 条件请求</strong>
      <code className="font-mono text-xs">GET {publicApp(app.id)}/config</code>
      {!enabled && <p className="text-xs" style={{ color: 'var(--text-muted)' }}>应用或公开远程配置模块已停用。</p>}
      <label className="text-xs" htmlFor="config-etag">If-None-Match</label>
      <div className="flex flex-wrap items-center gap-2">
        <input id="config-etag" className="sh-input font-mono flex-1" value={ifNoneMatch} onChange={(e) => setIfNoneMatch(e.target.value)} placeholder="留空发送普通 GET" />
        <button className="sh-btn sh-btn-sm" disabled={!current} onClick={() => setIfNoneMatch(current?.etag ?? '')}>填入当前 ETag</button>
      </div>
      <button className="sh-btn sh-btn-sm self-start" disabled={!enabled || probing || saving} onClick={probe}>{probing ? '请求中…' : '发送请求'}</button>
      <pre aria-live="polite" className="sh-code flex-1 min-h-[200px]">{probeResult || '发送请求后查看 HTTP 状态和响应。'}</pre>
    </div>
  </div>;
}
