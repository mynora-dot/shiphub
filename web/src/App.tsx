import { useCallback, useEffect, useRef, useState } from 'react';
import { Activity, BookOpen, Bug, HardDrive, KeyRound, LayoutDashboard, Lock, Moon, Package, Plus, Search, Settings, ShoppingBag, Sliders, Sun } from 'lucide-react';
import { ApiError, apiClient, errorText, sessionExpiredEvent } from './api/client';
import { useResource } from './api/useResource';
import {
  AppFormDrawer, AppReleasesDrawer, AssetDetailDrawer, CrashDetailDrawer, DocSourcesDrawer, McpConfigDrawer, McpSandboxDrawer,
  ParserTestDrawer, ProviderFormDrawer, SharedAssetPublishDrawer, SharedRepoDrawer, StorePublishDrawer, UpdateSimulatorDrawer,
} from './components/Drawers';
import { Pill, ResourceNotice } from './components/ui';
import { LoginForm } from './components/LoginForm';
import type {
  AdminProfile, AppItem, BackupSnapshot, CrashReportInput, CrashReportItem, JobType, NavView,
  StoragePolicy, StorageProviderItem, StoreAssetItem, StoreFilters, VersionCheckResult,
} from './types/shiphub';
import { AppsView } from './views/AppsView';
import { BetaCrashView } from './views/BetaCrashView';
import { DashboardView } from './views/DashboardView';
import { DocsMcpView } from './views/DocsMcpView';
import { GitHubTokensView } from './views/GitHubTokensView';
import { MonitorView } from './views/MonitorView';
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
    { id: 'monitor', label: '监控中心', icon: Activity },
    { id: 'docs', label: '文档与 MCP', icon: BookOpen },
    { id: 'system', label: '系统设置', icon: Settings },
  ] },
] as const;

const pages = navigation.flatMap(({ items }) => [...items]);
const expiredPrompt = '会话已失效，请重新登录。';

type ActiveModal =
  | { type: 'app_form'; editing: AppItem | null }
  | { type: 'app_releases'; appId: string }
  | { type: 'update_sim' | 'parser_test' | 'store_publish' | 'shared_repo' | 'shared_asset_publish' | 'mcp_config' | 'mcp_sandbox' | 'doc_sources' }
  | { type: 'asset_detail'; asset: StoreAssetItem }
  | { type: 'provider_form'; editing: StorageProviderItem | null }
  | { type: 'crash_detail'; crash: CrashReportItem };

type Connection = 'checking' | 'login' | 'ready' | 'error';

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
      setMessage('无法连接到 ShipHub 后端服务，请检查服务运行状态后重试。');
      setConnection('error');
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

  if (connection === 'ready') return <Console
    profile={profile} onProfileChange={setProfile}
    theme={theme} onTheme={() => setTheme((value) => value === 'dark' ? 'light' : 'dark')}
    onLogout={logout} />;

  return <main className="min-h-screen grid place-items-center p-5">
    <div className="sh-card w-full max-w-[390px] flex flex-col gap-4">
      <div className="flex items-center gap-3"><Logo /><div><h1 className="font-bold text-base">ShipHub 管理后台</h1>
        {connection === 'checking' && <div className="text-xs" style={{ color: 'var(--text-muted)' }}>正在连接 ShipHub 后端</div>}
      </div></div>
      {connection === 'checking' && <ResourceNotice loading />}
      {message && <ResourceNotice error={message} />}
      {connection === 'login' && <LoginForm onLogin={loggedIn} />}
      {connection === 'error' && <button className="sh-btn sh-btn-primary" onClick={() => void connect()}>重新连接</button>}
    </div>
  </main>;
}

function Logo() {
  return <div className="w-8 h-8 rounded-lg grid place-items-center font-bold text-white shrink-0"
    style={{ background: 'linear-gradient(135deg, #6366f1, #06b6d4)' }}>S</div>;
}

function Console({ profile, onProfileChange, theme, onTheme, onLogout }: {
  profile?: AdminProfile;
  onProfileChange: (session: AdminProfile) => void;
  theme: 'dark' | 'light';
  onTheme: () => void;
  onLogout: () => Promise<void>;
}) {
  const [view, setView] = useState<NavView>('dashboard');
  const [modal, setModal] = useState<ActiveModal | null>(null);
  const close = () => setModal(null);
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
  const [monitorDays, setMonitorDays] = useState<7 | 30>(30);
  const [monitorAutoRefresh, setMonitorAutoRefresh] = useState(true);
  const [versionOverride, setVersionOverride] = useState<VersionCheckResult>();
  const [checkingVersion, setCheckingVersion] = useState(false);

  const dashboard = useResource('live', apiClient.dashboard);
  const appsResource = useResource('live', apiClient.apps);
  const storage = useResource('live', apiClient.storage);
  const tokensResource = useResource('live', apiClient.githubTokens);
  const sharedRepoResource = useResource('live', apiClient.sharedRepo);
  const docs = useResource('live', apiClient.projects);
  const yaml = useResource('live', apiClient.configYAML);
  const loadMonitor = useCallback((signal: AbortSignal) => apiClient.systemMonitor(monitorDays, signal), [monitorDays]);
  const monitor = useResource(view === 'monitor' ? String(monitorDays) : null, loadMonitor);
  const alertsResource = useResource(view === 'monitor' ? 'live' : null, apiClient.alertChannels);
  const blacklistResource = useResource(view === 'monitor' ? 'live' : null, apiClient.ipBlacklist);
  const loadVersion = useCallback((signal: AbortSignal) => apiClient.versionCheck(false, signal), []);
  const versionResource = useResource(view === 'monitor' ? 'live' : null, loadVersion);
  const loadJobs = useCallback((signal: AbortSignal) => apiClient.jobs(jobsPage, signal), [jobsPage]);
  const jobs = useResource(String(jobsPage), loadJobs);
  const loadStore = useCallback((signal: AbortSignal) => apiClient.assets(storeFilters, storePage, signal), [storeFilters, storePage]);
  const store = useResource(JSON.stringify([storeFilters, storePage]), loadStore);
  const loadCrashes = useCallback((signal: AbortSignal) => apiClient.crashes(crashApp, crashPage, signal), [crashApp, crashPage]);
  const crashes = useResource(JSON.stringify([crashApp, crashPage]), loadCrashes);

  const apps = appsResource.data ?? [];
  const githubTokens = tokensResource.data?.items ?? [];
  const envFallbackSet = tokensResource.data?.env_fallback_set ?? false;
  const policy = storage.data?.policy;
  const providers = (storage.data?.providers ?? []).map((provider) => ({ ...provider, ...probes[provider.id] }));
  const cacheFiles = storage.data?.cacheFiles ?? [];
  const cacheBytes = storage.data?.cacheBytes ?? 0;
  const projects = docs.data;
  const latest = dashboard.data?.last_backup ?? lastBackup;
  const versionInfo = versionOverride ?? versionResource.data;

  const reloadDashboard = dashboard.reload;
  const reloadJobs = jobs.reload;
  const reloadApps = appsResource.reload;
  const reloadDocs = docs.reload;
  const reloadStore = store.reload;
  const reloadMonitor = monitor.reload;
  const lastSuccess = useRef<string | undefined>(undefined);
  const jobVersion = jobs.data?.items.filter((job) => job.status === 'success').map((job) => job.id).join(',');

  const hasActiveJobs = Boolean(
    jobs.data?.items.some((j) => j.status === 'running' || j.status === 'queued')
    || dashboard.data?.recent_jobs.some((j) => j.status === 'running' || j.status === 'queued'),
  );

  useEffect(() => {
    const intervalMs = hasActiveJobs && (view === 'dashboard' || view === 'system') ? 1500 : 10000;
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'visible') return;
      reloadJobs();
      if (view === 'dashboard' || view === 'system') reloadDashboard();
      if (view === 'monitor' && monitorAutoRefresh) reloadMonitor();
    }, intervalMs);
    return () => window.clearInterval(timer);
  }, [view, hasActiveJobs, monitorAutoRefresh, reloadDashboard, reloadJobs, reloadMonitor]);

  useEffect(() => {
    if (jobsPage !== 1 || jobVersion === undefined) return;
    if (lastSuccess.current !== undefined && lastSuccess.current !== jobVersion) {
      reloadApps(); reloadDocs(); reloadStore();
    }
    lastSuccess.current = jobVersion;
  }, [jobsPage, jobVersion, reloadApps, reloadDocs, reloadStore]);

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
    reloadApps(); reloadDocs(); reloadJobs(); reloadDashboard(); yaml.reload(); reloadMonitor(); sharedRepoResource.reload();
  }

  function navigate(next: NavView) {
    setView(next);
    if (next === 'dashboard') reloadDashboard();
    if (next === 'apps') reloadApps();
    if (next === 'store') reloadStore();
    if (next === 'storage') storage.reload();
    if (next === 'beta') crashes.reload();
    if (next === 'docs') reloadDocs();
    if (next === 'monitor') { reloadMonitor(); alertsResource.reload(); blacklistResource.reload(); }
    if (next === 'system') { yaml.reload(); reloadJobs(); reloadDashboard(); }
  }

  async function checkVersionNow() {
    setCheckingVersion(true);
    try {
      const res = await apiClient.versionCheck(true);
      setVersionOverride(res);
      if (res.error) notify(`版本检查失败：${res.error}`, true);
      else if (res.has_update) notify(`发现新版本 ${res.latest_version}（当前 ${res.current_version}）`);
      else notify(`当前已是最新版本（${res.current_version}）`);
    } catch (error) {
      notify(errorText(error), true);
    } finally {
      setCheckingVersion(false);
    }
  }

  function sync(target: string, kind: JobType = 'full') {
    return perform(async () => {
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
      const result = await apiClient.probe(id);
      setProbes((previous) => ({ ...previous, [id]: result.ok ? { latency_ms: result.latency_ms } : { probe_error: result.error || '驱动探针未通过' } }));
      notify(result.ok ? `${id} 探针通过（${result.latency_ms} ms）` : `${id} 探针失败：${result.error}`, !result.ok);
    } catch (error) {
      setProbes((previous) => ({ ...previous, [id]: { probe_error: errorText(error) } }));
      notify(errorText(error), true);
    } finally { setTestingProvider(null); }
  }

  function purge(key?: string) {
    return perform(async () => {
      const result = await apiClient.purge(key);
      notify(`已清理 ${result.removed} 个缓存对象`);
      storage.reload(); reloadDashboard(); reloadMonitor();
    });
  }

  function report(app: AppItem) {
    return perform(async () => {
      const payload: CrashReportInput = {
        app_version: app.latest_version || '0.1.0', platform: app.platforms[0] || 'windows', os_version: 'ShipHub smoke',
        error_message: 'ShipHub UI test crash', stack_trace: 'Error: ShipHub UI test crash\n  at ShipHub.DiagnosticReport',
      };
      const result = await apiClient.reportCrash(app.id, payload);
      setCrashPage(1);
      crashes.reload();
      notify(`已收到客户端崩溃上报 #${result.id}`);
    });
  }

  const activeRelease = modal?.type === 'app_releases' ? apps.find((app) => app.id === modal.appId) : undefined;
  const dashboardData = dashboard.data;
  const viewResources = {
    dashboard: [dashboard], apps: [appsResource, storage, tokensResource], store: [store, appsResource], storage: [storage],
    tokens: [tokensResource], remoteconfig: [appsResource], beta: [crashes, appsResource], docs: [docs],
    monitor: [monitor], system: [yaml, jobs, dashboard],
  }[view];

  return <div className="grid grid-cols-1 md:grid-cols-[228px_minmax(0,1fr)] h-screen overflow-hidden">
    <aside className="hidden md:flex flex-col border-r p-3.5 gap-4 overflow-y-auto" style={{ background: 'var(--bg-elevated)', borderColor: 'var(--border)' }}>
      <div className="flex items-center gap-2.5 px-1.5 py-1"><Logo /><div className="font-bold text-[15px]">ShipHub</div></div>
      {navigation.map((group) => <nav key={group.title} aria-label={group.title}>
        <div className="text-xs px-2.5 mb-1 font-semibold" style={{ color: 'var(--text-muted)' }}>{group.title}</div>
        <div className="flex flex-col gap-0.5">{group.items.map(({ id, label, icon: Icon }) => <button key={id} onClick={() => navigate(id)}
          aria-current={view === id ? 'page' : undefined} className="flex items-center gap-2.5 px-2.5 py-2 rounded-lg text-[13px] cursor-pointer border text-left"
          style={{ background: view === id ? 'var(--accent-soft)' : 'transparent', color: view === id ? 'var(--text)' : 'var(--text-muted)', borderColor: view === id ? 'var(--accent)' : 'transparent' }}>
          <Icon size={15} /><span className="flex-1">{label}</span>
          {id === 'monitor' && versionInfo?.has_update && <Pill tone="amber">新版本</Pill>}
        </button>)}</div>
      </nav>)}
      <button type="button" onClick={() => navigate('monitor')}
        className="mt-auto rounded-lg border p-2.5 text-left text-xs flex flex-col gap-1 cursor-pointer"
        style={{ borderColor: 'var(--border)', background: 'var(--bg-hover)' }}>
        <div className="flex items-center justify-between gap-2">
          <span className="font-mono font-semibold">{monitor.data?.version.current ?? versionInfo?.current_version ?? 'ShipHub'}</span>
          <Pill tone={monitor.data?.database.status === 'error' ? 'red' : versionInfo?.has_update ? 'amber' : 'green'}>
            {monitor.data?.database.status === 'error' ? '异常' : versionInfo?.has_update ? `可升 ${versionInfo.latest_version}` : '运行中'}
          </Pill>
        </div>
        {monitor.data && <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>DB {monitor.data.database.latency_ms}ms · {monitor.data.runtime.goroutines} 协程</div>}
      </button>
    </aside>
    <div className="flex flex-col overflow-hidden min-w-0">
      <header className="min-h-14 border-b px-4 py-2 flex items-center justify-between flex-wrap gap-2 shrink-0"
        style={{ background: 'var(--bg-elevated)', borderColor: 'var(--border)' }}>
        <h1 className="hidden md:block font-semibold text-[15px]">{pages.find((page) => page.id === view)?.label}</h1>
        <select aria-label="页面导航" className="sh-select md:hidden" value={view} onChange={(e) => navigate(e.target.value as NavView)}>
          {pages.map((page) => <option key={page.id} value={page.id}>{page.label}</option>)}
        </select>
        <div className="flex items-center gap-2 flex-wrap">
          <button className="sh-btn sh-btn-sm" onClick={() => setModal({ type: 'update_sim' })}><Search size={13} /> 更新联调</button>
          <button className="sh-btn sh-btn-sm" onClick={onTheme} aria-label="切换主题">{theme === 'dark' ? <Sun size={13} /> : <Moon size={13} />}</button>
          <button className="sh-btn sh-btn-sm" onClick={() => void perform(onLogout)} disabled={busy}><Lock size={13} /> 退出登录</button>
          <button className="sh-btn sh-btn-primary sh-btn-sm" onClick={() => setModal({ type: 'app_form', editing: null })}><Plus size={13} /> 新增应用</button>
        </div>
      </header>
      <main className="flex-1 overflow-y-auto p-4 md:p-5 space-y-3">
        {viewResources.map((resource, index) => <ResourceNotice key={index} loading={resource.loading && resource.data === undefined} error={resource.error} retry={resource.reload} />)}
        {view === 'dashboard' && dashboardData && <DashboardView data={dashboardData} apps={apps} policy={policy} docsProjects={projects?.length} busy={busy}
          onNavigate={navigate} onOpenAddApp={() => setModal({ type: 'app_form', editing: null })} onOpenUpdateSim={() => setModal({ type: 'update_sim' })}
          onGlobalSync={() => void sync('all')} onRunBackup={() => void backup()} />}
        {view === 'apps' && appsResource.data && <AppsView apps={apps} providers={providers} busy={busy} onSyncApp={(id) => void sync(id)}
          onAddApp={() => setModal({ type: 'app_form', editing: null })} onEditApp={(app) => setModal({ type: 'app_form', editing: app })}
          onOpenReleases={(app) => setModal({ type: 'app_releases', appId: app.id })} onOpenUpdateSim={() => setModal({ type: 'update_sim' })}
          onOpenParserTest={() => setModal({ type: 'parser_test' })} />}
        {view === 'store' && <StoreView apps={apps} assets={store.data} sharedRepo={sharedRepoResource.data} filters={storeFilters} busy={busy}
          onFilters={(filters) => { setStoreFilters(filters); setStorePage(1); }} onPage={setStorePage}
          onSelectAsset={(asset) => setModal({ type: 'asset_detail', asset })}
          onOpenSharedRepo={() => setModal({ type: 'shared_repo' })}
          onOpenPublishShared={() => setModal({ type: 'shared_asset_publish' })}
          onOpenPublish={() => setModal({ type: 'store_publish' })}
          onRebuildIndex={() => void sync('all', 'store_assets')} />}
        {view === 'storage' && policy && <StorageView apps={apps} policy={policy} providers={providers} cacheFiles={cacheFiles} cacheBytes={cacheBytes} busy={busy} testingId={testingProvider}
          onUpdatePolicy={(patch: Partial<StoragePolicy>) => perform(async () => {
            await apiClient.storagePolicy(patch); storage.reload(); yaml.reload(); reloadDashboard(); reloadMonitor();
            notify('已保存存储策略');
          })} onAddProvider={() => setModal({ type: 'provider_form', editing: null })} onEditProvider={(editing) => setModal({ type: 'provider_form', editing })}
          onTestProvider={(id) => void probe(id)} onRemoveCacheFile={(key) => void purge(key)} onPurgeColdCache={() => void purge()} />}
        {view === 'tokens' && <GitHubTokensView tokens={githubTokens} envFallbackSet={envFallbackSet} busy={busy}
          onCreate={async (input) => {
            await apiClient.createGitHubToken(input);
            tokensResource.reload();
            notify(`已加密保存凭证 ${input.id}`);
          }}
          onUpdate={async (id, input) => {
            await apiClient.updateGitHubToken(id, input);
            tokensResource.reload();
            notify(`已更新凭证 ${id}`);
          }}
          onDelete={async (id) => {
            await apiClient.deleteGitHubToken(id);
            tokensResource.reload();
            notify(`已删除凭证 ${id}`);
          }}
          onTest={async (id, repo) => apiClient.testGitHubToken(id, repo)} onNotify={notify} />}
        {view === 'remoteconfig' && <RemoteConfigView apps={apps} onNotify={notify} onSaveConfig={(id, data) => apiClient.saveConfig(id, data)} />}
        {view === 'beta' && <BetaCrashView apps={apps} crashes={crashes.data}
          busy={busy} crashApp={crashApp} onCrashApp={(id) => { setCrashApp(id); setCrashPage(1); }} onCrashPage={setCrashPage}
          onSelectCrash={(crash) => setModal({ type: 'crash_detail', crash })} onSimulateCrash={(app) => void report(app)}
          onAddWhitelist={async (id, device_id, note) => {
            await apiClient.addWhitelist(id, device_id, note);
            notify('设备已加入白名单');
          }} onRemoveWhitelist={async (entry) => {
            await apiClient.removeWhitelist(entry.app_id, entry.device_id);
            notify('设备已移出白名单');
          }} onNotify={notify} />}
        {view === 'docs' && <DocsMcpView projects={projects}
          onOpenDocSources={() => setModal({ type: 'doc_sources' })} onOpenMcpConfig={() => setModal({ type: 'mcp_config' })} onOpenMcpSandbox={() => setModal({ type: 'mcp_sandbox' })} />}
        {view === 'monitor' && <MonitorView monitor={monitor.data} days={monitorDays} onDaysChange={setMonitorDays}
          autoRefresh={monitorAutoRefresh} onAutoRefreshChange={setMonitorAutoRefresh}
          versionInfo={versionInfo} checkingVersion={checkingVersion}
          alerts={alertsResource.data ?? []} blacklist={blacklistResource.data ?? []}
          onRefreshMonitor={reloadMonitor} onCheckVersion={() => void checkVersionNow()}
          onReloadAlerts={alertsResource.reload} onReloadBlacklist={blacklistResource.reload} onNotify={notify} />}
        {view === 'system' && <SystemView config={yaml.data}
          profile={profile} onProfileChange={onProfileChange}
          backups={latest ? [latest] : []} jobs={jobs.data} webhooks={jobs.data?.webhooks ?? []} busy={busy}
          onCopyYaml={(value) => void copy(value, '已复制 apps.yaml')} onValidateYaml={() => {
            void perform(async () => {
              const res = await apiClient.configYAML();
              yaml.reload();
              if (res.valid) notify('apps.yaml 校验通过，当前配置生效中');
              else notify(`apps.yaml 校验失败：${res.error}`, true);
            });
          }} onSync={(kind) => void sync('all', kind)} onRunBackup={() => void backup()} onPage={setJobsPage} />}
      </main>
    </div>
    {modal?.type === 'app_form' && <AppFormDrawer editing={modal.editing} providers={providers} githubTokens={githubTokens} onClose={close}
      onSave={async (item, edit) => {
        await apiClient.saveApp(item, edit); refreshConfig(); tokensResource.reload();
        notify(edit ? `已保存 ${item.id}` : `已新增 ${item.id}`); close();
      }} onToggleEnabled={async (id) => {
        const app = apps.find((item) => item.id === id);
        if (!app) return;
        await apiClient.setAppEnabled(id, !app.enabled); refreshConfig();
        notify(app.enabled ? '应用已停用' : '应用已启用'); close();
      }} onDelete={async (id) => {
        await apiClient.deleteApp(id); refreshConfig(); reloadStore();
        if (crashApp === id) { setCrashApp(''); setCrashPage(1); }
        notify(`已移除应用 ${id}`); close();
      }} />}
    {activeRelease && <AppReleasesDrawer key={activeRelease.id} app={activeRelease} onClose={close}
      onUpdateMinVersion={async (id, versions) => {
        await apiClient.minVersion(id, versions); refreshConfig();
        notify('已保存最低兼容版本');
      }} onUpdateRelease={async (id, releaseId, patch) => {
        await apiClient.updateRelease(id, releaseId, patch); reloadApps(); reloadDashboard();
        notify('已保存版本策略');
      }} />}
    {modal?.type === 'update_sim' && <UpdateSimulatorDrawer apps={apps} onClose={close} />}
    {modal?.type === 'parser_test' && <ParserTestDrawer onClose={close} />}
    {modal?.type === 'asset_detail' && <AssetDetailDrawer asset={modal.asset} onClose={close} onCopy={copy} />}
    {modal?.type === 'store_publish' && <StorePublishDrawer apps={apps} sharedRepo={sharedRepoResource.data} onClose={close} onSync={(target) => void sync(target, 'store_assets')} />}
    {modal?.type === 'shared_repo' && <SharedRepoDrawer
      config={sharedRepoResource.data}
      githubTokens={githubTokens}
      envFallbackSet={envFallbackSet}
      onClose={close}
      onSave={async (next) => {
        await apiClient.saveSharedRepo(next);
        refreshConfig();
        tokensResource.reload();
        notify(next.enabled ? `已保存共享资源仓 ${next.repo}` : '已停用跨应用共享资源仓');
        close();
      }}
    />}
    {modal?.type === 'shared_asset_publish' && <SharedAssetPublishDrawer
      sharedRepo={sharedRepoResource.data}
      githubTokens={githubTokens}
      envFallbackSet={envFallbackSet}
      providers={providers}
      onClose={close}
      onOpenSharedRepo={() => setModal({ type: 'shared_repo' })}
      onIndexed={() => {
        reloadStore();
        reloadJobs();
      }}
      onViewSharedAssets={() => {
        setStoreFilters({ scope: 'shared' });
        setStorePage(1);
        reloadStore();
        close();
      }}
    />}
    {modal?.type === 'provider_form' && <ProviderFormDrawer editing={modal.editing} providers={providers} onClose={close}
      onSave={async (provider) => {
        await apiClient.storageProvider(provider); storage.reload(); yaml.reload(); reloadDashboard(); reloadMonitor();
        setProbes((current) => { const next = { ...current }; delete next[provider.id]; return next; });
        notify(`已保存存储驱动 ${provider.id}`); close();
      }}
      onDelete={async (id) => {
        await apiClient.deleteStorageProvider(id); storage.reload(); yaml.reload(); reloadDashboard(); reloadMonitor();
        notify(`已删除存储驱动 ${id}`); close();
      }} />}
    {modal?.type === 'mcp_config' && <McpConfigDrawer projects={projects ?? []} onClose={close} onCopy={copy} />}
    {modal?.type === 'mcp_sandbox' && <McpSandboxDrawer projects={projects ?? []} onClose={close} />}
    {modal?.type === 'doc_sources' && <DocSourcesDrawer apps={apps} projects={projects ?? []} onClose={close} />}
    {modal?.type === 'crash_detail' && <CrashDetailDrawer crash={modal.crash} onClose={close} />}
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
