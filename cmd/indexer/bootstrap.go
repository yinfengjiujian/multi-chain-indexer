package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/api"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/app"
	evmclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/client"
	evmfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/finality"
	evmplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/planner"
	evmscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/scanner"
	solclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/client"
	solfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/finality"
	solplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/planner"
	solscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/solana/scanner"
	tronclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/client"
	tronfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/finality"
	tronplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/planner"
	tronscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/scanner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/config"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/backfill"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scheduler"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/observability/logging"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/observability/metrics"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/postgres"
)

// chainSetup 汇总单条链装配完成后的运行资源与关闭回调。
// chainSetup bundles runtime components and cleanup callbacks for one configured chain.
type chainSetup struct {
	// 每条启用链的主采集循环单元（交给 Scheduler 并发调度）。
	// Main ingest worker loops executed concurrently by Scheduler.
	workers []scheduler.Worker
	// 随 root ctx 运行的后台辅助任务列表（tokenmeta / 热加载 / Webhook 投递）。
	// Background helper loops (tokenmeta, address reloader, webhook worker).
	bgJobs []bgJob
	// 所有注册到 HTTP API 的链网络目标（支持 ?network= 切换查询）。
	// Chain network targets exposed through the HTTP API (?network=).
	netTargets []api.NetworkTarget
	// 各链网络已就绪的历史回填 API 插件列表（如 ["alchemy"] / ["trongrid"] / ["helius"]）。
	// Per-network lists of ready history API provider keys.
	historyProviders map[uint64][]string
	// 默认主链的 RPC 适配器（不传 ?network= 时使用）。
	// Default chain RPC adapter when ?network= is omitted.
	primaryAdapter ports.ChainAdapter
	// 默认主链在数据库中的 chain_network.id。
	// Default chain_network.id in storage.
	primaryNetID uint64
	// 启动过程中打开的 RPC 连接与建议锁释放回调（退出时逆序调用）。
	// Cleanup callbacks for opened RPC adapters and advisory locks (run in LIFO order).
	closers []func()
}

// closeAll 按逆序释放所有已建立的 RPC 连接与 PostgreSQL 建议锁。
// closeAll releases all acquired RPC adapters and advisory locks in reverse order.
func (s *chainSetup) closeAll() {
	for i := len(s.closers) - 1; i >= 0; i-- {
		s.closers[i]()
	}
}

// run 按清晰的启动流水线编排配置加载、存储初始化、链装配、HTTP 服务、后台 Worker 与优雅停机。
// run orchestrates startup as a linear pipeline: config, store, chains, HTTP API, workers, and shutdown.
func run(ctx context.Context, stop context.CancelFunc, mode app.Mode, basePath, envPath string) error {
	// 第 1 步：加载分层 YAML 配置并初始化结构化日志。
	// Step 1: Load layered YAML config and initialize structured logging.
	cfg, err := config.LoadYAML(basePath, envPath)
	if err != nil {
		return err
	}
	logger, err := logging.New(cfg.Logging.Level, cfg.Logging.Format)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	// 第 2 步：筛选已启用的多链（EVM / TRON）目标。
	// Step 2: Select enabled chain targets (EVM / TRON).
	targets, err := filterEnabledChains(cfg.Chains)
	if err != nil {
		return err
	}

	// 第 3 步：初始化存储层、静态注册表与指标注册表。
	// Step 3: Initialize store, static registries, and metrics.
	st, pgStore, err := initStore(ctx, logger, cfg, len(targets))
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	regs, err := app.BuildDefaultRegistries()
	if err != nil {
		return err
	}
	met := metrics.NewRegistry()
	met.SetGauge("indexer_up", 1)

	// 第 4 步：逐链完成 RPC 建连、防混库校验、任务落表、建议锁与 Worker 装配。
	// Step 4: Initialize each chain adapter, lock, tasks, and workers.
	setup, err := setupChains(ctx, logger, mode, targets, st, pgStore, regs, met)
	if err != nil {
		return err
	}
	defer setup.closeAll()

	// 第 5 步：装配并在 all / api 模式下启动 HTTP API 服务。
	// Step 5: Build and optionally start the HTTP API server.
	httpSrv, err := buildHTTPServer(cfg, logger, met, st, setup)
	if err != nil {
		return err
	}
	if mode == app.ModeAll || mode == app.ModeAPI {
		go startHTTPServer(httpSrv, logger, cfg.Server.Addr, mode, stop)
	}

	// 第 6 步：运行主调度器与后台 Worker；纯 api 模式仅运行独立的回填 Worker 并阻塞等待退出信号。
	// Step 6: Run scheduler and background workers, or run only backfill worker(s) while blocking on ctx in api mode.
	waitBG := startBackgroundJobs(ctx, setup.bgJobs)
	if mode == app.ModeAll || mode == app.ModeIndexer {
		if len(setup.workers) == 0 {
			return errors.New("no runnable chain workers configured (enable at least one task)")
		}
		sched, err := scheduler.New(logger, setup.workers...)
		if err != nil {
			return err
		}
		_ = sched.Run(ctx)
	} else {
		<-ctx.Done()
	}
	waitBG()

	// 第 7 步：优雅排空 HTTP 在途请求（最长 5 秒）。
	// Step 7: Gracefully drain in-flight HTTP requests for up to 5 seconds.
	if mode == app.ModeAll || mode == app.ModeAPI {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}
	return ctx.Err()
}

// filterEnabledChains 返回所有启用且当前已实现适配器的链配置（evm / tron / solana）。
// filterEnabledChains returns all enabled chain configs with implemented adapters (evm / tron / solana).
func filterEnabledChains(chains []config.ChainConfig) ([]config.ChainConfig, error) {
	var targets []config.ChainConfig
	for _, ch := range chains {
		if ch.Enabled && (ch.Adapter == model.ChainTypeEVM || ch.Adapter == model.ChainTypeTRON || ch.Adapter == model.ChainTypeSolana) {
			targets = append(targets, ch)
		}
	}
	if len(targets) == 0 {
		return nil, errors.New("no enabled evm, tron, or solana chain found in config")
	}
	return targets, nil
}

// initStore 按 DSN 决定使用 PostgreSQL 持久化存储还是测试用内存存储。
// initStore opens PostgreSQL when DSN is configured, falling back to memory in test mode.
func initStore(ctx context.Context, logger *slog.Logger, cfg config.AppConfig, chainCount int) (networkStore, *postgres.IngestPostgresStore, error) {
	if cfg.Database.DSN != "" {
		pg, err := postgres.NewIngestPostgresStore(ctx, cfg.Database.DSN)
		if err != nil {
			return nil, nil, err
		}
		logger.Info("using PostgreSQL store", "env", cfg.Environment, "chains", chainCount)
		return pg, pg, nil
	}
	logger.Warn("database.dsn empty; using ephemeral in-memory store", "env", cfg.Environment, "chains", chainCount)
	return memory.NewIngestMemoryStore(), nil, nil
}

// setupChains 遍历所有启用链并完成建连、校验、建议锁和 Worker 装配；途中出错会立即清理已打开资源。
// setupChains wires every enabled chain and cleans up already-opened resources if any step fails.
func setupChains(
	ctx context.Context,
	logger *slog.Logger,
	mode app.Mode,
	targets []config.ChainConfig,
	st networkStore,
	pgStore *postgres.IngestPostgresStore,
	regs *app.Registries,
	met *metrics.Registry,
) (*chainSetup, error) {
	setup := &chainSetup{historyProviders: make(map[uint64][]string)}
	for _, target := range targets {
		if err := setupOneChain(ctx, logger, mode, target, st, pgStore, regs, met, setup); err != nil {
			setup.closeAll()
			return nil, err
		}
	}
	return setup, nil
}

// setupOneChain 按适配器家族（EVM / TRON）完成单链建连、防混库校验、回填挂载、建议锁与 Worker 装配。
// setupOneChain dispatches per-family initialization for one enabled chain and attaches shared lock/backfill/worker wiring.
func setupOneChain(
	ctx context.Context,
	logger *slog.Logger,
	mode app.Mode,
	target config.ChainConfig,
	st networkStore,
	pgStore *postgres.IngestPostgresStore,
	regs *app.Registries,
	met *metrics.Registry,
	setup *chainSetup,
) error {
	rpcURLs := target.EffectiveRPCURLs()
	target.RPCURL = rpcURLs[0]
	logger.Info("initializing chain worker",
		"network", target.Key,
		"adapter", target.Adapter,
		"mode", mode,
		"rpc", logging.RedactURL(target.RPCURL),
		"rpcEndpoints", len(rpcURLs),
		"gapPolicy", target.GapPolicy,
		"tasks", len(target.Tasks),
	)

	var (
		adapter      ports.ChainAdapter
		blockScanner ports.BlockScanner
		eventScanner ports.EventScanner
		planner      ports.QueryPlanner
		merger       ports.PlanMerger
		policy       ports.FinalityPolicy
		rpcBackfill  backfill.RPCHistoryScanner
		providers    *backfill.HistoryProviderRegistry
	)

	switch target.Adapter {
	case model.ChainTypeEVM:
		evmAdapter, err := evmclient.DialFailover(ctx, rpcURLs, evmclient.Options{
			Network:    target.Key,
			RPCTimeout: target.RPCTimeout,
			Retry: evmclient.RetryConfig{
				MaxRetries: target.RPCMaxRetries,
				BaseDelay:  200 * time.Millisecond,
				MaxDelay:   5 * time.Second,
			},
		}, evmclient.FailoverOptions{
			Cooldown: 30 * time.Second,
			OnFailover: func(fromIdx, toIdx int, foErr error) {
				met.AddCounter("indexer_rpc_failovers_total", 1)
				logger.Warn("rpc endpoint failover",
					"network", target.Key,
					"fromEndpoint", fromIdx,
					"toEndpoint", toIdx,
					"err", foErr,
				)
			},
		})
		if err != nil {
			return err
		}
		adapter = evmAdapter
		sc := evmscanner.NewEVMScanner(evmAdapter, evmscanner.Options{
			HeaderBatchSize: target.HeaderBatchSize,
		})
		blockScanner, eventScanner = sc, sc
		pl := evmplanner.NewEVMPlanner()
		planner, merger = pl, pl
		policy = evmfinality.NewEVMFinalityPolicy(evmfinality.PolicyOptions{
			Confirmations:    target.Confirmations,
			UseFinalizedHead: target.UseFinalizedHead,
			MaxReorgDepth:    target.MaxReorgDepth,
		})
		rpcBackfill = newEVMRPCHistoryAdapter(evmAdapter, sc)
		providers = buildHistoryProviders(target.Key, target.RPCTimeout)
	case model.ChainTypeTRON:
		apiKey := resolveTRONAPIKey(target.Key)
		tronAdapter, err := tronclient.NewClient(target.RPCURL, tronclient.Options{
			Network:    target.Key,
			APIKey:     apiKey,
			RPCTimeout: target.RPCTimeout,
			MaxRetries: target.RPCMaxRetries,
		})
		if err != nil {
			return err
		}
		adapter = tronAdapter
		sc := tronscanner.NewTRONScanner(tronAdapter, tronscanner.Options{})
		blockScanner, eventScanner = sc, sc
		pl := tronplanner.NewTRONPlanner()
		planner, merger = pl, pl
		policy = tronfinality.NewTRONFinalityPolicy(tronfinality.PolicyOptions{
			Confirmations:    target.Confirmations,
			UseFinalizedHead: target.UseFinalizedHead,
			MaxReorgDepth:    target.MaxReorgDepth,
		})
		rpcBackfill = newTRONRPCHistoryAdapter(tronAdapter, sc)
		providers = buildTRONHistoryProviders(target.RPCURL, apiKey, target.RPCTimeout, tronAdapter)
	case model.ChainTypeSolana:
		solAdapter, err := solclient.NewClient(target.RPCURL, solclient.Options{
			Network:    target.Key,
			Commitment: target.Commitment,
			RPCTimeout: target.RPCTimeout,
			MaxRetries: target.RPCMaxRetries,
		})
		if err != nil {
			return err
		}
		adapter = solAdapter
		fin := model.FinalityConfirmed
		if solAdapter.Commitment() == solclient.CommitmentFinalized {
			fin = model.FinalityFinalized
		}
		sc := solscanner.NewSolanaScanner(solAdapter, solscanner.Options{Finality: fin})
		blockScanner, eventScanner = sc, sc
		pl := solplanner.NewSolanaPlanner()
		planner, merger = pl, pl
		policy = solfinality.NewSolanaFinalityPolicy(solfinality.PolicyOptions{
			Confirmations:    target.Confirmations,
			UseFinalizedHead: target.UseFinalizedHead || solAdapter.Commitment() == solclient.CommitmentFinalized,
			MaxReorgDepth:    target.MaxReorgDepth,
		})
		rpcBackfill = newSolanaRPCHistoryAdapter(solAdapter, sc)
		providers = buildSolanaHistoryProviders(target.Key, target.RPCTimeout)
	default:
		return errors.New("unsupported adapter: " + string(target.Adapter))
	}
	setup.closers = append(setup.closers, func() { _ = adapter.Close() })

	ident, err := app.VerifyNetworkIdentity(ctx, adapter, target.ExpectedChainID, "")
	if err != nil {
		return err
	}
	netID, err := st.EnsureNetwork(ctx, ident)
	if err != nil {
		return err
	}
	if err := st.SyncTasks(ctx, netID, toTaskSpecs(target.Tasks)); err != nil {
		return err
	}

	// 将数据库分配的真实 chain_network.id 绑定到对应扫描器。
	// Bind the persisted chain_network.id onto the family-specific scanner.
	if target.Adapter == model.ChainTypeEVM {
		sc := evmscanner.NewEVMScanner(adapter.(*evmclient.FailoverClient), evmscanner.Options{
			ChainNetworkID:  netID,
			HeaderBatchSize: target.HeaderBatchSize,
		})
		blockScanner, eventScanner = sc, sc
		rpcBackfill = newEVMRPCHistoryAdapter(adapter.(*evmclient.FailoverClient), sc)
	} else if target.Adapter == model.ChainTypeTRON {
		sc := tronscanner.NewTRONScanner(adapter.(*tronclient.Client), tronscanner.Options{
			ChainNetworkID: netID,
		})
		blockScanner, eventScanner = sc, sc
		rpcBackfill = newTRONRPCHistoryAdapter(adapter.(*tronclient.Client), sc)
	} else if target.Adapter == model.ChainTypeSolana {
		solAdapter := adapter.(*solclient.Client)
		fin := model.FinalityConfirmed
		if solAdapter.Commitment() == solclient.CommitmentFinalized {
			fin = model.FinalityFinalized
		}
		sc := solscanner.NewSolanaScanner(solAdapter, solscanner.Options{
			ChainNetworkID: netID,
			Finality:       fin,
		})
		blockScanner, eventScanner = sc, sc
		rpcBackfill = newSolanaRPCHistoryAdapter(solAdapter, sc)
		// 初始化 Solana 原生币元信息（NATIVE -> SOL / 9 lamports）。
		// Seed Solana native token metadata (NATIVE -> SOL / 9 lamports).
		_ = st.UpdateTokenMeta(ctx, netID, model.TokenMeta{
			ContractAddress: model.NativeTokenAddress,
			Symbol:          "SOL",
			Name:            "Solana",
			Decimals:        9,
		})
	}

	if setup.primaryAdapter == nil {
		setup.primaryAdapter = adapter
		setup.primaryNetID = netID
	}
	setup.netTargets = append(setup.netTargets, api.NetworkTarget{
		Network:        target.Key,
		ChainNetworkID: netID,
		Adapter:        adapter,
	})
	setup.historyProviders[netID] = providers.ListNames()

	// 独立挂接历史回填 Worker（由专用 backfill:<network> 建议锁保护，保证 api 与 indexer 并发时不会双抢同一任务）。
	// Mount standalone backfill worker guarded by a dedicated backfill:<network> advisory lock across all/indexer/api modes.
	mountBackfill := true
	if pgStore != nil {
		bfLockKey := backfillLockKey(target.Key)
		bfLock, err := pgStore.AcquireAdvisoryLock(ctx, bfLockKey)
		if errors.Is(err, coreerrors.ErrLockHeld) {
			mountBackfill = false
			logger.Info("backfill advisory lock held by another instance; skipping backfill worker", "network", target.Key, "lockKey", bfLockKey)
		} else if err != nil {
			return err
		} else {
			setup.closers = append(setup.closers, func() { _ = bfLock.Release(context.Background()) })
			logger.Info("acquired backfill advisory lock", "network", target.Key, "lockKey", bfLockKey)
		}
	}
	if mountBackfill {
		setup.bgJobs = append(setup.bgJobs, newBackfillJob(logger, st, netID, rpcBackfill, providers))
		logger.Info("backfill worker ready", "network", target.Key, "networkID", netID, "mode", mode)
	}

	// 纯 api 模式仅服务 HTTP 接口与按需历史回填，不启动实时扫块、tokenmeta 或 webhook。
	// Pure api mode skips live scanning, tokenmeta, and webhook workers to avoid live-scan RPC usage.
	if mode == app.ModeAPI {
		return nil
	}

	if pgStore != nil {
		lockKey := networkLockKey(target.Key)
		lock, err := pgStore.AcquireAdvisoryLock(ctx, lockKey)
		if err != nil {
			return err
		}
		setup.closers = append(setup.closers, func() { _ = lock.Release(context.Background()) })
		logger.Info("acquired advisory lock", "network", target.Key, "lockKey", lockKey)
	}

	tasks, err := app.BuildTaskBindings(target, regs)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		logger.Warn("chain has no enabled tasks; skipping worker", "network", target.Key)
		return nil
	}

	startBlock := resolveInitialStartBlock(tasks)
	ing, err := runner.NewIngestor(adapter, blockScanner, eventScanner, planner, merger, policy, st, tasks, runner.IngestorOptions{
		ChainNetworkID: netID,
		BatchSize:      target.BatchSize,
		StartBlock:     startBlock,
		Logger:         logger,
		GapStore:       st,
		GapPolicy:      target.GapPolicy,
		OnGapRecorded: func(uint64, uint64, error) {
			met.AddCounter("indexer_sync_gaps_total", 1)
		},
	})
	if err != nil {
		return err
	}

	setup.workers = append(setup.workers, scheduler.Worker{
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

	jobs, err := buildChainBackgroundJobs(logger, met, st, pgStore, target, netID, tasks)
	if err != nil {
		return err
	}
	setup.bgJobs = append(setup.bgJobs, jobs...)

	logger.Info("chain worker ready", "network", target.Key, "adapter", target.Adapter, "networkID", netID, "chainID", ident.NativeChainID, "enabledTasks", len(tasks), "initialStartBlock", startBlock)
	return nil
}

// resolveInitialStartBlock 计算单链 Ingestor 首次无游标起步高度：取启用任务中最小的非零 StartBlock；全为 0 时返回 0（从安全头开始）。
// resolveInitialStartBlock returns the minimum non-zero StartBlock across enabled tasks, or 0 to start from safe head when all are 0.
func resolveInitialStartBlock(tasks []runner.TaskBinding) uint64 {
	var minStart uint64
	for _, task := range tasks {
		if task.StartBlock == 0 {
			continue
		}
		if minStart == 0 || task.StartBlock < minStart {
			minStart = task.StartBlock
		}
	}
	return minStart
}

// buildHTTPServer 初始化管理鉴权并构造带指标、日志与多链切换的 HTTP 服务。
// buildHTTPServer configures admin auth and builds the HTTP server with metrics, logging, and network routing.
func buildHTTPServer(
	cfg config.AppConfig,
	logger *slog.Logger,
	met *metrics.Registry,
	st networkStore,
	setup *chainSetup,
) (*http.Server, error) {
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
		var err error
		authMgr, err = api.NewAuthManager(api.AuthConfig{
			Username: adminUser,
			Password: adminPass,
			Secret:   os.Getenv("ADMIN_TOKEN_SECRET"),
		})
		if err != nil {
			return nil, err
		}
	} else if cfg.Environment == model.EnvProduction {
		return nil, errors.New("ADMIN_USER and ADMIN_PASS must be configured in production")
	}

	return api.NewServer(st, setup.primaryAdapter, setup.primaryNetID).
		WithNetworks(setup.netTargets...).
		WithHistoryProviders(setup.historyProviders).
		WithAuth(authMgr).
		WithLogger(logger).
		WithMetrics(met.Handler()).
		NewHTTPServer(cfg.Server.Addr, cfg.Server.ReadTimeout, cfg.Server.WriteTimeout), nil
}

// startHTTPServer 在独立协程中启动监听，遇到非正常关闭错误时触发进程退出信号。
// startHTTPServer runs ListenAndServe and triggers stop on unexpected errors.
func startHTTPServer(srv *http.Server, logger *slog.Logger, addr string, mode app.Mode, stop context.CancelFunc) {
	logger.Info("HTTP API listening", "addr", addr, "mode", mode)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("HTTP server failed", "err", err)
		stop()
	}
}
