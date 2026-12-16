import { useEffect, useState } from 'react';
import { CheckCircle2, ExternalLink, GitCommitHorizontal, RefreshCw, Upload, XCircle } from 'lucide-react';
import { apiClient, errorText } from '../api/client';
import { Drawer, JobStatus, Pill, ResourceNotice, SyncJobProgressBar } from './ui';
import { formatBytes } from '../lib/utils';
import {
  PLATFORMS,
  type GitHubTokenItem,
  type Platform,
  type SharedAssetPublishResult,
  type SharedAssetsRepoConfig,
  type StorageProviderItem,
  type StoreCategory,
  type SyncJobItem,
} from '../types/shiphub';

const DEFAULT_ICONS: Record<StoreCategory, string> = {
  theme: 'palette',
  font: 'type',
  plugin: 'puzzle',
  rule: 'sliders',
};

function Field({ label, hint, children }: { label: string; hint?: string; children: React.ReactNode }) {
  return (
    <label className="flex flex-col gap-1 text-xs">
      <span className="font-medium">{label}</span>
      {children}
      {hint && <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{hint}</span>}
    </label>
  );
}

export function SharedRepoDrawer({
  config,
  githubTokens,
  envFallbackSet,
  onClose,
  onSave,
}: {
  config?: SharedAssetsRepoConfig;
  githubTokens: GitHubTokenItem[];
  envFallbackSet: boolean;
  onClose: () => void;
  onSave: (next: SharedAssetsRepoConfig) => Promise<void>;
}) {
  const [enabled, setEnabled] = useState(config?.enabled ?? false);
  const [repo, setRepo] = useState(config?.repo ?? '');
  const [branch, setBranch] = useState(config?.branch ?? 'main');
  const [isPrivate, setIsPrivate] = useState(config?.private ?? false);
  const [tokenId, setTokenId] = useState(config?.github_token_id ?? '');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setError('');
    if (enabled && !repo.trim()) {
      setError('启用共享资源仓时必须填写 GitHub 仓库（owner/repo）');
      return;
    }
    setPending(true);
    try {
      await onSave({
        enabled,
        repo: repo.trim(),
        branch: branch.trim(),
        private: isPrivate,
        github_token_id: tokenId.trim() || undefined,
      });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setPending(false);
    }
  }

  return (
    <Drawer
      open
      title="配置跨应用共享资源仓"
      onClose={() => { if (!pending) onClose(); }}
      footer={
        <>
          <button type="button" className="sh-btn" disabled={pending} onClick={onClose}>取消</button>
          <button form="shared-repo-form" type="submit" className="sh-btn sh-btn-primary" disabled={pending}>
            {pending ? '保存中…' : '保存并热重载'}
          </button>
        </>
      }
    >
      <ResourceNotice error={error} />
      <p className="text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
        配置 <code className="font-mono">apps.yaml</code> 顶层的 <code className="font-mono">shared_assets_repo</code>。
        启用后，仓库根目录 <code className="font-mono">shared/&lt;category&gt;/&lt;asset_id&gt;/</code> 下的跨应用共享资源会被自动索引并对所有启用资源商店的应用可见。
      </p>
      <form id="shared-repo-form" className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
        <label className="flex items-center gap-2 text-xs cursor-pointer">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          <span className="font-medium">启用跨应用共享资源仓</span>
        </label>

        <Field label="GitHub 仓库（owner/repo）" hint="例如：your-org/shiphub-shared-assets">
          <input
            className="sh-input font-mono"
            required={enabled}
            placeholder="owner/repo"
            value={repo}
            onChange={(e) => setRepo(e.target.value)}
          />
        </Field>

        <Field label="分支" hint="留空则使用仓库默认分支">
          <input
            className="sh-input font-mono"
            placeholder="main"
            value={branch}
            onChange={(e) => setBranch(e.target.value)}
          />
        </Field>

        <label className="flex items-center gap-2 text-xs cursor-pointer">
          <input type="checkbox" checked={isPrivate} onChange={(e) => setIsPrivate(e.target.checked)} />
          <span>私有仓库</span>
        </label>

        <Field
          label="GitHub 凭证"
          hint="从「GitHub 凭证」中选择；页面仅提交凭证 ID。若需在后台直接发布资源，所选凭证需对目标仓库和分支具有写权限。"
        >
          <select className="sh-select" value={tokenId} onChange={(e) => setTokenId(e.target.value)}>
            <option value="">{envFallbackSet ? '使用环境变量默认 Token' : '未指定（仅公开仓库只读）'}</option>
            {githubTokens.map((t) => (
              <option key={t.id} value={t.id}>
                {t.name} ({t.id} · {t.token_hint})
              </option>
            ))}
          </select>
        </Field>
      </form>
    </Drawer>
  );
}

export function SharedAssetPublishDrawer({
  sharedRepo,
  githubTokens,
  envFallbackSet,
  providers,
  onClose,
  onOpenSharedRepo,
  onIndexed,
  onViewSharedAssets,
}: {
  sharedRepo?: SharedAssetsRepoConfig;
  githubTokens: GitHubTokenItem[];
  envFallbackSet: boolean;
  providers: StorageProviderItem[];
  onClose: () => void;
  onOpenSharedRepo: () => void;
  onIndexed: () => void;
  onViewSharedAssets: () => void;
}) {
  // Basic metadata
  const [assetId, setAssetId] = useState('');
  const [name, setName] = useState('');
  const [category, setCategory] = useState<StoreCategory>('theme');
  const [version, setVersion] = useState('1.0.0');
  const [author, setAuthor] = useState('');
  const [description, setDescription] = useState('');
  const [platforms, setPlatforms] = useState<Platform[]>(['macos', 'windows', 'linux']);
  const [tagsInput, setTagsInput] = useState('');
  const [minVer, setMinVer] = useState('');
  const [maxVer, setMaxVer] = useState('');
  const [icon, setIcon] = useState(DEFAULT_ICONS.theme);
  const [swatchesInput, setSwatchesInput] = useState('');
  const [storageOverride, setStorageOverride] = useState('');
  const [tokenId, setTokenId] = useState(sharedRepo?.github_token_id ?? '');
  const [commitMessage, setCommitMessage] = useState('');
  const [file, setFile] = useState<File | null>(null);

  // Category-specific payload fields
  // theme
  const [themeMode, setThemeMode] = useState<'dark' | 'light' | 'system'>('dark');
  const [themeAccent, setThemeAccent] = useState('#6366f1');
  const [themeEntry, setThemeEntry] = useState('theme.json');
  const [themeGlass, setThemeGlass] = useState(false);
  // font
  const [fontFamily, setFontFamily] = useState('');
  const [fontFormat, setFontFormat] = useState<'ttf' | 'otf' | 'woff2'>('woff2');
  const [fontWeights, setFontWeights] = useState('400, 700');
  const [fontSubset, setFontSubset] = useState<'zh-CN' | 'zh-TW' | 'latin' | 'full'>('zh-CN');
  const [fontPreviewText, setFontPreviewText] = useState('天地玄黄 宇宙洪荒 0123456789');
  // plugin
  const [pluginRuntime, setPluginRuntime] = useState<'js-sandbox' | 'wasm'>('js-sandbox');
  const [pluginEntry, setPluginEntry] = useState('index.js');
  const [pluginHooks, setPluginHooks] = useState('');
  const [pluginPerms, setPluginPerms] = useState('');
  // rule
  const [rulePresetType, setRulePresetType] = useState('lyrics');
  const [ruleEngine, setRuleEngine] = useState('regex');
  const [ruleCount, setRuleCount] = useState('1');
  const [ruleEntry, setRuleEntry] = useState('rules.json');

  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const [publishResult, setPublishResult] = useState<SharedAssetPublishResult | null>(null);
  const [trackedJob, setTrackedJob] = useState<SyncJobItem | null>(null);
  const [notifiedIndexed, setNotifiedIndexed] = useState(false);

  const sharedEnabled = Boolean(sharedRepo?.enabled && sharedRepo?.repo);
  const trackedJobId = publishResult?.sync.job_ids?.[0];

  // Poll the triggered shared_assets sync job until terminal state.
  useEffect(() => {
    if (!trackedJobId) return;
    let cancelled = false;
    const poll = async () => {
      try {
        const res = await apiClient.jobs(1);
        if (cancelled) return;
        const found = res.items.find((j) => j.id === trackedJobId);
        if (found) {
          setTrackedJob(found);
          if (found.status === 'success' && !notifiedIndexed) {
            setNotifiedIndexed(true);
            onIndexed();
          }
        }
      } catch {
        /* ignore transient poll error */
      }
    };
    void poll();
    const timer = window.setInterval(() => {
      if (trackedJob && (trackedJob.status === 'success' || trackedJob.status === 'failed')) {
        window.clearInterval(timer);
        return;
      }
      void poll();
    }, 1500);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [trackedJobId, trackedJob?.status, notifiedIndexed, onIndexed]);

  function onCategoryChange(next: StoreCategory) {
    setCategory(next);
    if (Object.values(DEFAULT_ICONS).includes(icon) || !icon.trim()) {
      setIcon(DEFAULT_ICONS[next]);
    }
  }

  function togglePlatform(p: Platform) {
    setPlatforms((prev) => prev.includes(p) ? prev.filter((x) => x !== p) : [...prev, p]);
  }

  function buildPayload(): Record<string, unknown> {
    switch (category) {
      case 'theme':
        return {
          mode: themeMode,
          accent_color: themeAccent.trim(),
          entry_file: themeEntry.trim(),
          supports_glass: themeGlass,
        };
      case 'font':
        return {
          font_family: fontFamily.trim(),
          format: fontFormat,
          weights: fontWeights
            .split(/[,，\s]+/)
            .map((s) => Number(s.trim()))
            .filter((n) => Number.isInteger(n) && n >= 1 && n <= 1000),
          subset: fontSubset,
          preview_text: fontPreviewText.trim(),
        };
      case 'plugin':
        return {
          runtime: pluginRuntime,
          entry: pluginEntry.trim(),
          hooks: pluginHooks.split(/[,，\n]+/).map((s) => s.trim()).filter(Boolean),
          permissions: pluginPerms.split(/[,，\n]+/).map((s) => s.trim()).filter(Boolean),
          settings_schema: {},
        };
      case 'rule':
        return {
          preset_type: rulePresetType.trim(),
          engine: ruleEngine.trim(),
          rule_count: Math.max(0, Number(ruleCount) || 0),
          entry_file: ruleEntry.trim(),
        };
    }
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setError('');
    if (!sharedEnabled) {
      setError('请先启用并配置共享资源仓');
      return;
    }
    if (!file) {
      setError('请选择要上传的资源包文件');
      return;
    }

    const tags = tagsInput.split(/[,，]+/).map((s) => s.trim()).filter(Boolean);
    const swatches = swatchesInput.split(/[,，\s]+/).map((s) => s.trim()).filter(Boolean);
    const metadata = {
      id: assetId.trim(),
      name: name.trim(),
      category,
      version: version.trim(),
      author: author.trim(),
      description: description.trim(),
      platforms,
      tags,
      compatibility: {
        min_app_version: minVer.trim() || undefined,
        max_app_version: maxVer.trim() || undefined,
      },
      preview: {
        icon: icon.trim() || DEFAULT_ICONS[category],
        swatches: swatches.length > 0 ? swatches : undefined,
      },
      payload: buildPayload(),
      storage: storageOverride || undefined,
      github_token_id: tokenId.trim() || undefined,
      commit_message: commitMessage.trim() || undefined,
    };

    const formData = new FormData();
    formData.append('metadata', JSON.stringify(metadata));
    formData.append('file', file);

    setPending(true);
    setPublishResult(null);
    setTrackedJob(null);
    setNotifiedIndexed(false);
    try {
      const res = await apiClient.publishSharedAsset(formData);
      setPublishResult(res);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setPending(false);
    }
  }

  const targetDir = `shared/${category}/${assetId.trim() || '<asset_id>'}/`;

  return (
    <Drawer
      open
      title="新增跨应用共享资源"
      onClose={() => { if (!pending) onClose(); }}
      footer={
        publishResult ? (
          <>
            <button type="button" className="sh-btn" onClick={() => { setPublishResult(null); setTrackedJob(null); setFile(null); }}>
              继续发布下一条
            </button>
            <button type="button" className="sh-btn sh-btn-primary" onClick={onViewSharedAssets}>
              查看跨应用共享资源
            </button>
          </>
        ) : (
          <>
            <button type="button" className="sh-btn" disabled={pending} onClick={onClose}>取消</button>
            <button form="shared-asset-form" type="submit" className="sh-btn sh-btn-primary" disabled={pending || !sharedEnabled}>
              <Upload size={13} /> {pending ? '提交到 GitHub 中…' : '提交并触发索引'}
            </button>
          </>
        )
      }
    >
      {!sharedEnabled && (
        <div className="rounded-lg border p-3 text-xs flex items-center justify-between gap-2" style={{ borderColor: 'var(--amber)', background: 'var(--amber-soft)' }}>
          <span>尚未启用跨应用共享资源仓，请先完成仓库配置。</span>
          <button type="button" className="sh-btn sh-btn-sm" onClick={onOpenSharedRepo}>去配置</button>
        </div>
      )}

      <ResourceNotice error={error} />

      {publishResult ? (
        <div className="flex flex-col gap-3 text-xs">
          {/* Card 1: Git Commit Result */}
          <div className="rounded-xl border p-3.5 flex flex-col gap-2" style={{ borderColor: 'var(--green)', background: 'var(--green-soft)' }}>
            <div className="flex items-center justify-between gap-2">
              <div className="font-semibold flex items-center gap-1.5">
                <CheckCircle2 size={15} style={{ color: 'var(--green)' }} />
                <span>1. Git 提交结果：成功</span>
              </div>
              <a href={publishResult.git.html_url} target="_blank" rel="noreferrer noopener" className="sh-btn sh-btn-sm">
                <ExternalLink size={12} /> 查看 Commit
              </a>
            </div>
            <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 font-mono text-[11px]">
              <dt style={{ color: 'var(--text-muted)' }}>目标仓库</dt>
              <dd>{publishResult.git.repo}@{publishResult.git.branch}</dd>
              <dt style={{ color: 'var(--text-muted)' }}>Commit SHA</dt>
              <dd className="flex items-center gap-1"><GitCommitHorizontal size={12} /> {publishResult.git.commit_sha.slice(0, 12)}</dd>
              <dt style={{ color: 'var(--text-muted)' }}>提交文件</dt>
              <dd className="break-all">{publishResult.git.paths.join('、')}</dd>
              <dt style={{ color: 'var(--text-muted)' }}>大小 / SHA-256</dt>
              <dd className="break-all">{formatBytes(publishResult.asset.size_bytes)} · {publishResult.asset.sha256}</dd>
            </dl>
          </div>

          {/* Card 2: Index Sync Result */}
          <div
            className="rounded-xl border p-3.5 flex flex-col gap-2"
            style={{
              borderColor: !publishResult.sync.enqueued || trackedJob?.status === 'failed'
                ? 'var(--red)'
                : trackedJob?.status === 'success'
                  ? 'var(--green)'
                  : 'var(--cyan)',
            }}
          >
            <div className="flex items-center justify-between gap-2">
              <div className="font-semibold flex items-center gap-1.5">
                {!publishResult.sync.enqueued || trackedJob?.status === 'failed' ? (
                  <XCircle size={15} style={{ color: 'var(--red)' }} />
                ) : trackedJob?.status === 'success' ? (
                  <CheckCircle2 size={15} style={{ color: 'var(--green)' }} />
                ) : (
                  <RefreshCw size={14} className="animate-spin" style={{ color: 'var(--cyan)' }} />
                )}
                <span>2. 索引同步结果</span>
              </div>
              {trackedJob ? (
                <JobStatus status={trackedJob.status} />
              ) : (
                <Pill tone={publishResult.sync.enqueued ? 'cyan' : 'red'}>
                  {publishResult.sync.enqueued ? '已入队' : '入队失败'}
                </Pill>
              )}
            </div>

            {publishResult.sync.error && (
              <p style={{ color: 'var(--red)' }}>触发同步失败：{publishResult.sync.error}</p>
            )}
            {trackedJob && (
              <>
                <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  任务 #{trackedJob.id} · target: {trackedJob.target_id} · {trackedJob.summary || trackedJob.error_message || '正在等待同步执行…'}
                </div>
                {trackedJob.status === 'running' && <SyncJobProgressBar progress={trackedJob.progress} />}
                {trackedJob.status === 'success' && (
                  <p style={{ color: 'var(--green)' }}>
                    索引已完成！现在可以在「资源商店 → 归属：跨应用共享」中查看到「{publishResult.asset.name}」。
                  </p>
                )}
                {trackedJob.status === 'failed' && trackedJob.error_message && (
                  <p className="break-all" style={{ color: 'var(--red)' }}>索引失败：{trackedJob.error_message}</p>
                )}
              </>
            )}
            {!trackedJob && publishResult.sync.enqueued && (
              <p style={{ color: 'var(--text-muted)' }}>
                已触发 <code className="font-mono">shared_assets</code> 同步任务（Job #{publishResult.sync.job_ids.join(', #')}），正在等待索引结果…
              </p>
            )}
          </div>
        </div>
      ) : (
        <form id="shared-asset-form" className="flex flex-col gap-3" onSubmit={(e) => void submit(e)}>
          <div className="rounded-lg border px-3 py-2 text-xs flex items-center justify-between gap-2 flex-wrap" style={{ borderColor: 'var(--border)', background: 'var(--bg-input)' }}>
            <div>
              <span style={{ color: 'var(--text-muted)' }}>固定归属：</span>
              <Pill tone="cyan" mono>scope: shared</Pill>{' '}
              <Pill mono>app_id: *</Pill>
            </div>
            <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>{targetDir}</span>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            <Field label="资源 ID *" hint="小写字母/数字及 ._-，同分类下唯一">
              <input className="sh-input font-mono" required placeholder="midnight-theme" value={assetId} onChange={(e) => setAssetId(e.target.value)} />
            </Field>
            <Field label="资源名称 *">
              <input className="sh-input" required placeholder="午夜暗色主题" value={name} onChange={(e) => setName(e.target.value)} />
            </Field>
            <Field label="分类 *">
              <select className="sh-select" value={category} onChange={(e) => onCategoryChange(e.target.value as StoreCategory)}>
                <option value="theme">主题 (theme)</option>
                <option value="font">字体 (font)</option>
                <option value="plugin">插件 (plugin)</option>
                <option value="rule">规则 (rule)</option>
              </select>
            </Field>
            <Field label="版本 (SemVer) *">
              <input className="sh-input font-mono" required placeholder="1.0.0" value={version} onChange={(e) => setVersion(e.target.value)} />
            </Field>
            <Field label="作者">
              <input className="sh-input" placeholder="ShipHub Team" value={author} onChange={(e) => setAuthor(e.target.value)} />
            </Field>
            <Field label="预览图标 (Lucide)" hint="例如 palette / type / puzzle / sliders">
              <input className="sh-input font-mono" required placeholder="palette" value={icon} onChange={(e) => setIcon(e.target.value)} />
            </Field>
          </div>

          <Field label="简介">
            <input className="sh-input" placeholder="跨应用共享资源说明" value={description} onChange={(e) => setDescription(e.target.value)} />
          </Field>

          <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
            <Field label="最低兼容版本" hint="可选 SemVer，如 1.0.0">
              <input className="sh-input font-mono" placeholder="1.0.0" value={minVer} onChange={(e) => setMinVer(e.target.value)} />
            </Field>
            <Field label="最高兼容版本" hint="可选 SemVer">
              <input className="sh-input font-mono" placeholder="" value={maxVer} onChange={(e) => setMaxVer(e.target.value)} />
            </Field>
            <Field label="标签" hint="逗号分隔">
              <input className="sh-input" placeholder="dark, minimal" value={tagsInput} onChange={(e) => setTagsInput(e.target.value)} />
            </Field>
          </div>

          <div className="flex flex-col gap-1 text-xs">
            <span className="font-medium">支持平台（留空表示全平台通用）</span>
            <div className="flex flex-wrap gap-2">
              {PLATFORMS.map((p) => (
                <label key={p} className="inline-flex items-center gap-1.5 border rounded-lg px-2 py-1 cursor-pointer" style={{ borderColor: 'var(--border)' }}>
                  <input type="checkbox" checked={platforms.includes(p)} onChange={() => togglePlatform(p)} /> {p}
                </label>
              ))}
            </div>
          </div>

          {/* Category-specific payload section */}
          <div className="rounded-lg border p-3 flex flex-col gap-2.5" style={{ borderColor: 'var(--border)', background: 'var(--bg-input)' }}>
            <div className="text-xs font-semibold">分类元数据（payload · {category}）</div>
            {category === 'theme' && (
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                <Field label="主题模式 *">
                  <select className="sh-select" value={themeMode} onChange={(e) => setThemeMode(e.target.value as 'dark' | 'light' | 'system')}>
                    <option value="dark">暗色 (dark)</option>
                    <option value="light">亮色 (light)</option>
                    <option value="system">跟随系统 (system)</option>
                  </select>
                </Field>
                <Field label="强调色 (Hex) *">
                  <input className="sh-input font-mono" required placeholder="#6366f1" value={themeAccent} onChange={(e) => setThemeAccent(e.target.value)} />
                </Field>
                <Field label="入口文件 (entry_file) *">
                  <input className="sh-input font-mono" required placeholder="theme.json" value={themeEntry} onChange={(e) => setThemeEntry(e.target.value)} />
                </Field>
                <Field label="色板预览 (可选, 2-6个Hex)">
                  <input className="sh-input font-mono" placeholder="#0f172a, #6366f1" value={swatchesInput} onChange={(e) => setSwatchesInput(e.target.value)} />
                </Field>
                <label className="flex items-center gap-2 text-xs cursor-pointer sm:col-span-2">
                  <input type="checkbox" checked={themeGlass} onChange={(e) => setThemeGlass(e.target.checked)} />
                  <span>支持毛玻璃效果 (supports_glass)</span>
                </label>
              </div>
            )}
            {category === 'font' && (
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                <Field label="字体族 (font_family) *">
                  <input className="sh-input" required placeholder="Noto Sans SC" value={fontFamily} onChange={(e) => setFontFamily(e.target.value)} />
                </Field>
                <Field label="格式 (format) *">
                  <select className="sh-select" value={fontFormat} onChange={(e) => setFontFormat(e.target.value as 'ttf' | 'otf' | 'woff2')}>
                    <option value="woff2">woff2</option>
                    <option value="ttf">ttf</option>
                    <option value="otf">otf</option>
                  </select>
                </Field>
                <Field label="字重 (weights, 1-1000) *">
                  <input className="sh-input font-mono" required placeholder="400, 700" value={fontWeights} onChange={(e) => setFontWeights(e.target.value)} />
                </Field>
                <Field label="字符集 (subset) *">
                  <select className="sh-select" value={fontSubset} onChange={(e) => setFontSubset(e.target.value as 'zh-CN' | 'zh-TW' | 'latin' | 'full')}>
                    <option value="zh-CN">zh-CN</option>
                    <option value="zh-TW">zh-TW</option>
                    <option value="latin">latin</option>
                    <option value="full">full</option>
                  </select>
                </Field>
                <div className="sm:col-span-2">
                  <Field label="预览文案 (preview_text) *">
                    <input className="sh-input" required value={fontPreviewText} onChange={(e) => setFontPreviewText(e.target.value)} />
                  </Field>
                </div>
              </div>
            )}
            {category === 'plugin' && (
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                <Field label="运行时 (runtime) *">
                  <select className="sh-select" value={pluginRuntime} onChange={(e) => setPluginRuntime(e.target.value as 'js-sandbox' | 'wasm')}>
                    <option value="js-sandbox">js-sandbox</option>
                    <option value="wasm">wasm</option>
                  </select>
                </Field>
                <Field label="入口文件 (entry) *">
                  <input className="sh-input font-mono" required placeholder="index.js" value={pluginEntry} onChange={(e) => setPluginEntry(e.target.value)} />
                </Field>
                <Field label="Hooks (逗号分隔)">
                  <input className="sh-input font-mono" placeholder="onLoad, onTrackChange" value={pluginHooks} onChange={(e) => setPluginHooks(e.target.value)} />
                </Field>
                <Field label="权限声明 (逗号分隔)">
                  <input className="sh-input font-mono" placeholder="network, storage" value={pluginPerms} onChange={(e) => setPluginPerms(e.target.value)} />
                </Field>
              </div>
            )}
            {category === 'rule' && (
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                <Field label="规则类型 (preset_type) *">
                  <input className="sh-input" required placeholder="lyrics" value={rulePresetType} onChange={(e) => setRulePresetType(e.target.value)} />
                </Field>
                <Field label="匹配引擎 (engine) *">
                  <input className="sh-input" required placeholder="regex" value={ruleEngine} onChange={(e) => setRuleEngine(e.target.value)} />
                </Field>
                <Field label="规则条数 (rule_count) *">
                  <input className="sh-input font-mono" type="number" min={0} required value={ruleCount} onChange={(e) => setRuleCount(e.target.value)} />
                </Field>
                <Field label="入口文件 (entry_file) *">
                  <input className="sh-input font-mono" required placeholder="rules.json" value={ruleEntry} onChange={(e) => setRuleEntry(e.target.value)} />
                </Field>
              </div>
            )}
          </div>

          <Field label="上传资源包 *" hint="服务端会自动计算文件大小与 SHA-256 并生成校验后的 manifest.json，与资源包一并单次提交到 GitHub">
            <input
              type="file"
              required
              className="sh-input text-xs"
              onChange={(e) => setFile(e.target.files?.[0] ?? null)}
            />
            {file && (
              <span className="font-mono text-[11px]" style={{ color: 'var(--cyan)' }}>
                已选择：{file.name}（{formatBytes(file.size)}）
              </span>
            )}
          </Field>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            <Field label="发布用 GitHub 凭证" hint="需对共享资源仓目标分支有写权限">
              <select className="sh-select" value={tokenId} onChange={(e) => setTokenId(e.target.value)}>
                <option value="">
                  {sharedRepo?.github_token_id
                    ? `跟随共享仓配置 (${sharedRepo.github_token_id})`
                    : envFallbackSet
                      ? '使用环境变量默认 Token'
                      : '请选择有写权限的凭证'}
                </option>
                {githubTokens.map((t) => (
                  <option key={t.id} value={t.id}>{t.name} ({t.id})</option>
                ))}
              </select>
            </Field>
            <Field label="产物存储驱动 (可选)">
              <select className="sh-select" value={storageOverride} onChange={(e) => setStorageOverride(e.target.value)}>
                <option value="">跟随全局存储策略</option>
                {providers.filter((p) => p.enabled).map((p) => (
                  <option key={p.id} value={p.id}>{p.name} ({p.id})</option>
                ))}
              </select>
            </Field>
          </div>

          <Field label="Git 提交说明 (可选)">
            <input
              className="sh-input font-mono"
              placeholder={`feat(shared): publish ${category}/${assetId || '<asset_id>'} v${version || '1.0.0'}`}
              value={commitMessage}
              onChange={(e) => setCommitMessage(e.target.value)}
            />
          </Field>
        </form>
      )}
    </Drawer>
  );
}
