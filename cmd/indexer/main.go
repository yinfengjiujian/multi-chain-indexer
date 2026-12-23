package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/api"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/app"
	evmclient "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/client"
	evmfinality "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/finality"
	evmplanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/planner"
	evmscanner "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/scanner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/config"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/observability/logging"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/observability/metrics"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/postgres"
)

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
		// 参数非法时打印错误并直接退出（非零退出码 1）。
		// Log the error and exit immediately with status code 1 on invalid mode.
		slog.Error("invalid mode flag", "err", err)
		os.Exit(1)
	}

	// 创建可被系统信号（Ctrl+C / docker stop）自动取消的根上下文，类似优雅停机钩子。
	// Create a root context canceled on SIGINT or SIGTERM for graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	// defer 保证 main 退出前自动释放信号监听资源（类比 try-finally）。
	// Ensure signal notifications are released before main returns (like try-finally).
	defer stop()

	// 调用核心运行函数；若不是正常的“收到取消信号退出”则记录错误并以状态码 1 结束。
	// Execute the core runtime; exit non-zero on any error other than context.Canceled.
	if err := run(ctx, stop, mode, *baseConfigFlag, *configFlag); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("indexer exited with error", "err", err)
		os.Exit(1)
	}
	// 打印优雅退出完成日志。
	// Log completion of graceful shutdown.
	slog.Info("graceful shutdown complete")
}

// run 加载分层 YAML 配置，执行防混库身份校验，并启动 HTTP API 与单链多任务扇出 Ingestor。
// run loads YAML config, verifies network identity, and runs the HTTP API and multi-task Ingestor.
func run(ctx context.Context, stop context.CancelFunc, mode app.Mode, basePath, envPath string) error {
	// 1. 分层加载 YAML 配置：先读 basePath 默认值，再用 envPath 覆盖并展开 ${ENV_VAR}。
	// 1. Load layered YAML config: apply basePath defaults, override with envPath, expand ${ENV_VAR}, and validate.
	cfg, err := config.LoadYAML(basePath, envPath)
	if err != nil {
		return err
	}
	// 2. 按配置初始化结构化日志器（支持 text / json 格式与级别）。
	// 2. Initialize structured logger from configured level and format (text or json).
	logger, err := logging.New(cfg.Logging.Level, cfg.Logging.Format)
	if err != nil {
		return err
	}
	// 将新建的 logger 设为全局默认日志器。
	// Install the configured logger as the global slog default.
	slog.SetDefault(logger)

	// 3. 从 chains 列表中找出第一条已启用（enabled: true）且类型为 evm 的链配置。
	// 3. Select the first enabled EVM chain configuration from cfg.Chains.
	var target *config.ChainConfig
	for i := range cfg.Chains {
		if cfg.Chains[i].Enabled && cfg.Chains[i].Adapter == model.ChainTypeEVM {
			// 取切片元素的地址，避免循环变量值拷贝。
			// Take the address of the slice element directly to avoid copying.
			target = &cfg.Chains[i]
			break
		}
	}
	// 未找到可用 EVM 链时立即报错退出。
	// Fail fast if no enabled EVM chain exists in the configuration.
	if target == nil {
		return errors.New("no enabled evm chain found in config")
	}

	// 打印启动摘要；RPC URL 经过 RedactURL 脱敏，DSN 只打印是否已配置，防密钥泄露。
	// Log startup summary with redacted RPC URL and boolean DSN presence to protect secrets.
	logger.Info("starting multi-chain indexer",
		"env", cfg.Environment,
		"mode", mode,
		"network", target.Key,
		"rpc", logging.RedactURL(target.RPCURL),
		"dsnConfigured", cfg.Database.DSN != "",
	)

	// 4. 连接 EVM JSON-RPC 节点，并注入单次超时与指数退避重试策略。
	// 4. Dial the EVM JSON-RPC endpoint with per-request timeout and exponential backoff retries.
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
	// 退出 run 前自动关闭 RPC 连接。
	// Close the RPC adapter automatically when run returns.
	defer func() { _ = adapter.Close() }()

	// 5. 向 RPC 查询真实 chain_id，与配置 expected_chain_id 强校验，防连错网写脏数据。
	// 5. Verify live RPC chain ID against expected_chain_id to prevent cross-network corruption.
	ident, err := app.VerifyNetworkIdentity(ctx, adapter, target.ExpectedChainID, "")
	if err != nil {
		return err
	}

	// 6. 声明读写分离的两个存储接口变量（只依赖 internal/core/ports，不绑定具体数据库实现）。
	// 6. Declare decoupled read/write store interfaces depending only on internal/core/ports.
	var (
		ingestStore ports.IngestStore
		queryStore  ports.QueryStore
		netID       uint64
		closeFn     func() error
	)
	// 若配置了 PostgreSQL DSN，则使用持久化存储；否则退回内存存储方便快速试跑。
	// Use PostgreSQL when DSN is configured; otherwise fall back to the ephemeral in-memory store.
	if cfg.Database.DSN != "" {
		// 建立连接池并自动执行嵌入式建表 SQL（migrations/001_init_core.sql）。
		// Open the connection pool and apply embedded idempotent SQL (migrations/001_init_core.sql).
		pg, err := postgres.NewIngestPostgresStore(ctx, cfg.Database.DSN)
		if err != nil {
			return err
		}
		// 注册或二次校验 chain_network 表中的网络身份，返回自增主键 netID。
		// Register or verify the chain_network row and obtain its surrogate network ID.
		netID, err = pg.EnsureNetwork(ctx, ident)
		if err != nil {
			_ = pg.Close()
			return err
		}
		// 同一实例同时满足写入接口 IngestStore 与只读接口 QueryStore。
		// Bind the PostgreSQL store to both write and read interfaces.
		ingestStore = pg
		queryStore = pg
		closeFn = pg.Close
		logger.Info("using PostgreSQL store", "networkID", netID, "chainID", ident.NativeChainID)
	} else {
		// 创建纯内存 V2 存储实现（重启后数据清空）。
		// Create an ephemeral in-memory V2 store (data resets on restart).
		mem := memory.NewIngestMemoryStore()
		// 在内存里注册网络身份以保持与 PG 完全一致的语义。
		// Register the network identity in memory to mirror PostgreSQL semantics.
		netID, err = mem.EnsureNetwork(ctx, ident)
		if err != nil {
			return err
		}
		ingestStore = mem
		queryStore = mem
		closeFn = mem.Close
		logger.Warn("database.dsn empty; using ephemeral in-memory store", "networkID", netID)
	}
	// 退出 run 前自动关闭数据库连接池或内存存储。
	// Close the active store automatically when run returns.
	defer func() { _ = closeFn() }()

	// 7. 构建默认静态注册表（注册 built-in Scope 与 erc20_transfer@v1 解码器）。
	// 7. Build static registries containing built-in Scopes and the erc20_transfer@v1 decoder.
	regs, err := app.BuildDefaultRegistries()
	if err != nil {
		return err
	}
	// 按配置把该链上所有 enabled: true 的任务装配为 TaskBinding 列表。
	// Resolve all enabled tasks from YAML config into runner.TaskBinding entries.
	tasks, err := app.BuildTaskBindings(*target, regs)
	if err != nil {
		return err
	}

	// 8. 初始化零依赖 Prometheus 指标注册表并标记服务在线（indexer_up = 1）。
	// 8. Initialize the zero-dependency Prometheus metrics registry and mark indexer_up = 1.
	met := metrics.NewRegistry()
	met.SetGauge("indexer_up", 1)
	// 装配 HTTP 服务（注册 /healthz、/metrics、/api/v1/status、/api/v1/transfers）。
	// Wire the HTTP server exposing /healthz, /metrics, /api/v1/status, and /api/v1/transfers.
	httpSrv := api.NewServer(queryStore, adapter, netID).
		WithMetrics(met.Handler()).
		NewHTTPServer(cfg.Server.Addr, cfg.Server.ReadTimeout, cfg.Server.WriteTimeout)

	// 在 all 或 api 模式下启动后台协程监听 HTTP 请求（不阻塞主流程）。
	// Start the HTTP server in a background goroutine when mode is all or api.
	if mode == app.ModeAll || mode == app.ModeAPI {
		go func() {
			logger.Info("HTTP API listening", "addr", cfg.Server.Addr, "mode", mode)
			// 正常调用 Shutdown 会返回 http.ErrServerClosed，此处过滤掉正常关闭错误。
			// Ignore http.ErrServerClosed triggered by graceful shutdown; stop process on real errors.
			if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("HTTP server failed", "err", err)
				// 触发根上下文取消，通知主协程一并退出。
				// Cancel the root context to coordinate shutdown across goroutines.
				stop()
			}
		}()
	}

	// 9. 在 all 或 indexer 模式下运行主采集循环；纯 api 模式则阻塞等待退出信号。
	// 9. Run the ingest loop in all or indexer mode; api-only mode waits for shutdown signals.
	if mode == app.ModeAll || mode == app.ModeIndexer {
		// 创建扫描器（按 HeaderBatchSize 批量拉头，遇超限日志自动二分拆批）。
		// Construct the scanner with batched header fetching and recursive log-range bisection.
		sc := evmscanner.NewEVMScanner(adapter, evmscanner.Options{
			ChainNetworkID:  netID,
			HeaderBatchSize: target.HeaderBatchSize,
		})
		// 创建查询规划与多任务计划合并器。
		// Construct the EVM query planner and union plan merger.
		pl := evmplanner.NewEVMPlanner()
		// 创建最终性策略（确认缓冲、可选 finalized 标签与最大 Reorg 回滚深度熔断）。
		// Construct finality policy with confirmations, optional finalized tag, and max reorg depth.
		pol := evmfinality.NewEVMFinalityPolicy(evmfinality.PolicyOptions{
			Confirmations:    target.Confirmations,
			UseFinalizedHead: target.UseFinalizedHead,
			MaxReorgDepth:    target.MaxReorgDepth,
		})
		// 装配单链多任务扇出 Ingestor（sc 同时充当 BlockScanner 与 EventScanner，pl 同时充当 QueryPlanner 与 PlanMerger）。
		// Wire the single-chain, multi-task fan-out Ingestor (sc satisfies both scanners; pl both planner and merger).
		ing, err := runner.NewIngestor(adapter, sc, sc, pl, pl, pol, ingestStore, tasks, runner.IngestorOptions{
			ChainNetworkID: netID,
			BatchSize:      target.BatchSize,
			Logger:         logger,
		})
		if err != nil {
			return err
		}

		// 持续轮询同步，直到收到 ctx 取消信号。
		// Continuously execute sync iterations until ctx is canceled.
		for {
			// 执行一轮采集：校验 Reorg → 批量拉头 → 合并计划拉事件 → 内存扇出 → 单事务落库。
			// Run one cycle: reorg check, batch headers, union events, in-memory fan-out, atomic commit.
			synced, err := ing.SyncOnce(ctx)
			if err != nil {
				// 若是因为程序正在退出导致的取消，直接跳出循环。
				// Break immediately if the error was caused by process shutdown.
				if ctx.Err() != nil {
					break
				}
				// 否则累加错误计数指标并打印错误，等待下轮重试（绝不跳过区块）。
				// Increment error metric, log failure, and retry next cycle without skipping blocks.
				met.AddCounter("indexer_sync_errors_total", 1)
				logger.Error("ingest iteration failed", "err", err)
			} else if synced > 0 {
				// 本轮成功提交新区块时累加已同步区块数指标。
				// Increment ingested-blocks metric when new blocks commit successfully.
				met.AddCounter("indexer_blocks_ingested_total", synced)
			}

			// 默认等待 poll_interval（如 5s）；若本轮刚追到新块则仅等 10ms 立即追赶下一批。
			// Wait poll_interval when caught up; sleep only 10ms when actively catching up.
			wait := target.PollInterval
			if synced > 0 && err == nil {
				wait = 10 * time.Millisecond
			}
			// 使用 Timer + select 同时等待定时器和退出信号，确保收到 Ctrl+C 能毫秒级响应。
			// Use Timer with select so shutdown signals interrupt the wait immediately.
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				// 跳出外层 for 循环进入优雅停机收尾。
				// Exit the polling loop and proceed to graceful shutdown.
				goto shutdown
			case <-timer.C:
				// 定时器到期，进入下一轮 SyncOnce。
				// Timer fired; continue to the next SyncOnce cycle.
			}
		}
	} else {
		// 纯 api 模式：阻塞等待 Ctrl+C 或 SIGTERM 取消信号。
		// API-only mode: block until SIGINT or SIGTERM cancels ctx.
		<-ctx.Done()
	}

shutdown:
	// 若启动过 HTTP 服务，预留最多 5 秒优雅排空正在处理的请求后再关闭。
	// Gracefully drain in-flight HTTP requests for up to 5 seconds before exiting.
	if mode == app.ModeAll || mode == app.ModeAPI {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}
	// 返回上下文结束原因（正常停机时为 context.Canceled）。
	// Return the context error (context.Canceled on normal shutdown).
	return ctx.Err()
}
