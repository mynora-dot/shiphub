package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"shiphub/internal/adminauth"
	"shiphub/internal/api"
	"shiphub/internal/backup"
	"shiphub/internal/config"
	"shiphub/internal/crash"
	"shiphub/internal/db"
	"shiphub/internal/docs"
	"shiphub/internal/github"
	"shiphub/internal/mcp"
	"shiphub/internal/monitor"
	"shiphub/internal/remoteconfig"
	"shiphub/internal/scheduler"
	"shiphub/internal/storage"
	"shiphub/internal/store"
	"shiphub/internal/token"
	"shiphub/internal/update"
)

type Runtime struct {
	Config  *config.Manager
	DB      *db.DB
	Handler http.Handler
	api     *api.Server
	jobs    *scheduler.Scheduler
	updates *update.Service
	docs    *docs.Service
	store   *store.Service
	metrics *db.Metrics
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	log     *slog.Logger
}

func Open(parent context.Context, env config.Env, log *slog.Logger, gh *github.Client) (*Runtime, error) {
	ctx, cancel := context.WithCancel(parent)
	if log == nil {
		log = slog.Default()
	}
	ready := false
	defer func() {
		if !ready {
			cancel()
		}
	}()
	if err := config.InitFile(env.ConfigPath, env.LocalCacheMaxMB); err != nil {
		return nil, err
	}
	stores, err := storage.NewManager(env.DataDir)
	if err != nil {
		return nil, err
	}
	database, err := db.Open(ctx, filepath.Join(env.DataDir, "shiphub.db"))
	if err != nil {
		return nil, err
	}
	defer func() {
		if !ready {
			database.Close()
		}
	}()
	if err := adminauth.Bootstrap(ctx, database, env); err != nil {
		return nil, err
	}
	stores.ResolveCredentials = func(name string) (string, string, string, bool, error) {
		c, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		id, sec, sess, err := database.GetStorageCredentials(c, env.HMACSecret, name)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", "", false, nil
		}
		if err != nil {
			return "", "", "", false, err
		}
		if id == "" || sec == "" {
			return "", "", "", false, nil
		}
		return id, sec, sess, true, nil
	}
	stores.ResolveCDNKey = func(name string) (string, bool, error) {
		c, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		key, err := database.GetStorageCDNKey(c, env.HMACSecret, name)
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return key, key != "", nil
	}
	env.AdminPassword = ""
	jobs := scheduler.New(database, log)
	jobs.JobTimeout = env.SyncTimeout
	r := &Runtime{DB: database, jobs: jobs, log: log, cancel: cancel, metrics: db.NewMetrics(database)}
	cfg, err := config.Open(env.ConfigPath, env.LocalCacheMaxMB, func(candidate *config.Config) error {
		if err := stores.Prepare(candidate); err != nil {
			return err
		}
		applyCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		return database.ReconcileApps(applyCtx, candidate)
	}, func(previous, current *config.Config) { r.configChanged(ctx, previous, current) })
	if err != nil {
		return nil, err
	}
	r.Config = cfg
	r.updates = &update.Service{DB: database, Config: cfg.Get, Storage: stores, GitHub: gh,
		TransferTimeout: env.SyncTimeout,
		Signer:          token.New(env.HMACSecret, nil), Metrics: r.metrics, PublicURL: env.PublicURL, Context: ctx,
		ResolveToken: func(c context.Context, tokenID string) (string, error) { return r.resolveToken(c, env, tokenID) },
		Retry:        func(id string) { r.enqueue(ctx, api.Tasks(cfg.Get(), id, "release", "cron")) }}
	r.docs = &docs.Service{DB: database, Config: cfg.Get, GitHub: gh, Storage: stores}
	r.store = &store.Service{DB: database, Config: cfg.Get, GitHub: gh, Storage: stores, PublicURL: env.PublicURL, Link: r.updates.Link}
	r.updates.StoreDownload = r.store.Download
	mcpServer := &mcp.Server{Docs: r.docs, Token: func() string { return env.MCPToken }, PublicURL: env.PublicURL, Dev: env.Dev, Context: ctx}
	backupService := &backup.Service{
		Directory: filepath.Join(env.DataDir, "backups"), Passphrase: env.BackupPassphrase, Remote: env.BackupProvider,
		Config: cfg.Get, YAML: cfg.YAML, Storage: stores,
		Snapshot: func(ctx context.Context, file string) error { return db.CopySnapshot(ctx, database.Read, file) },
	}
	monitorSvc := monitor.New(database)
	if err := monitorSvc.LoadBlacklist(ctx); err != nil {
		log.Error("load ip blacklist failed", "error", err)
	}
	r.updates.OnDownload = monitorSvc.RecordIPTraffic
	r.api = &api.Server{
		Options: api.Options{Dev: env.Dev, TrustedProxies: env.TrustedProxies, Logger: log, Health: r.health},
		Env:     env, Config: cfg, DB: database, Storage: stores, Updates: r.updates, Docs: r.docs, Store: r.store,
		GitHub: gh, MCP: mcpServer, Jobs: jobs, Metrics: r.metrics, Monitor: monitorSvc, Crashes: crash.Service{DB: database},
		RemoteConfig: remoteconfig.Service{DB: database},
		Backup:       backupService,
	}
	handler, err := r.api.Router()
	if err != nil {
		return nil, err
	}
	r.Handler = handler
	jobs.Run = func(c context.Context, task scheduler.Task) (string, error) {
		summary, err := r.sync(c, env, task)
		if err != nil && r.api.Monitor != nil {
			r.api.Monitor.Notify(c, "sync_failed", task.Target+":"+task.Kind,
				"同步任务执行失败："+task.Target,
				"类型 "+task.Kind+"，错误："+err.Error())
		}
		return summary, err
	}
	if err := cfg.Watch(ctx, func(err error) { log.Error("apps.yaml reload failed", "error", err) }); err != nil {
		return nil, err
	}
	if err := jobs.Start(ctx, 3); err != nil {
		return nil, err
	}
	if env.SyncInterval <= 0 {
		env.SyncInterval = 30 * time.Minute
	}
	r.enqueue(ctx, api.Tasks(cfg.Get(), "all", "full", "cron"))
	if err := r.api.Crashes.Prune(ctx); err != nil {
		log.Error("crash retention cleanup failed", "error", err)
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.maintenance(ctx, env.SyncInterval)
	}()
	ready = true
	return r, nil
}

func (r *Runtime) Close() error {
	r.cancel()
	r.wg.Wait()
	r.jobs.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return errors.Join(r.metrics.Flush(ctx), r.DB.Close())
}

func (r *Runtime) health(request *http.Request) error {
	// Invalid edits are reported in Admin while the last valid snapshot stays live.
	if r.Config.Get() == nil {
		return errors.New("configuration not loaded")
	}
	return r.DB.Health(request.Context())
}

func (r *Runtime) enqueue(parent context.Context, tasks []scheduler.Task) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if _, err := r.jobs.Enqueue(ctx, tasks, nil); err != nil && parent.Err() == nil {
		r.log.Error("enqueue synchronization failed", "error", err)
	}
}

func (r *Runtime) configChanged(ctx context.Context, before, after *config.Config) {
	var tasks []scheduler.Task
	policyChanged := before.StoragePolicy != after.StoragePolicy || !reflect.DeepEqual(before.StorageProviders, after.StorageProviders)
	for _, app := range after.Apps {
		old, exists := before.App(app.ID)
		if app.Active() && (!exists || !old.Active() || policyChanged || old.Repo != app.Repo ||
			old.Branch != app.Branch || old.Private != app.Private || old.GitHubTokenID != app.GitHubTokenID || old.AssetsBranch != app.AssetsBranch ||
			old.AssetsRepo != app.AssetsRepo || old.Storage != app.Storage || !reflect.DeepEqual(old.AutoOSSThresholdMB, app.AutoOSSThresholdMB) ||
			*old.Modules != *app.Modules || old.UpdaterAdapters != app.UpdaterAdapters || !reflect.DeepEqual(old.DocPaths, app.DocPaths) ||
			!reflect.DeepEqual(old.Platforms, app.Platforms) || !reflect.DeepEqual(old.AssetMatchRules, app.AssetMatchRules)) {
			tasks = append(tasks, scheduler.Task{Target: app.ID, Kind: "full", Trigger: "config_add"})
		} else if app.Active() && app.Modules.Updates && old.KeepLatestOnly != app.KeepLatestOnly {
			tasks = append(tasks, scheduler.Task{Target: app.ID, Kind: "release", Trigger: "config_add"})
		}
	}
	docsPolicyChanged := before.StoragePolicy.DocsStorage != after.StoragePolicy.DocsStorage
	if after.GlobalDocs.Enabled && (docsPolicyChanged || !reflect.DeepEqual(before.GlobalDocs, after.GlobalDocs)) {
		tasks = append(tasks, scheduler.Task{Target: "global", Kind: "docs", Trigger: "config_add"})
	}
	if docsPolicyChanged {
		for _, app := range after.Apps {
			if app.Active() && app.Modules.Docs {
				tasks = append(tasks, scheduler.Task{Target: app.ID, Kind: "docs", Trigger: "config_add"})
			}
		}
	}
	if after.SharedAssetsRepo.Enabled && (policyChanged || !reflect.DeepEqual(before.SharedAssetsRepo, after.SharedAssetsRepo)) {
		tasks = append(tasks, scheduler.Task{Target: "shared_assets", Kind: "store_assets", Trigger: "config_add"})
	}
	r.enqueue(ctx, tasks)
}

func (r *Runtime) maintenance(ctx context.Context, interval time.Duration) {
	poll, purge, flush := time.NewTicker(interval), time.NewTicker(time.Hour), time.NewTicker(10*time.Second)
	probeTick, sslTick := time.NewTicker(30*time.Minute), time.NewTicker(6*time.Hour)
	defer poll.Stop()
	defer purge.Stop()
	defer flush.Stop()
	defer probeTick.Stop()
	defer sslTick.Stop()
	var probing, checkingSSL atomic.Bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			r.enqueue(ctx, api.Tasks(r.Config.Get(), "all", "full", "cron"))
		case <-probeTick.C:
			if probing.CompareAndSwap(false, true) {
				go func() {
					defer probing.Store(false)
					pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
					defer cancel()
					r.api.ProbeRemoteProviders(pctx, r.Config.Get())
				}()
			}
		case <-sslTick.C:
			if r.api.Monitor != nil && checkingSSL.CompareAndSwap(false, true) {
				go func() {
					defer checkingSSL.Store(false)
					sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
					defer cancel()
					r.api.Monitor.CheckAllSSL(sctx, r.api.Env.PublicURL, r.Config.Get(), true)
				}()
			}
		case <-purge.C:
			if err := r.api.CleanupCache(ctx); err != nil && ctx.Err() == nil {
				r.log.Error("cache eviction failed", "error", err)
			}
			if err := r.api.Crashes.Prune(ctx); err != nil && ctx.Err() == nil {
				r.log.Error("crash retention cleanup failed", "error", err)
			}
			if r.api.Monitor != nil {
				r.api.Monitor.PruneProbes(ctx)
				r.api.Monitor.PruneSecurity(ctx)
			}
		case <-flush.C:
			if err := r.metrics.Flush(ctx); err != nil && ctx.Err() == nil {
				r.log.Error("metrics flush failed", "error", err)
			}
			if r.api.Monitor != nil {
				if err := r.api.Monitor.FlushIPTraffic(ctx); err != nil && ctx.Err() == nil {
					r.log.Error("ip traffic flush failed", "error", err)
				}
			}
		}
	}
}

func (r *Runtime) resolveToken(ctx context.Context, env config.Env, tokenID string) (string, error) {
	if strings.TrimSpace(tokenID) == "" {
		return env.GitHubToken, nil
	}
	rec, err := r.DB.GetGitHubToken(ctx, tokenID)
	if err != nil {
		return "", err
	}
	return db.DecryptGitHubToken(env.HMACSecret, rec.ID, rec.TokenEnc)
}

func (r *Runtime) sync(ctx context.Context, env config.Env, task scheduler.Task) (string, error) {
	cfg := r.Config.Get()
	matches := func(repo string) bool { return task.Repo == "" || strings.EqualFold(repo, task.Repo) }
	withToken := func(base context.Context, tokenID string) (context.Context, error) {
		tok, err := r.resolveToken(base, env, tokenID)
		if err != nil {
			return base, err
		}
		return github.WithToken(base, tok), nil
	}
	if task.Target == "global" {
		if cfg.GlobalDocs.Enabled && matches(cfg.GlobalDocs.Repo) {
			tctx, err := withToken(ctx, cfg.GlobalDocs.GitHubTokenID)
			if err != nil {
				return "", err
			}
			scheduler.ReportProgress(ctx, scheduler.Progress{Stage: "同步全局文档", CurrentItem: cfg.GlobalDocs.Repo})
			return r.docs.Sync(tctx, task.Target, cfg.GlobalDocs)
		}
		return "global docs disabled or source changed", nil
	}
	if task.Target == "shared_assets" {
		source := cfg.SharedAssetsRepo
		if source.Enabled && matches(source.Repo) {
			tctx, err := withToken(ctx, source.GitHubTokenID)
			if err != nil {
				return "", err
			}
			scheduler.ReportProgress(ctx, scheduler.Progress{Stage: "同步共享商店资源", CurrentItem: source.Repo})
			return r.store.Sync(tctx, cfg, "shared", source, config.App{})
		}
		return "shared asset registry disabled or source changed", nil
	}
	app, ok := cfg.App(task.Target)
	if !ok || !app.Active() {
		return "app disabled or removed", nil
	}
	appCtx, err := withToken(ctx, app.GitHubTokenID)
	if err != nil {
		return "", err
	}
	var summaries []string
	var result error
	add := func(summary string, e error) {
		if summary != "" {
			summaries = append(summaries, summary)
		}
		result = errors.Join(result, e)
	}
	if (task.Kind == "full" || task.Kind == "release") && app.Modules.Updates && matches(app.Repo) {
		add(r.updates.Sync(appCtx, cfg, app, task.ReleaseID, task.Action))
	}
	if ctx.Err() == nil && (task.Kind == "full" || task.Kind == "docs") && app.Modules.Docs && matches(app.Repo) {
		scheduler.ReportProgress(ctx, scheduler.Progress{Stage: "同步文档", CurrentItem: app.Repo})
		summary, err := r.docs.Sync(appCtx, app.ID, app.MainRepo())
		add(summary, err)
		if err == nil {
			_, err := r.DB.Write.ExecContext(ctx, `UPDATE apps SET last_docs_sync_at=CURRENT_TIMESTAMP WHERE id=? AND repo=? COLLATE NOCASE`, app.ID, app.Repo)
			result = errors.Join(result, err)
		}
	}
	if ctx.Err() == nil && (task.Kind == "full" || task.Kind == "store_assets") && app.Modules.Store && app.AssetsRepo != "" && matches(app.AssetsRepo) {
		scheduler.ReportProgress(ctx, scheduler.Progress{Stage: "同步商店资源", CurrentItem: app.AssetsRepo})
		add(r.store.Sync(appCtx, cfg, app.ID, config.Repository{
			Enabled: true, Repo: app.AssetsRepo, Branch: app.AssetsBranch, Private: app.Private, GitHubTokenID: app.GitHubTokenID,
		}, app))
	}
	if result == nil {
		result = ctx.Err()
	}
	return scheduler.Summaries(summaries), result
}
