import { useCallback, useEffect, useRef, useState } from 'react';
import { BookOpen, Bug, HardDrive, KeyRound, LayoutDashboard, Lock, Moon, Package, Plus, Search, Server, Settings, ShoppingBag, Sliders, Sun } from 'lucide-react';
import { ApiError, apiClient, errorText, sessionExpiredEvent } from './api/client';
import { useResource } from './api/useResource';
import {
  INITIAL_APPS, INITIAL_BACKUPS, INITIAL_CACHE_FILES, INITIAL_CRASHES, INITIAL_DOCS, INITIAL_JOBS, INITIAL_PROVIDERS,
  INITIAL_REMOTE_CONFIGS, INITIAL_STORAGE_POLICY, INITIAL_STORE_ASSETS, INITIAL_WHITELIST,
} from './api/mockData';
import {
  AppFormDrawer, AppReleasesDrawer, AssetDetailDrawer, CrashDetailDrawer, DocSourcesDrawer, McpConfigDrawer, McpSandboxDrawer,
  ParserTestDrawer, ProviderFormDrawer, StorePublishDrawer, UpdateSimulatorDrawer,
} from './components/Drawers';
import { ResourceNotice } from './components/ui';
import { LoginForm } from './components/LoginForm';
import { generateAppsYaml, nowTime } from './lib/utils';
import type {
  AdminProfile, AppItem, BackupSnapshot, CrashReportInput, CrashReportItem, DashboardData, DocProject, GitHubTokenItem, JobType, NavView,
  Page, StoragePolicy, StorageProviderItem, StoreAssetItem, StoreFilters, SyncJobItem,
} from './types/shiphub';
import { AppsView } from './views/AppsView';
import { BetaCrashView } from './views/BetaCrashView';
import { DashboardView } from './views/DashboardView';
import { DocsMcpView } from './views/DocsMcpView';
import { GitHubTokensView } from './views/GitHubTokensView';
import { RemoteConfigView } from './views/RemoteConfigView';
import { StorageView } from './views/StorageView';
import { StoreView } from './views/StoreView';
import { SystemView } from './views/SystemView';

const navigation = [
  { title: '分发', items: [
    { id: 'dashboard', label: '概览', icon: LayoutDashboard },
    { id: 'apps', label: '应用管理', icon: Package },
    { id: 'store', label: '资源商店', icon: ShoppingBag },
    { id: 'storage', label: '存储管理', icon: HardDrive },
    { id: 'tokens', label: 'GitHub 凭证', icon: KeyRound },
  ] },
  { title: '治理', items: [
    { id: 'remoteconfig', label: '远程配置', icon: Sliders },
    { id: 'beta', label: '灰度与崩溃', icon: Bug },
  ] },
  { title: '运维', items: [
    { id: 'docs', label: '文档与 MCP', icon: BookOpen },
    { id: 'system', label: '系统设置', icon: Settings },
  ] },
] as const;

const pages = navigation.flatMap(({ items }) => [...items]);
const MiB = 1024 * 1024;
const expiredPrompt = '会话已失效，请重新登录。';

type ActiveDrawer =
  | { type: 'app_form'; editing: AppItem | null }
  | { type: 'app_releases'; appId: string }
  | { type: 'update_sim' | 'parser_test' | 'store_publish' | 'mcp_config' | 'mcp_sandbox' | 'doc_sources' }
  | { type: 'asset_detail'; asset: StoreAssetItem }
  | { type: 'provider_form'; editing: StorageProviderItem | null }
  | { type: 'crash_detail'; crash: CrashReportItem };

type Connection = 'checking' | 'mock' | 'login' | 'ready' | 'error';

export default function App() {
  const [connection, setConnection] = useState<Connection>('checking');
  const [message, setMessage] = useState('');
  const [theme, setTheme] = useState<'dark' | 'light'>('dark');
  const [profile, setProfile] = useState<AdminProfile>();

  const connect = useCallback(async (signal?: AbortSignal) => {
    setConnection('checking');
    setProfile(undefined);
    setMessage('');
    const timeout = AbortSignal.timeout(4500);
    const online = await apiClient.checkBackendHealth(signal ? AbortSignal.any([signal, timeout]) : timeout);
    if (signal?.aborted) return;
    if (!online) {
      setMessage('未连接到 ShipHub 后端，已进入 Mock 演示模式。');
      setConnection('mock');
      return;
    }
    try {
      const session = await apiClient.me(signal);
      if (!signal?.aborted) {
        setProfile(session);
        setConnection(session.authenticated ? 'ready' : 'login');
      }
    } catch (error) {
      if (signal?.aborted) return;
      if (error instanceof ApiError && error.status === 401) setConnection('login');
      else { setMessage(errorText(error)); setConnection('error'); }
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    const expire = () => {
      setProfile(undefined);
      setMessage(expiredPrompt);
      setConnection((current) => current === 'ready' ? 'login' : current);
    };
    window.addEventListener(sessionExpiredEvent, expire);
    void connect(controller.signal);
    return () => { controller.abort(); window.removeEventListener(sessionExpiredEvent, expire); };
  }, [connect]);

  useEffect(() => { document.documentElement.dataset.theme = theme; }, [theme]);

  function loggedIn(session: AdminProfile) {
    setProfile(session);
    setMessage('');
    setConnection('ready');
  }

  async function logout() {
    try { await apiClient.logout(); }
    catch (error) { if (!(error instanceof ApiError && error.status === 401)) throw error; }
    setProfile(undefined);
    setMessage('');
    setConnection('login');
  }

  function enterMock() {
    setProfile(undefined);
    setMessage('');
    setConnection('mock');
  }

  if (connection === 'ready' || connection === 'mock') return <Console key={connection} mock={connection === 'mock'}
    profile={profile} onProfileChange={setProfile}
    notice={message} theme={theme} onTheme={() => setTheme((value) => value === 'dark' ? 'light' : 'dark')}
    onSwitchMode={connection === 'mock' ? () => void connect() : enterMock} onLogout={logout} />;

  return <main className="min-h-screen grid place-items-center p-5">
    <div className="sh-card w-full max-w-[390px] flex flex-col gap-4">
      <div className="flex items-center gap-3"><Logo /><div><h1 className="font-bold text-base">ShipHub 管理后台</h1>
        {connection === 'checking' && <div className="text-xs" style={{ color: 'var(--text-muted)' }}>正在连接 ShipHub 后端</div>}
      </div></div>
      {connection === 'checking' && <ResourceNotice loading />}
      {message && <ResourceNotice error={message} />}
      {connection === 'login' && <LoginForm onLogin={loggedIn} onMock={enterMock} />}
      {connection === 'error' && <>
        <button className="sh-btn" onClick={() => void connect()}>重新连接</button>
        <button className="sh-btn" onClick={enterMock}>进入 Mock 演示模式</button>
      </>}
    </div>
  </main>;
}

function Logo() {
  return <div className="w-8 h-8 rounded-lg grid place-items-center font-bold text-white shrink-0"
    style={{ background: 'linear-gradient(135deg, #6366f1, #06b6d4)' }}>S</div>;
}

function mockPage<T>(items: T[]): Page<T> { return { items, page: 1, page_size: Math.max(items.length, 1), total: items.length }; }

function Console({ mock, profile, onProfileChange, notice, theme, onTheme, onSwitchMode, onLogout }: {
  mock: boolean;
  profile?: AdminProfile;
  onProfileChange: (session: AdminProfile) => void;
  notice: string;
  theme: 'dark' | 'light';
  onTheme: () => void;
  onSwitchMode: () => void;
  onLogout: () => Promise<void>;
}) {
  const [view, setView] = useState<NavView>('dashboard');
  const [drawer, setDrawer] = useState<ActiveDrawer | null>(null);
  const close = () => setDrawer(null);
  const [toasts, setToasts] = useState<{ id: number; message: string; error: boolean }[]>([]);
  const [busy, setBusy] = useState(false);
  const actionRunning = useRef(false);
  const [testingProvider, setTestingProvider] = useState<string | null>(null);
  const [probes, setProbes] = useState<Record<string, { latency_ms?: number; probe_error?: string }>>({});
  const [storeFilters, setStoreFilters] = useState<StoreFilters>({});
  const [storePage, setStorePage] = useState(1);
  const [crashApp, setCrashApp] = useState('');
  const [crashPage, setCrashPage] = useState(1);
  const [jobsPage, setJobsPage] = useState(1);
  const [lastBackup, setLastBackup] = useState<BackupSnapshot>();

  const [mockApps, setMockApps] = useState(INITIAL_APPS);
  const [mockStore, setMockStore] = useState(INITIAL_STORE_ASSETS);
  const [mockPolicy, setMockPolicy] = useState(INITIAL_STORAGE_POLICY);
  const [mockProviders, setMockProviders] = useState(INITIAL_PROVIDERS);
  const [mockCache, setMockCache] = useState(INITIAL_CACHE_FILES);
  const [mockConfigs, setMockConfigs] = useState(INITIAL_REMOTE_CONFIGS);
  const [mockWhitelist, setMockWhitelist] = useState(INITIAL_WHITELIST);
  const [mockCrashes, setMockCrashes] = useState(INITIAL_CRASHES);
  const [mockJobs, setMockJobs] = useState(INITIAL_JOBS);
  const [mockBackups, setMockBackups] = useState(INITIAL_BACKUPS);
  const [mockTokens, setMockTokens] = useState<GitHubTokenItem[]>([]);

  const boot = mock ? null : 'live';
  const dashboard = useResource(boot, apiClient.dashboard);
  const appsResource = useResource(boot, apiClient.apps);
  const storage = useResource(boot, apiClient.storage);
  const tokensResource = useResource(boot, apiClient.githubTokens);
  const docs = useResource(boot, apiClient.projects);
  const yaml = useResource(boot, apiClient.configYAML);
  const loadJobs = useCallback((signal: AbortSignal) => apiClient.jobs(jobsPage, signal), [jobsPage]);
  const jobs = useResource(mock ? null : String(jobsPage), loadJobs);
  const loadStore = useCallback((signal: AbortSignal) => apiClient.assets(storeFilters, storePage, signal), [storeFilters, storePage]);
  const store = useResource(mock ? null : JSON.stringify([storeFilters, storePage]), loadStore);
  const loadCrashes = useCallback((signal: AbortSignal) => apiClient.crashes(crashApp, crashPage, signal), [crashApp, crashPage]);
  const crashes = useResource(mock ? null : JSON.stringify([crashApp, crashPage]), loadCrashes);

  const apps = mock ? mockApps : appsResource.data ?? [];
  const githubTokens = mock ? mockTokens : tokensResource.data?.items ?? [];
  const envFallbackSet = mock ? false : tokensResource.data?.env_fallback_set ?? false;
  const policy = mock ? mockPolicy : storage.data?.policy;
  const providers = (mock ? mockProviders : storage.data?.providers ?? []).map((provider) => ({ ...provider, ...probes[provider.id] }));
  const cacheFiles = mock ? mockCache : storage.data?.cacheFiles ?? [];
  const cacheBytes = mock ? Math.round(mockCache.reduce((sum, file) => sum + file.size_mb * MiB, 0)) : storage.data?.cacheBytes ?? 0;
  const mockProjects: DocProject[] = Array.from(new Set(INITIAL_DOCS.map((doc) => doc.project_id))).map((project_id) => ({
    project_id, name: project_id, repo: mockApps.find((app) => app.id === project_id)?.repo ?? 'owner/dev-standards',
    description: '', platforms: [], doc_count: INITIAL_DOCS.filter((doc) => doc.project_id === project_id).length,
  }));
  const projects = mock ? mockProjects : docs.data;
  const latest = dashboard.data?.last_backup ?? lastBackup;
  const mockDashboard: DashboardData = {
    app_count: mockApps.length, today_downloads: 1284, today_update_checks: 492, oss_provider_count: mockProviders.filter((p) => p.type !== 'local' && p.enabled).length,
    oss_download_ratio: 0.92, doc_count: INITIAL_DOCS.length, cache_bytes: cacheBytes, cache_max_bytes: mockPolicy.local_cache_max_mb * MiB,
    recent_jobs: mockJobs, config_error: '', github_auth_failed: false, last_backup: mockBackups[0] ?? null,
  };

  const reloadDashboard = dashboard.reload;
  const reloadJobs = jobs.reload;
  const reloadApps = appsResource.reload;
  const reloadDocs = docs.reload;
  const reloadStore = store.reload;
  const lastSuccess = useRef<string | undefined>(undefined);
  const jobVersion = jobs.data?.items.filter((job) => job.status === 'success').map((job) => job.id).join(',');

  useEffect(() => {
    if (mock) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'visible') return;
      reloadJobs();
      if (view === 'dashboard' || view === 'system') reloadDashboard();
    }, 6000);
    return () => window.clearInterval(timer);
  }, [mock, view, reloadDashboard, reloadJobs]);

  useEffect(() => {
    if (mock || jobsPage !== 1 || jobVersion === undefined) return;
    if (lastSuccess.current !== undefined && lastSuccess.current !== jobVersion) {
      reloadApps(); reloadDocs(); reloadStore();
    }
    lastSuccess.current = jobVersion;
  }, [mock, jobsPage, jobVersion, reloadApps, reloadDocs, reloadStore]);

  function notify(message: string, error = false) {
    const id = Date.now() + Math.random();
    setToasts((previous) => [...previous, { id, message, error }]);
    window.setTimeout(() => setToasts((previous) => previous.filter((toast) => toast.id !== id)), error ? 7000 : 3400);
  }

  async function copy(text: string, message: string) {
    try { await navigator.clipboard.writeText(text); notify(message); }
    catch { notify('无法访问剪贴板，请从预览区手动复制。', true); }
  }

  async function perform(action: () => Promise<void>): Promise<boolean> {
    if (actionRunning.current) return false;
    actionRunning.current = true;
    setBusy(true);
    try { await action(); return true; }
    catch (error) { notify(errorText(error), true); return false; }
    finally { actionRunning.current = false; setBusy(false); }
  }

  function refreshConfig() {
    reloadApps(); reloadDocs(); reloadJobs(); reloadDashboard(); yaml.reload();
  }

  function navigate(next: NavView) {
    setView(next);
    if (mock) return;
    if (next === 'dashboard') reloadDashboard();
    if (next === 'apps') reloadApps();
    if (next === 'store') reloadStore();
    if (next === 'storage') storage.reload();
    if (next === 'beta') crashes.reload();
    if (next === 'docs') reloadDocs();
    if (next === 'system') { yaml.reload(); reloadJobs(); reloadDashboard(); }
  }

  function sync(target: string, kind: JobType = 'full') {
    return perform(async () => {
      if (mock) {
        const job: SyncJobItem = { id: Date.now(), time: nowTime(), target_id: target, job_type: kind, summary: 'Mock 演示任务', status: 'success', trigger_source: 'manual' };
        setMockJobs((previous) => [job, ...previous]);
        notify('Mock 同步演示完成');
        return;
      }
      const result = await apiClient.triggerSync(target, kind);
      notify(result.job_ids.length ? `已提交 ${result.job_ids.length} 个同步任务 · #${result.job_ids.join('、#')}` : '当前没有符合条件的同步目标。');
      setJobsPage(1);
      reloadJobs();
      reloadDashboard();
      reloadStore();
    });
  }

  function backup() {
    return perform(async () => {
      if (mock) {
        setMockBackups((previous) => [{ file_name: `shiphub_demo_${Date.now()}.tar.gz.enc`, size_label: '4.9 MiB', target: 'demo', created_at: nowTime(), status: 'ok' }, ...previous]);
        notify('Mock 备份演示完成');
        return;
      }
      try {
        const result = await apiClient.backup();
        setLastBackup(result);
        notify(`备份完成：${result.file_name}（${result.target}）`);
      } finally { reloadDashboard(); }
    });
  }

  async function probe(id: string) {
    setTestingProvider(id);
    try {
      const result = mock ? { ok: true, latency_ms: id === 'local' ? 3 : 37, error: '' } : await apiClient.probe(id);
      setProbes((previous) => ({ ...previous, [id]: result.ok ? { latency_ms: result.latency_ms } : { probe_error: result.error || '驱动探针未通过' } }));
      notify(result.ok ? `${id} 探针通过（${result.latency_ms} ms）` : `${id} 探针失败：${result.error}`, !result.ok);
    } catch (error) {
      setProbes((previous) => ({ ...previous, [id]: { probe_error: errorText(error) } }));
      notify(errorText(error), true);
    } finally { setTestingProvider(null); }
  }

  function purge(key?: string) {
    return perform(async () => {
      if (mock) {
        const remaining = mockCache.filter((file) => key ? file.key !== key : file.kind !== 'cold');
        setMockCache(remaining);
        notify(`Mock 清理 ${mockCache.length - remaining.length} 个对象`);
      } else {
        const result = await apiClient.purge(key);
        notify(`已清理 ${result.removed} 个缓存对象`);
        storage.reload(); reloadDashboard();
      }
    });
  }

  function report(app: AppItem) {
    return perform(async () => {
      const report: CrashReportInput = { app_version: app.latest_version || '0.1.0', platform: app.platforms[0] || 'windows', os_version: 'ShipHub smoke',
        error_message: 'ShipHub UI test crash', stack_trace: 'Error: ShipHub UI test crash\n  at ShipHub.DiagnosticReport' };
      if (mock) {
        setMockCrashes((previous) => [{ ...report, id: Date.now(), created_at: nowTime(), app_id: app.id }, ...previous]);
        notify('已添加 Mock 崩溃日志');
      } else {
        const result = await apiClient.reportCrash(app.id, report);
        setCrashPage(1);
        crashes.reload();
        notify(`已收到客户端崩溃上报 #${result.id}`);
      }
    });
  }

  const activeRelease = drawer?.type === 'app_releases' ? apps.find((app) => app.id === drawer.appId) : undefined;
  const dashboardData = mock ? mockDashboard : dashboard.data;
  const viewResources = {
    dashboard: [dashboard], apps: [appsResource, storage, tokensResource], store: [store, appsResource], storage: [storage],
    tokens: [tokensResource], remoteconfig: [appsResource], beta: [crashes, appsResource], docs: [docs], system: [yaml, jobs, dashboard],
  }[view];

  return <div className="grid grid-cols-1 md:grid-cols-[228px_minmax(0,1fr)] h-screen overflow-hidden">
    <aside className="hidden md:flex flex-col border-r p-3.5 gap-4 overflow-y-auto" style={{ background: 'var(--bg-elevated)', borderColor: 'var(--border)' }}>
      <div className="flex items-center gap-2.5 px-1.5 py-1"><Logo /><div className="font-bold text-[15px]">ShipHub</div></div>
      {navigation.map((group) => <nav key={group.title} aria-label={group.title}>
        <div className="text-xs px-2.5 mb-1 font-semibold" style={{ color: 'var(--text-muted)' }}>{group.title}</div>
        <div className="flex flex-col gap-0.5">{group.items.map(({ id, label, icon: Icon }) => <button key={id} onClick={() => navigate(id)}
          aria-current={view === id ? 'page' : undefined} className="flex items-center gap-2.5 px-2.5 py-2 rounded-lg text-[13px] cursor-pointer border text-left"
          style={{ background: view === id ? 'var(--accent-soft)' : 'transparent', color: view === id ? 'var(--text)' : 'var(--text-muted)', borderColor: view === id ? 'var(--accent)' : 'transparent' }}>
          <Icon size={15} /><span>{label}</span>
        </button>)}</div>
      </nav>)}
    </aside>
    <div className="flex flex-col overflow-hidden min-w-0">
      <header className="min-h-14 border-b px-4 py-2 flex items-center justify-between flex-wrap gap-2 shrink-0"
        style={{ background: 'var(--bg-elevated)', borderColor: 'var(--border)' }}>
        <h1 className="hidden md:block font-semibold text-[15px]">{pages.find((page) => page.id === view)?.label}</h1>
        <select aria-label="页面导航" className="sh-select md:hidden" value={view} onChange={(e) => navigate(e.target.value as NavView)}>
          {pages.map((page) => <option key={page.id} value={page.id}>{page.label}</option>)}
        </select>
        <div className="flex items-center gap-2 flex-wrap">
          <button className="sh-btn sh-btn-sm" onClick={onSwitchMode} title={mock ? '尝试连接真实 API' : '切换为 Mock 演示模式'}><Server size={13} /> {mock ? 'Mock 演示模式' : '真实 API'}</button>
          <button className="sh-btn sh-btn-sm" onClick={() => setDrawer({ type: 'update_sim' })}><Search size={13} /> 更新联调</button>
          <button className="sh-btn sh-btn-sm" onClick={onTheme} aria-label="切换主题">{theme === 'dark' ? <Sun size={13} /> : <Moon size={13} />}</button>
          {!mock && <button className="sh-btn sh-btn-sm" onClick={() => void perform(onLogout)} disabled={busy}><Lock size={13} /> 退出登录</button>}
          <button className="sh-btn sh-btn-primary sh-btn-sm" onClick={() => setDrawer({ type: 'app_form', editing: null })}><Plus size={13} /> 新增应用</button>
        </div>
      </header>
      <main className="flex-1 overflow-y-auto p-4 md:p-5 space-y-3">
        {mock && notice && <p role="status" className="text-xs" style={{ color: 'var(--amber)' }}>{notice}</p>}
        {viewResources.map((resource, index) => <ResourceNotice key={index} loading={resource.loading && resource.data === undefined} error={resource.error} retry={resource.reload} />)}
        {view === 'dashboard' && dashboardData && <DashboardView data={dashboardData} apps={apps} policy={policy} docsProjects={projects?.length} busy={busy}
          onNavigate={navigate} onOpenAddApp={() => setDrawer({ type: 'app_form', editing: null })} onOpenUpdateSim={() => setDrawer({ type: 'update_sim' })}
          onGlobalSync={() => void sync('all')} onRunBackup={() => void backup()} />}
        {view === 'apps' && (mock || appsResource.data) && <AppsView apps={apps} providers={providers} busy={busy} onSyncApp={(id) => void sync(id)}
          onAddApp={() => setDrawer({ type: 'app_form', editing: null })} onEditApp={(app) => setDrawer({ type: 'app_form', editing: app })}
          onOpenReleases={(app) => setDrawer({ type: 'app_releases', appId: app.id })} onOpenUpdateSim={() => setDrawer({ type: 'update_sim' })}
          onOpenParserTest={() => setDrawer({ type: 'parser_test' })} />}
        {view === 'store' && <StoreView apps={apps} assets={mock ? mockPage(mockStore) : store.data} filters={storeFilters} mock={mock} busy={busy}
          onFilters={(filters) => { setStoreFilters(filters); setStorePage(1); }} onPage={setStorePage}
          onSelectAsset={(asset) => setDrawer({ type: 'asset_detail', asset })} onOpenPublish={() => setDrawer({ type: 'store_publish' })}
          onRebuildIndex={() => void sync('all', 'store_assets')} />}
        {view === 'storage' && policy && <StorageView apps={apps} policy={policy} providers={providers} cacheFiles={cacheFiles} cacheBytes={cacheBytes} busy={busy} testingId={testingProvider}
          onUpdatePolicy={(patch: Partial<StoragePolicy>) => perform(async () => {
            if (mock) setMockPolicy((current) => ({ ...current, ...patch }));
            else { await apiClient.storagePolicy(patch); storage.reload(); yaml.reload(); reloadDashboard(); }
            notify('已保存存储策略');
          })} onAddProvider={() => setDrawer({ type: 'provider_form', editing: null })} onEditProvider={(editing) => setDrawer({ type: 'provider_form', editing })}
          onTestProvider={(id) => void probe(id)} onRemoveCacheFile={(key) => void purge(key)} onPurgeColdCache={() => void purge()} />}
        {view === 'tokens' && <GitHubTokensView tokens={githubTokens} envFallbackSet={envFallbackSet} busy={busy}
          onCreate={async (input) => {
            if (mock) {
              setMockTokens((prev) => [{ id: input.id, name: input.name, owner_hint: input.owner_hint, token_hint: 'ghp_••••mock', used_by_apps: [], created_at: nowTime(), updated_at: nowTime() }, ...prev]);
            } else {
              await apiClient.createGitHubToken(input);
              tokensResource.reload();
            }
            notify(`已加密保存凭证 ${input.id}`);
          }}
          onUpdate={async (id, input) => {
            if (mock) {
              setMockTokens((prev) => prev.map((t) => t.id === id ? { ...t, name: input.name, owner_hint: input.owner_hint } : t));
            } else {
              await apiClient.updateGitHubToken(id, input);
              tokensResource.reload();
            }
            notify(`已更新凭证 ${id}`);
          }}
          onDelete={async (id) => {
            if (mock) {
              setMockTokens((prev) => prev.filter((t) => t.id !== id));
            } else {
              await apiClient.deleteGitHubToken(id);
              tokensResource.reload();
            }
            notify(`已删除凭证 ${id}`);
          }}
          onTest={async (id, repo) => {
            if (mock) return { ok: true, latency_ms: 42, target: repo || 'mock-user' };
            return apiClient.testGitHubToken(id, repo);
          }} onNotify={notify} />}
        {view === 'remoteconfig' && <RemoteConfigView apps={apps} configs={mock ? mockConfigs : {}} mock={mock} onNotify={notify} onSaveConfig={async (id, data) => {
          if (!mock) return apiClient.saveConfig(id, data);
          const version = (mockConfigs[id]?.version ?? 0) + 1;
          const item = { app_id: id, version, etag: `"rc-${id}-v${version}"`, updated_at: nowTime(), data };
          setMockConfigs((current) => ({ ...current, [id]: item }));
          return item;
        }} />}
        {view === 'beta' && <BetaCrashView apps={apps} crashes={mock ? mockPage(mockCrashes) : crashes.data} whitelist={mock ? mockWhitelist : []}
          mock={mock} busy={busy} crashApp={crashApp} onCrashApp={(id) => { setCrashApp(id); setCrashPage(1); }} onCrashPage={setCrashPage}
          onSelectCrash={(crash) => setDrawer({ type: 'crash_detail', crash })} onSimulateCrash={(app) => void report(app)}
          onAddWhitelist={async (id, device_id, note) => {
            if (mock) setMockWhitelist((current) => [{ id: Date.now(), app_id: id, device_id, note }, ...current.filter((item) => item.app_id !== id || item.device_id !== device_id)]);
            else await apiClient.addWhitelist(id, device_id, note);
            notify('设备已加入白名单');
          }} onRemoveWhitelist={async (entry) => {
            if (mock) setMockWhitelist((current) => current.filter((item) => item.id !== entry.id));
            else await apiClient.removeWhitelist(entry.app_id, entry.device_id);
            notify('设备已移出白名单');
          }} />}
        {view === 'docs' && <DocsMcpView projects={projects} mockDocs={mock ? INITIAL_DOCS : []} mock={mock}
          onOpenDocSources={() => setDrawer({ type: 'doc_sources' })} onOpenMcpConfig={() => setDrawer({ type: 'mcp_config' })} onOpenMcpSandbox={() => setDrawer({ type: 'mcp_sandbox' })} />}
        {view === 'system' && <SystemView config={mock ? { yaml: generateAppsYaml(mockPolicy, mockProviders, mockApps), valid: true, error: '' } : yaml.data}
          profile={profile} onProfileChange={onProfileChange}
          backups={mock ? mockBackups : latest ? [latest] : []} jobs={mock ? mockPage(mockJobs) : jobs.data} webhooks={jobs.data?.webhooks ?? []} busy={busy} mock={mock}
          onCopyYaml={(value) => void copy(value, '已复制 apps.yaml')} onValidateYaml={() => {
            if (mock) {
              notify('Mock 配置校验通过');
            } else {
              void perform(async () => {
                const res = await apiClient.configYAML();
                yaml.reload();
                if (res.valid) notify('apps.yaml 校验通过，当前配置生效中');
                else notify(`apps.yaml 校验失败：${res.error}`, true);
              });
            }
          }} onSync={(kind) => void sync('all', kind)} onRunBackup={() => void backup()} onPage={setJobsPage} />}
      </main>
    </div>
    {drawer?.type === 'app_form' && <AppFormDrawer editing={drawer.editing} providers={providers} githubTokens={githubTokens} onClose={close}
      onSave={async (item, edit) => {
        if (mock) {
          if (!edit && mockApps.some((app) => app.id === item.id)) throw new Error('应用 ID 已存在。');
          setMockApps((current) => edit ? current.map((app) => app.id === item.id ? item : app) : [...current, item]);
        } else { await apiClient.saveApp(item, edit); refreshConfig(); tokensResource.reload(); }
        notify(edit ? `已保存 ${item.id}` : `已新增 ${item.id}`); close();
      }} onToggleEnabled={async (id) => {
        const app = apps.find((item) => item.id === id);
        if (!app) return;
        if (mock) setMockApps((current) => current.map((item) => item.id === id ? { ...item, enabled: !item.enabled } : item));
        else { await apiClient.setAppEnabled(id, !app.enabled); refreshConfig(); }
        notify(app.enabled ? '应用已停用' : '应用已启用'); close();
      }} onDelete={async (id) => {
        if (mock) setMockApps((current) => current.filter((app) => app.id !== id));
        else { await apiClient.deleteApp(id); refreshConfig(); reloadStore(); }
        if (crashApp === id) { setCrashApp(''); setCrashPage(1); }
        notify(`已移除应用 ${id}`); close();
      }} />}
    {activeRelease && <AppReleasesDrawer key={activeRelease.id} app={activeRelease} mock={mock} onClose={close}
      onUpdateMinVersion={async (id, versions) => {
        if (mock) setMockApps((current) => current.map((app) => app.id === id ? { ...app, min_supported_version: versions } : app));
        else { await apiClient.minVersion(id, versions); refreshConfig(); }
        notify('已保存最低兼容版本');
      }} onUpdateRelease={async (id, releaseId, patch) => {
        if (mock) setMockApps((current) => current.map((app) => app.id === id ? { ...app, releases: app.releases.map((release) => release.id === releaseId ? { ...release, ...patch } : release) } : app));
        else { await apiClient.updateRelease(id, releaseId, patch); reloadApps(); reloadDashboard(); }
        notify('已保存版本策略');
      }} />}
    {drawer?.type === 'update_sim' && <UpdateSimulatorDrawer apps={apps} mock={mock} onClose={close} />}
    {drawer?.type === 'parser_test' && <ParserTestDrawer onClose={close} />}
    {drawer?.type === 'asset_detail' && <AssetDetailDrawer asset={drawer.asset} onClose={close} onCopy={copy} />}
    {drawer?.type === 'store_publish' && <StorePublishDrawer apps={apps} mock={mock} onClose={close} onSync={(target) => void sync(target, 'store_assets')}
      onPublish={(asset) => { setMockStore((current) => [asset, ...current]); notify('已添加 Mock 资源'); close(); }} />}
    {drawer?.type === 'provider_form' && <ProviderFormDrawer editing={drawer.editing} providers={providers} mock={mock} onClose={close}
      onSave={async (provider, edit) => {
        if (mock) setMockProviders((current) => edit ? current.map((item) => item.id === provider.id ? provider : item) : [...current, provider]);
        else { await apiClient.storageProvider(provider); storage.reload(); yaml.reload(); reloadDashboard(); }
        setProbes((current) => { const next = { ...current }; delete next[provider.id]; return next; });
        notify(`已保存存储驱动 ${provider.id}`); close();
      }}
      onDelete={async (id) => {
        if (mock) setMockProviders((current) => current.filter((item) => item.id !== id));
        else { await apiClient.deleteStorageProvider(id); storage.reload(); yaml.reload(); reloadDashboard(); }
        notify(`已删除存储驱动 ${id}`); close();
      }} />}
    {drawer?.type === 'mcp_config' && <McpConfigDrawer mock={mock} onClose={close} onCopy={copy} />}
    {drawer?.type === 'mcp_sandbox' && <McpSandboxDrawer projects={projects ?? []} docs={mock ? INITIAL_DOCS : []} mock={mock} onClose={close} />}
    {drawer?.type === 'doc_sources' && <DocSourcesDrawer apps={apps} projects={projects ?? []} onClose={close} />}
    {drawer?.type === 'crash_detail' && <CrashDetailDrawer crash={drawer.crash} onClose={close} />}
    <div className="fixed bottom-4 right-4 z-[80] flex flex-col gap-2 max-w-sm">
      {toasts.map((toast) => <div key={toast.id} role={toast.error ? 'alert' : 'status'} className="sh-card text-xs shadow-2xl break-all flex items-center gap-2.5 py-2.5 px-3.5"
        style={{ borderColor: toast.error ? 'rgba(239,68,68,0.45)' : 'rgba(16,185,129,0.45)', borderLeft: `3px solid var(--${toast.error ? 'red' : 'green'})` }}>
        <span className="font-bold shrink-0" style={{ color: `var(--${toast.error ? 'red' : 'green'})` }}>{toast.error ? '✕' : '✓'}</span>
        <span className="flex-1">{toast.message}</span>
        <button type="button" className="opacity-60 hover:opacity-100 text-xs cursor-pointer" onClick={() => setToasts((prev) => prev.filter((item) => item.id !== toast.id))} aria-label="关闭提示">✕</button>
      </div>)}
    </div>
  </div>;
}
