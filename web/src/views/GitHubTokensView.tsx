import { useState } from 'react';
import { KeyRound, Plus, Trash2, Zap, Pencil } from 'lucide-react';
import { ConfirmDialog, Pill, ResourceNotice } from '../components/ui';
import { errorText } from '../api/client';
import type { GitHubTokenInput, GitHubTokenItem, GitHubTokenTestResult } from '../types/shiphub';

interface GitHubTokensViewProps {
  tokens: GitHubTokenItem[];
  envFallbackSet: boolean;
  busy: boolean;
  onCreate: (input: GitHubTokenInput) => Promise<void>;
  onUpdate: (id: string, input: Omit<GitHubTokenInput, 'id'>) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
  onTest: (id: string, repo?: string) => Promise<GitHubTokenTestResult>;
  onNotify: (message: string, error?: boolean) => void;
}

const idPattern = '[a-z0-9][a-z0-9\\-]{1,31}';

export function GitHubTokensView({
  tokens,
  envFallbackSet,
  busy,
  onCreate,
  onUpdate,
  onDelete,
  onTest,
  onNotify,
}: GitHubTokensViewProps) {
  const [formOpen, setFormOpen] = useState(false);
  const [editing, setEditing] = useState<GitHubTokenItem | null>(null);
  const [id, setId] = useState('');
  const [name, setName] = useState('');
  const [ownerHint, setOwnerHint] = useState('');
  const [token, setToken] = useState('');
  const [formError, setFormError] = useState('');
  const [saving, setSaving] = useState(false);

  const [testRepos, setTestRepos] = useState<Record<string, string>>({});
  const [testingId, setTestingId] = useState<string | null>(null);
  const [testResults, setTestResults] = useState<Record<string, GitHubTokenTestResult>>({});
  const [pendingConfirm, setPendingConfirm] = useState<{
    title: string; description: string; confirmText: string; danger?: boolean; action: () => Promise<void>;
  } | null>(null);

  const openCreate = () => {
    setEditing(null);
    setId('');
    setName('');
    setOwnerHint('');
    setToken('');
    setFormError('');
    setFormOpen(true);
  };

  const openEdit = (item: GitHubTokenItem) => {
    setEditing(item);
    setId(item.id);
    setName(item.name);
    setOwnerHint(item.owner_hint);
    setToken('');
    setFormError('');
    setFormOpen(true);
  };

  const executeSubmit = async () => {
    if (saving) return;
    setSaving(true);
    setFormError('');
    try {
      if (editing) {
        await onUpdate(editing.id, { name: name.trim(), owner_hint: ownerHint.trim(), token: token.trim() });
      } else {
        await onCreate({ id: id.trim(), name: name.trim(), owner_hint: ownerHint.trim(), token: token.trim() });
      }
      setFormOpen(false);
      setPendingConfirm(null);
    } catch (err) {
      const msg = errorText(err);
      setFormError(msg);
      setPendingConfirm(null);
      onNotify(`保存凭证失败：${msg}`, true);
    } finally {
      setSaving(false);
    }
  };

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (editing) {
      setPendingConfirm({
        title: `确认修改 GitHub 凭证「${editing.name} (${editing.id})」？`,
        description: token.trim() ? '将使用新输入的 Token 加密覆盖旧凭证，所有绑定该凭证的应用同步时将立即生效。' : '将更新该凭证的名称与归属备注。',
        confirmText: '确认保存',
        action: executeSubmit,
      });
    } else {
      void executeSubmit();
    }
  };

  const handleTest = async (tokenId: string) => {
    setTestingId(tokenId);
    try {
      const res = await onTest(tokenId, testRepos[tokenId]?.trim());
      setTestResults((prev) => ({ ...prev, [tokenId]: res }));
      if (res.ok) onNotify(`凭证 ${tokenId} 验证通过（${res.latency_ms}ms · ${res.target || 'GitHub API'}）`);
      else onNotify(`凭证 ${tokenId} 验证失败：${res.error || '未知错误'}`, true);
    } catch (err) {
      const msg = errorText(err);
      setTestResults((prev) => ({ ...prev, [tokenId]: { ok: false, latency_ms: 0, error: msg } }));
      onNotify(`凭证 ${tokenId} 验证失败：${msg}`, true);
    } finally {
      setTestingId(null);
    }
  };

  return (
    <div className="flex flex-col gap-3.5">
      <div className="sh-card flex items-center justify-between flex-wrap gap-3">
        <div>
          <div className="font-semibold text-sm flex items-center gap-2">
            <KeyRound size={15} /> GitHub Token 凭证库（跨组织 / 多账号隔离）
          </div>
          <div className="text-xs mt-1" style={{ color: 'var(--text-muted)' }}>
            所有 Token 使用 AES-256-GCM 加密存入 SQLite，界面永不回显明文；在「新增/编辑应用」时按需选择绑定。
            {envFallbackSet && (
              <span className="ml-1">
                当前服务器 <code className="font-mono">.env</code> 中仍存在全局 <code className="font-mono">GITHUB_TOKEN</code> 作为未绑定应用的兜底。
              </span>
            )}
          </div>
        </div>
        <button className="sh-btn sh-btn-primary sh-btn-sm" onClick={openCreate} disabled={busy}>
          <Plus size={13} /> 新增 GitHub Token
        </button>
      </div>

      {formOpen && (
        <form onSubmit={(e) => void handleSubmit(e)} className="sh-card flex flex-col gap-3">
          <div className="font-semibold text-sm">
            {editing ? `编辑凭证：${editing.name} (${editing.id})` : '新增 GitHub Token'}
          </div>
          <ResourceNotice error={formError} />
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <label className="flex flex-col gap-1 text-xs">
              <span style={{ color: 'var(--text-muted)' }}>凭证标识 (token_id，如 noramusic / personal)</span>
              <input
                className="sh-input font-mono"
                required
                pattern={idPattern}
                disabled={Boolean(editing)}
                placeholder="noramusic"
                value={id}
                onChange={(e) => setId(e.target.value)}
              />
            </label>
            <label className="flex flex-col gap-1 text-xs">
              <span style={{ color: 'var(--text-muted)' }}>显示名称</span>
              <input
                className="sh-input"
                required
                placeholder="NoraMusic 组织只读 Token"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            <label className="flex flex-col gap-1 text-xs">
              <span style={{ color: 'var(--text-muted)' }}>归属账号 / 组织备注（可选）</span>
              <input
                className="sh-input"
                placeholder="NoraMusic / mynora-dot"
                value={ownerHint}
                onChange={(e) => setOwnerHint(e.target.value)}
              />
            </label>
            <label className="flex flex-col gap-1 text-xs">
              <span style={{ color: 'var(--text-muted)' }}>
                {editing ? '新的 GitHub Token（留空则保持原 Token 不变）' : 'GitHub Token (github_pat_... 或 ghp_...)'}
              </span>
              <input
                type="password"
                className="sh-input font-mono"
                required={!editing}
                placeholder={editing ? '留空保持不变' : 'github_pat_...'}
                value={token}
                onChange={(e) => setToken(e.target.value)}
              />
            </label>
          </div>
          <div className="flex justify-end gap-2">
            <button type="button" className="sh-btn sh-btn-sm" onClick={() => setFormOpen(false)} disabled={saving}>
              取消
            </button>
            <button type="submit" className="sh-btn sh-btn-primary sh-btn-sm" disabled={saving}>
              {saving ? '保存中…' : editing ? '保存修改' : '加密保存'}
            </button>
          </div>
        </form>
      )}

      {tokens.length === 0 ? (
        <div className="sh-card text-center py-10 text-xs" style={{ color: 'var(--text-muted)' }}>
          尚未配置任何 GitHub Token，点击右上角「新增 GitHub Token」开始添加不同组织或账号的只读凭证。
        </div>
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-3.5">
          {tokens.map((item) => {
            const res = testResults[item.id];
            const inUse = item.used_by_apps.length > 0;
            return (
              <div key={item.id} className="sh-card flex flex-col gap-3">
                <div className="flex items-start justify-between gap-2">
                  <div>
                    <div className="font-semibold text-sm flex items-center gap-2 flex-wrap">
                      <span>{item.name}</span>
                      <Pill mono>{item.id}</Pill>
                      {item.owner_hint && <Pill tone="cyan">{item.owner_hint}</Pill>}
                    </div>
                    <div className="font-mono text-xs mt-1" style={{ color: 'var(--text-muted)' }}>
                      {item.token_hint}
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <button className="sh-btn sh-btn-sm" onClick={() => openEdit(item)} disabled={busy}>
                      <Pencil size={12} /> 编辑
                    </button>
                    <button
                      className="sh-btn sh-btn-danger sh-btn-sm"
                      disabled={busy || inUse}
                      title={inUse ? `正在被 ${item.used_by_apps.join(', ')} 使用，无法删除` : '删除此凭证'}
                      onClick={() =>
                        setPendingConfirm({
                          title: `确认删除 GitHub 凭证「${item.name} (${item.id})」？`,
                          description: '删除后将永久移除数据库中的加密 Token，无法恢复。',
                          confirmText: '确认删除',
                          danger: true,
                          action: async () => {
                            await onDelete(item.id);
                            setPendingConfirm(null);
                          },
                        })
                      }
                    >
                      <Trash2 size={12} /> 删除
                    </button>
                  </div>
                </div>

                <div className="flex items-center gap-1.5 flex-wrap text-xs">
                  <span style={{ color: 'var(--text-muted)' }}>已绑定应用：</span>
                  {inUse ? (
                    item.used_by_apps.map((appId) => (
                      <Pill key={appId} tone="accent" mono>
                        {appId}
                      </Pill>
                    ))
                  ) : (
                    <span style={{ color: 'var(--text-muted)' }}>暂无</span>
                  )}
                </div>

                <div
                  className="pt-2.5 border-t flex items-center gap-2 flex-wrap"
                  style={{ borderColor: 'var(--border)' }}
                >
                  <input
                    className="sh-input font-mono flex-1 min-w-[180px]"
                    placeholder="可选：输入 owner/repo 验证指定仓库权限"
                    value={testRepos[item.id] ?? ''}
                    onChange={(e) => setTestRepos((prev) => ({ ...prev, [item.id]: e.target.value }))}
                  />
                  <button
                    className="sh-btn sh-btn-sm"
                    disabled={testingId === item.id}
                    onClick={() => void handleTest(item.id)}
                  >
                    <Zap size={12} /> {testingId === item.id ? '测试中…' : '验证连通性'}
                  </button>
                </div>

                {res && (
                  <div
                    className="text-xs px-2.5 py-1.5 rounded-lg border font-mono"
                    style={{
                      background: res.ok ? 'var(--green-soft)' : 'var(--red-soft)',
                      color: res.ok ? 'var(--green)' : 'var(--red)',
                      borderColor: res.ok ? 'rgba(16,185,129,0.28)' : 'rgba(239,68,68,0.28)',
                    }}
                  >
                    {res.ok
                      ? `✓ 验证通过 (${res.latency_ms}ms) · 可访问 ${res.target || 'GitHub API'}`
                      : `✕ 验证失败 (${res.latency_ms}ms) · ${res.error || '未知错误'}`}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
      <ConfirmDialog
        open={Boolean(pendingConfirm)}
        title={pendingConfirm?.title ?? ''}
        description={pendingConfirm?.description ?? ''}
        confirmText={pendingConfirm?.confirmText}
        danger={pendingConfirm?.danger}
        busy={saving || busy}
        onCancel={() => setPendingConfirm(null)}
        onConfirm={() => {
          const act = pendingConfirm?.action;
          if (act) void act();
        }}
      />
    </div>
  );
}
