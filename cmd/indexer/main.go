package main

import (
	"context"
	"errors"
	"flag"
	"hash/fnv"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/api"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/app"
	evmclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/client"
	evmfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/finality"
	evmplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/planner"
	evmscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/scanner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/tokenmeta"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/config"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scheduler"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/observability/logging"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/observability/metrics"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/postgres"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/webhook"
)

// networkStore 组合启动期网络注册、任务落表与采集读写所需能力，统一兼容 PG 与内存实现。
// networkStore groups network registration, task syncing, and ingest operations across PG and memory stores.
type networkStore interface {
	ports.IngestStore
	ports.QueryStore
	tokenmeta.TokenMetaStore
	EnsureNetwork(ctx context.Context, ident model.NetworkIdentity) (uint64, error)
	SyncTasks(ctx context.Context, chainNetworkID uint64, tasks []model.TaskSpec) error
	Close() error
}

// pgAddressLoader 将 IngestPostgresStore.ListWatchedAddressUpdatesSince 适配为 scope.AddressLoader 接口。
// pgAddressLoader adapts PostgreSQL watched_address reads to scope.AddressLoader without coupling layers.
type pgAddressLoader struct {
	store          *postgres.IngestPostgresStore
	chainNetworkID uint64
}

// LoadAddressUpdatesSince 读取指定网络 id > afterID 的监听地址变更记录。
// LoadAddressUpdatesSince fetches watched address updates past afterID for the bound network.
func (l pgAddressLoader) LoadAddressUpdatesSince(ctx context.Context, afterID uint64, limit int) ([]scope.AddressUpdate, error) {
	rows, err := l.store.ListWatchedAddressUpdatesSince(ctx, l.chainNetworkID, afterID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]scope.AddressUpdate, 0, len(rows))
	for _, r := range rows {
		out = append(out, scope.AddressUpdate{ID: r.ID, Address: r.Address, Enabled: r.Enabled})
	}
	return out, nil
}

// pgDeliveryStore 将 IngestPostgresStore 的 Webhook 队列表操作适配为 webhook.DeliveryStore。
// pgDeliveryStore adapts PostgreSQL webhook_delivery persistence to webhook.DeliveryStore.
type pgDeliveryStore struct {
	store *postgres.IngestPostgresStore
}

// ListDueDeliveries 读取到期 Webhook 任务并转换为 webhook.DueDelivery。
// ListDueDeliveries loads due webhook rows and converts them into webhook.DueDelivery values.
func (s pgDeliveryStore) ListDueDeliveries(ctx context.Context, chainNetworkID uint64, limit int) ([]webhook.DueDelivery, error) {
	rows, err := s.store.ListDueWebhookDeliveries(ctx, chainNetworkID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]webhook.DueDelivery, 0, len(rows))
	for _, r := range rows {
		out = append(out, webhook.DueDelivery{
			ID:           r.ID,
			EndpointURL:  r.EndpointURL,
			SecretEnvKey: r.SecretEnvKey,
			EventID:      r.EventID,
			Payload:      r.Payload,
			AttemptCount: r.AttemptCount,
		})
	}
	return out, nil
}

// MarkDeliveryResult 将投递结果持久化回 webhook_delivery 表。
// MarkDeliveryResult persists a webhook delivery attempt outcome back to PostgreSQL.
func (s pgDeliveryStore) MarkDeliveryResult(ctx context.Context, id int64, outcome webhook.DeliveryOutcome) error {
	return s.store.UpdateWebhookDeliveryResult(
		ctx, id, outcome.Status, outcome.AttemptCount, outcome.HTTPStatus, outcome.LastError, outcome.NextRetryAt,
	)
}

// main 解析运行模式与分层 YAML 配置路径，装配并启动多链索引服务。
// main parses --mode and YAML config paths, wires dependencies, and runs the indexer service.
func main() {
	// 声明命令行参数 --mode（返回 *string 指针，默认值 "all"）。
	// Define CLI flag --mode (returns a *string pointer defaulting to "all").
	modeFlag := flag.String("mode", string(app.ModeAll), "runtime mode: all | indexer | api")
	// 声明环境 YAML 配置路径参数 --config（默认 configs/test.yaml）。
	// Define CLI flag --config for the environment YAML path (defaults to configs/test.yaml).
	configFlag := flag.String("config", "configs/test.yaml", "environment YAML config path")
	// 声明基础默认 YAML 配置路径参数 --base-config（默认 configs/config.yaml）。
	// Define CLI flag --base-config for the shared defaults YAML path (defaults to configs/config.yaml).
	baseConfigFlag := flag.String("base-config", "configs/config.yaml", "base defaults YAML config path")
	// 真正扫描命令行参数并写入上面的三个指针；不调用则永远是默认值。
	// Parse CLI arguments and populate the pointers above; otherwise defaults remain.
	flag.Parse()

	// 解引用 *modeFlag 并校验是否为合法枚举（all / indexer / api）。
	// Dereference *modeFlag and validate it is one of all, indexer, or api.
	mode, err := app.ParseMode(*modeFlag)
	if err != nil {
		slog.Error("invalid mode flag", "err", err)
		os.Exit(1)
	}

	// 创建可被系统信号（Ctrl+C / docker stop）自动取消的根上下文，实现优雅停机。
	// Create a root context canceled on SIGINT or SIGTERM for graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 调用核心运行函数；忽略正常的 context.Canceled 退出。
	// Execute the core runtime; exit non-zero on any error other than context.Canceled.
	if err := run(ctx, stop, mode, *baseConfigFlag, *configFlag); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("indexer exited with error", "err", err)
		os.Exit(1)
	}
	slog.Info("graceful shutdown complete")
}

// run 加载分层 YAML 配置，为每条已启用 EVM 链创建独立 Ingestor，并交给 Scheduler 并发调度。
// run loads YAML config, builds an Ingestor per enabled EVM chain, and runs them concurrently via Scheduler.
func run(ctx context.Context, stop context.CancelFunc, mode app.Mode, basePath, envPath string) error {
	// 1. 分层加载 YAML 配置并展开 ${ENV_VAR} 占位符、执行 Fail-Fast 强校验。
	// 1. Load layered YAML config, expand ${ENV_VAR} placeholders, and validate fail-fast.
	cfg, err := config.LoadYAML(basePath, envPath)
	if err != nil {
		return err
	}
	// 2. 初始化结构化日志器（支持 text / json）。
	// 2. Initialize structured logger (text or json).
	logger, err := logging.New(cfg.Logging.Level, cfg.Logging.Format)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	// 3. 筛选所有 enabled: true 且适配器为 evm 的链配置（支持同时监听多条链）。
	// 3. Collect all enabled EVM chain configs so multiple chains run concurrently.
	var targets []config.ChainConfig
	for _, ch := range cfg.Chains {
		if ch.Enabled && ch.Adapter == model.ChainTypeEVM {
			targets = append(targets, ch)
		}
	}
	if len(targets) == 0 {
		return errors.New("no enabled evm chain found in config")
	}

	// 4. 初始化共享存储实例（配置了 DSN 用 PostgreSQL，留空则退回内存模式）。
	// 4. Initialize the shared store (PostgreSQL when DSN is set, otherwise in-memory).
	var (
		st      networkStore
		pgStore *postgres.IngestPostgresStore
	)
	if cfg.Database.DSN != "" {
		pg, err := postgres.NewIngestPostgresStore(ctx, cfg.Database.DSN)
		if err != nil {
			return err
		}
		pgStore = pg
		st = pg
		logger.Info("using PostgreSQL store", "env", cfg.Environment, "chains", len(targets))
	} else {
		st = memory.NewIngestMemoryStore()
		logger.Warn("database.dsn empty; using ephemeral in-memory store", "env", cfg.Environment, "chains", len(targets))
	}
	defer func() { _ = st.Close() }()

	// 5. 构建默认静态注册表（内置 Scope 与 erc20_transfer@v1 解码器）。
	// 5. Build static registries containing built-in Scopes and erc20_transfer@v1 decoder.
	regs, err := app.BuildDefaultRegistries()
	if err != nil {
		return err
	}

	// 6. 初始化 Prometheus 指标注册表并标记服务在线。
	// 6. Initialize the Prometheus metrics registry and mark indexer_up = 1.
	met := metrics.NewRegistry()
	met.SetGauge("indexer_up", 1)

	// 7. 为每条启用的链分别建连、防混库校验、同步 indexer_task、装配独立 Worker。
	// 7. For each enabled chain, dial RPC, verify identity, sync indexer_task rows, and build a Worker.
	var (
		workers        []scheduler.Worker
		bgJobs         []func(context.Context)
		netTargets     []api.NetworkTarget
		primaryAdapter ports.ChainAdapter
		primaryNetID   uint64
	)
	for _, target := range targets {
		logger.Info("initializing chain worker",
			"network", target.Key,
			"mode", mode,
			"rpc", logging.RedactURL(target.RPCURL),
			"tasks", len(target.Tasks),
		)

		adapter, err := evmclient.Dial(ctx, target.RPCURL, evmclient.Options{
			Network:    target.Key,
			RPCTimeout: target.RPCTimeout,
			Retry: evmclient.RetryConfig{
				MaxRetries: target.RPCMaxRetries,
				BaseDelay:  200 * time.Millisecond,
				MaxDelay:   5 * time.Second,
			},
		})
		if err != nil {
			return err
		}
		// 退出 run 前自动关闭每条链的 RPC 连接。
		// Close each chain's RPC adapter automatically when run exits.
		defer func() { _ = adapter.Close() }()

		// 启动防混库强校验：比对 RPC chain_id 与 expected_chain_id。
		// Fail-fast network identity check against expected_chain_id.
		ident, err := app.VerifyNetworkIdentity(ctx, adapter, target.ExpectedChainID, "")
		if err != nil {
			return err
		}

		// 在数据库 chain_network 表注册或二次核对网络身份，获得唯一 netID。
		// Register or verify the chain_network row and receive its surrogate network ID.
		netID, err := st.EnsureNetwork(ctx, ident)
		if err != nil {
			return err
		}

		// 将配置文件中该链的全部任务声明幂等同步进 indexer_task 表（包含禁用任务）。
		// Idempotently sync all declared tasks (including disabled ones) into indexer_task.
		taskSpecs := toTaskSpecs(target.Tasks)
		if err := st.SyncTasks(ctx, netID, taskSpecs); err != nil {
			return err
		}

		if primaryAdapter == nil {
			primaryAdapter = adapter
			primaryNetID = netID
		}
		netTargets = append(netTargets, api.NetworkTarget{
			Network:        target.Key,
			ChainNetworkID: netID,
			Adapter:        adapter,
		})

		// 若为索引模式且启用了 PostgreSQL，获取专属连接的会话级建议锁防止双实例双写。
		// Acquire a dedicated PostgreSQL advisory lock in indexer/all mode to prevent duplicate writers.
		if pgStore != nil && (mode == app.ModeAll || mode == app.ModeIndexer) {
			lockKey := networkLockKey(target.Key)
			lock, err := pgStore.AcquireAdvisoryLock(ctx, lockKey)
			if err != nil {
				return err
			}
			defer func() { _ = lock.Release(context.Background()) }()
			logger.Info("acquired advisory lock", "network", target.Key, "lockKey", lockKey)
		}

		// 装配该链所有启用任务的 Scope + Decoder 绑定。
		// Build Scope and Decoder bindings for enabled tasks on this chain.
		tasks, err := app.BuildTaskBindings(target, regs)
		if err != nil {
			return err
		}
		if len(tasks) == 0 {
			logger.Warn("chain has no enabled tasks; skipping worker", "network", target.Key)
			continue
		}

		sc := evmscanner.NewEVMScanner(adapter, evmscanner.Options{
			ChainNetworkID:  netID,
			HeaderBatchSize: target.HeaderBatchSize,
		})
		pl := evmplanner.NewEVMPlanner()
		pol := evmfinality.NewEVMFinalityPolicy(evmfinality.PolicyOptions{
			Confirmations:    target.Confirmations,
			UseFinalizedHead: target.UseFinalizedHead,
			MaxReorgDepth:    target.MaxReorgDepth,
		})
		ing, err := runner.NewIngestor(adapter, sc, sc, pl, pl, pol, st, tasks, runner.IngestorOptions{
			ChainNetworkID: netID,
			BatchSize:      target.BatchSize,
			Logger:         logger,
		})
		if err != nil {
			return err
		}

		workers = append(workers, scheduler.Worker{
			Network:      target.Key,
			PollInterval: target.PollInterval,
			SyncOnce:     ing.SyncOnce,
			OnSynced: func(blocks uint64) {
				met.AddCounter("indexer_blocks_ingested_total", blocks)
			},
			OnError: func(error) {
				met.AddCounter("indexer_sync_errors_total", 1)
			},
		})

		// 注册后台辅助协程（仅在 indexer / all 模式下启动，使用定时器 + context 优雅退出）。
		// Register background helper workers (started in indexer/all mode using timer + context).
		if mode == app.ModeAll || mode == app.ModeIndexer {
			// 1) 代币元数据自动补全 Worker（同时初始化 NATIVE 哨兵为 ETH / 18）。
			// 1) Token metadata enrichment worker (also seeds NATIVE sentinel row).
			tmResolver := tokenmeta.NewResolver(target.RPCURL, tokenmeta.Options{
				Timeout: target.RPCTimeout,
			})
			tmWorker := tokenmeta.NewWorker(tmResolver, st, tokenmeta.WorkerOptions{
				ChainNetworkID: netID,
				Interval:       30 * time.Second,
				BatchSize:      20,
				Logger:         logger,
				OnUpdated: func(n uint64) {
					met.AddCounter("indexer_tokens_enriched_total", n)
				},
			})
			bgJobs = append(bgJobs, func(jobCtx context.Context) {
				_ = tmWorker.Run(jobCtx)
			})

			// 2) 若启用了 PostgreSQL，则挂载 watched_address 增量热加载器与 Webhook 投递 Worker。
			// 2) With PostgreSQL enabled, attach watched_address reloaders and the persistent webhook worker.
			if pgStore != nil {
				for _, tb := range tasks {
					for _, addrScope := range scope.ExtractAddressScopes(tb.Scope) {
						reloader, err := scope.NewAddressReloader(addrScope, pgAddressLoader{
							store:          pgStore,
							chainNetworkID: netID,
						}, 500)
						if err != nil {
							return err
						}
						taskKey := tb.TaskKey
						bgJobs = append(bgJobs, func(jobCtx context.Context) {
							runAddressReloader(jobCtx, logger, target.Key, taskKey, reloader, 10*time.Second)
						})
					}
				}
				whWorker := webhook.NewWorker(nil, pgDeliveryStore{store: pgStore}, webhook.WorkerOptions{
					ChainNetworkID: netID,
					Interval:       5 * time.Second,
					BatchSize:      20,
					Logger:         logger,
					OnDelivered: func(n uint64) {
						met.AddCounter("indexer_webhooks_delivered_total", n)
					},
				})
				bgJobs = append(bgJobs, func(jobCtx context.Context) {
					_ = whWorker.Run(jobCtx)
				})
			}
		}

		logger.Info("chain worker ready", "network", target.Key, "networkID", netID, "chainID", ident.NativeChainID, "enabledTasks", len(tasks))
	}

	// 8. 装配并按模式启动 HTTP API 服务（配置 ADMIN_USER / ADMIN_PASS，测试环境默认 admin / admin123）。
	// 8. Wire the HTTP API server with admin auth (test env defaults to admin / admin123; required in prod).
	adminUser := os.Getenv("ADMIN_USER")
	adminPass := os.Getenv("ADMIN_PASS")
	if cfg.Environment == model.EnvTest {
		if adminUser == "" {
			adminUser = "admin"
		}
		if adminPass == "" {
			adminPass = "admin123"
		}
	}
	var authMgr *api.AuthManager
	if adminUser != "" || adminPass != "" {
		authMgr, err = api.NewAuthManager(api.AuthConfig{
			Username: adminUser,
			Password: adminPass,
			Secret:   os.Getenv("ADMIN_TOKEN_SECRET"),
		})
		if err != nil {
			return err
		}
	} else if cfg.Environment == model.EnvProduction {
		return errors.New("ADMIN_USER and ADMIN_PASS must be configured in production")
	}

	httpSrv := api.NewServer(st, primaryAdapter, primaryNetID).
		WithNetworks(netTargets...).
		WithAuth(authMgr).
		WithLogger(logger).
		WithMetrics(met.Handler()).
		NewHTTPServer(cfg.Server.Addr, cfg.Server.ReadTimeout, cfg.Server.WriteTimeout)

	if mode == app.ModeAll || mode == app.ModeAPI {
		go func() {
			logger.Info("HTTP API listening", "addr", cfg.Server.Addr, "mode", mode)
			if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("HTTP server failed", "err", err)
				stop()
			}
		}()
	}

	// 9. 在 all 或 indexer 模式下启动后台辅助 Worker 与 Scheduler；纯 api 模式等待退出信号。
	// 9. Start background helper jobs and Scheduler in all/indexer mode; block in api-only mode.
	var bgWG sync.WaitGroup
	if mode == app.ModeAll || mode == app.ModeIndexer {
		if len(workers) == 0 {
			return errors.New("no runnable chain workers configured (enable at least one task)")
		}
		for _, job := range bgJobs {
			bgWG.Add(1)
			go func(fn func(context.Context)) {
				defer bgWG.Done()
				fn(ctx)
			}(job)
		}
		sched, err := scheduler.New(logger, workers...)
		if err != nil {
			return err
		}
		_ = sched.Run(ctx)
		bgWG.Wait()
	} else {
		<-ctx.Done()
	}

	// 10. 若启动过 HTTP 服务，预留最多 5 秒优雅排空正在处理的请求。
	// 10. Gracefully drain in-flight HTTP requests for up to 5 seconds before exiting.
	if mode == app.ModeAll || mode == app.ModeAPI {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}
	return ctx.Err()
}

// toTaskSpecs 将配置层的 TaskConfig 切片转换为核心层 model.TaskSpec 供存储层落表。
// toTaskSpecs converts config.TaskConfig entries into model.TaskSpec records for storage syncing.
func toTaskSpecs(tasks []config.TaskConfig) []model.TaskSpec {
	out := make([]model.TaskSpec, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, model.TaskSpec{
			TaskKey:        t.TaskKey,
			DecoderName:    t.Decoder,
			DecoderVersion: t.DecoderVersion,
			ScopeName:      t.Scope,
			ScopeParams:    t.ScopeParams,
			StartHeight:    t.StartBlock,
			Enabled:        t.Enabled,
		})
	}
	return out
}

// runAddressReloader 按固定间隔执行 AddressScope 增量热加载，直到 ctx 取消。
// runAddressReloader periodically syncs watched_address changes into an AddressScope until ctx is canceled.
func runAddressReloader(ctx context.Context, logger *slog.Logger, network, taskKey string, reloader *scope.AddressReloader, interval time.Duration) {
	for {
		if ctx.Err() != nil {
			return
		}
		if n, err := reloader.SyncOnce(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("watched address reload failed", "network", network, "taskKey", taskKey, "err", err)
		} else if n > 0 {
			logger.Info("reloaded watched addresses", "network", network, "taskKey", taskKey, "count", n, "lastID", reloader.LastID())
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// networkLockKey 将网络标识稳定映射为 PostgreSQL Advisory Lock 所需的 int64 键值。
// networkLockKey hashes a network key into a deterministic int64 key for PostgreSQL advisory locking.
func networkLockKey(network string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("mci:" + network))
	return int64(h.Sum64() & 0x7fffffffffffffff)
}
