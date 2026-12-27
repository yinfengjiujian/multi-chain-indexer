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

// setupOneChain 按适配器家族（EVM / TRON / Solana）完成单链初始化，共分 10 步：
// 1. 汇总主备 RPC URL；2. 按链创建客户端与策略组件；3. 注册退出清理回调；
// 4. 强校验网络身份防混库；5. 登记 chain_network 与 indexer_task；
// 6. 将真实 chain_network.id 绑回扫描器；7. 注册到 HTTP API 多链列表；
// 8. 抢占回填专用锁并挂载独立回填 Worker；9. 抢占实时主扫描锁并装配 Ingestor/Scheduler；
// 10. 挂载 tokenmeta / 热加载 / Webhook 等后台辅助任务。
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
	// 第 1 步：合并去重主节点 rpc_url 与备用节点 rpc_urls，打印脱敏后的启动日志（绝不打印完整密钥 URL）。
	// Step 1: Merge and deduplicate primary/backup RPC URLs and log a redacted initialization line.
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

	// 声明各链适配器共用的抽象接口变量，后续按 EVM / TRON / Solana 分支装配。
	// Declare family-agnostic interface slots populated by the switch below.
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

	// 第 2 步：按适配器家族（evm / tron / solana）创建 RPC 客户端、扫描器、规划器、最终性策略与历史回填插件。
	// Step 2: Construct per-family RPC client, scanner, planner, finality policy, and history providers.
	switch target.Adapter {
	case model.ChainTypeEVM:
		// EVM：启用主备多节点 FailoverClient（遇 4444 历史裁剪、-32701、限流或超时自动切换备节点）。
		// EVM: Dial a multi-endpoint FailoverClient with retry backoff and cooldown-based failover.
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
		// TRON：读取网络专属 API Key，构建带 MinInterval 节流和 "suspended for N s" 冷却退避的 HTTP 客户端，并挂载 TronGrid 回填插件。
		// TRON: Resolve per-network API key, build paced HTTP client, and attach TronGrid backfill provider.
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
		// Solana：按 confirmed/finalized 确认级别构建 JSON-RPC 客户端（兼容跳块与 v1 交易），并按需挂载 Helius 回填插件。
		// Solana: Build JSON-RPC client supporting skipped slots and tx v1, plus optional Helius backfill provider.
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
	// 第 3 步：登记 RPC 连接关闭回调到 closers 栈（进程退出或后续步骤报错时按逆序释放资源）。
	// Step 3: Register adapter cleanup callback to run in LIFO order on error or shutdown.
	setup.closers = append(setup.closers, func() { _ = adapter.Close() })

	// 第 4 步：启动防混库强校验（向节点查 EVM chainId / TRON 创世末 8 位 / Solana genesisHash，与配置 expected_chain_id 比对，不符立即阻断启动）。
	// Step 4: Verify live RPC network identity against expected_chain_id to prevent cross-network corruption.
	ident, err := app.VerifyNetworkIdentity(ctx, adapter, target.ExpectedChainID, "")
	if err != nil {
		return err
	}
	// 第 5 步：幂等登记/读取 chain_network.id，并将 YAML 中声明的任务定义同步写入 indexer_task 表。
	// Step 5: Ensure the chain_network row exists and sync declared tasks into indexer_task.
	netID, err := st.EnsureNetwork(ctx, ident)
	if err != nil {
		return err
	}
	if err := st.SyncTasks(ctx, netID, toTaskSpecs(target.Tasks)); err != nil {
		return err
	}

	// 第 6 步：将数据库分配的真实 chain_network.id 重新绑定到对应扫描器与 RPC 回填适配器（Solana 顺便初始化原生币 SOL/9）。
	// Step 6: Rebind the persisted chain_network.id onto the family-specific scanner and backfill adapter.
	switch target.Adapter {
	case model.ChainTypeEVM:
		sc := evmscanner.NewEVMScanner(adapter.(*evmclient.FailoverClient), evmscanner.Options{
			ChainNetworkID:  netID,
			HeaderBatchSize: target.HeaderBatchSize,
		})
		blockScanner, eventScanner = sc, sc
		rpcBackfill = newEVMRPCHistoryAdapter(adapter.(*evmclient.FailoverClient), sc)
	case model.ChainTypeTRON:
		sc := tronscanner.NewTRONScanner(adapter.(*tronclient.Client), tronscanner.Options{
			ChainNetworkID: netID,
		})
		blockScanner, eventScanner = sc, sc
		rpcBackfill = newTRONRPCHistoryAdapter(adapter.(*tronclient.Client), sc)
	case model.ChainTypeSolana:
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

	// 第 7 步：将该链注册到 HTTP API 多链切换目标列表（第一条链作为不传 ?network= 时的默认链）。
	// Step 7: Register this network for HTTP API ?network= switching; the first chain becomes the default.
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

	// 第 8 步：独立挂接历史回填 Worker（由专用 backfill:<network> 建议锁保护，保证 api 与 indexer 并发时不会双抢同一任务）。
	// Step 8: Mount standalone backfill worker guarded by a dedicated backfill:<network> advisory lock across all/indexer/api modes.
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

	// 纯 api 模式到此直接返回，只提供 HTTP 查询与按需历史回填，不启动实时扫块、tokenmeta 或 webhook。
	// Pure api mode returns early here to skip live scanning, tokenmeta, and webhook workers.
	if mode == app.ModeAPI {
		return nil
	}

	// 第 9 步：抢占本链实时主扫描建议锁（mci:<network>），严防两个进程同时写同一条链的游标。
	// Step 9: Acquire the live-ingest advisory lock (mci:<network>) to prevent duplicate cursor writers.
	if pgStore != nil {
		lockKey := networkLockKey(target.Key)
		lock, err := pgStore.AcquireAdvisoryLock(ctx, lockKey)
		if err != nil {
			return err
		}
		setup.closers = append(setup.closers, func() { _ = lock.Release(context.Background()) })
		logger.Info("acquired advisory lock", "network", target.Key, "lockKey", lockKey)
	}

	// 根据静态注册表装配本链所有 enabled:true 的任务绑定（Scope + 固定版本 Decoder）。
	// Build Scope + pinned Decoder bindings for all enabled tasks on this chain.
	tasks, err := app.BuildTaskBindings(target, regs)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		logger.Warn("chain has no enabled tasks; skipping worker", "network", target.Key)
		return nil
	}

	// 计算首次无游标启动高度（取启用任务中最小的非零 start_block；全 0 则从最新安全头开始）并构造单链 Ingestor。
	// Resolve initial start height for cursor-less runs and build the single-chain fan-out Ingestor.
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
		FailedEventStore: st,
		OnDecodeError: func(string, error) {
			met.AddCounter("indexer_decode_errors_total", 1)
		},
	})
	if err != nil {
		return err
	}

	// 将 Ingestor 包装为 Scheduler Worker（每条链独立 goroutine 轮询，并接入块数与错误指标回调）。
	// Register the Ingestor as a Scheduler worker running in its own goroutine with metrics hooks.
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

	// 第 10 步：挂载本链后台辅助任务（tokenmeta 代币元数据补全、AddressReloader 监听地址热加载、Webhook 队列投递）。
	// Step 10: Attach per-chain background helpers (tokenmeta, watched-address reloader, webhook worker).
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
