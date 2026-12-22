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
	modeFlag := flag.String("mode", string(app.ModeAll), "runtime mode: all | indexer | api")
	configFlag := flag.String("config", "configs/test.yaml", "environment YAML config path")
	baseConfigFlag := flag.String("base-config", "configs/config.yaml", "base defaults YAML config path")
	flag.Parse()

	mode, err := app.ParseMode(*modeFlag)
	if err != nil {
		slog.Error("invalid mode flag", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, stop, mode, *baseConfigFlag, *configFlag); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("indexer exited with error", "err", err)
		os.Exit(1)
	}
	slog.Info("graceful shutdown complete")
}

// run 加载分层 YAML 配置，执行防混库身份校验，并启动 HTTP API 与单链多任务扇出 Ingestor。
// run loads YAML config, verifies network identity, and runs the HTTP API and multi-task Ingestor.
func run(ctx context.Context, stop context.CancelFunc, mode app.Mode, basePath, envPath string) error {
	cfg, err := config.LoadYAML(basePath, envPath)
	if err != nil {
		return err
	}
	logger, err := logging.New(cfg.Logging.Level, cfg.Logging.Format)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	var target *config.ChainConfig
	for i := range cfg.Chains {
		if cfg.Chains[i].Enabled && cfg.Chains[i].Adapter == model.ChainTypeEVM {
			target = &cfg.Chains[i]
			break
		}
	}
	if target == nil {
		return errors.New("no enabled evm chain found in config")
	}

	logger.Info("starting multi-chain indexer",
		"env", cfg.Environment,
		"mode", mode,
		"network", target.Key,
		"rpc", logging.RedactURL(target.RPCURL),
		"dsnConfigured", cfg.Database.DSN != "",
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
	defer func() { _ = adapter.Close() }()

	ident, err := app.VerifyNetworkIdentity(ctx, adapter, target.ExpectedChainID, "")
	if err != nil {
		return err
	}

	var (
		ingestStore ports.IngestStore
		queryStore  ports.QueryStore
		netID       uint64
		closeFn     func() error
	)
	if cfg.Database.DSN != "" {
		pg, err := postgres.NewIngestPostgresStore(ctx, cfg.Database.DSN)
		if err != nil {
			return err
		}
		netID, err = pg.EnsureNetwork(ctx, ident)
		if err != nil {
			_ = pg.Close()
			return err
		}
		ingestStore = pg
		queryStore = pg
		closeFn = pg.Close
		logger.Info("using PostgreSQL store", "networkID", netID, "chainID", ident.NativeChainID)
	} else {
		mem := memory.NewIngestMemoryStore()
		netID, err = mem.EnsureNetwork(ctx, ident)
		if err != nil {
			return err
		}
		ingestStore = mem
		queryStore = mem
		closeFn = mem.Close
		logger.Warn("database.dsn empty; using ephemeral in-memory store", "networkID", netID)
	}
	defer func() { _ = closeFn() }()

	regs, err := app.BuildDefaultRegistries()
	if err != nil {
		return err
	}
	tasks, err := app.BuildTaskBindings(*target, regs)
	if err != nil {
		return err
	}

	met := metrics.NewRegistry()
	met.SetGauge("indexer_up", 1)
	httpSrv := api.NewServer(queryStore, adapter, netID).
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

	if mode == app.ModeAll || mode == app.ModeIndexer {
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
		ing, err := runner.NewIngestor(adapter, sc, sc, pl, pl, pol, ingestStore, tasks, runner.IngestorOptions{
			ChainNetworkID: netID,
			BatchSize:      target.BatchSize,
			Logger:         logger,
		})
		if err != nil {
			return err
		}

		for {
			synced, err := ing.SyncOnce(ctx)
			if err != nil {
				if ctx.Err() != nil {
					break
				}
				met.AddCounter("indexer_sync_errors_total", 1)
				logger.Error("ingest iteration failed", "err", err)
			} else if synced > 0 {
				met.AddCounter("indexer_blocks_ingested_total", synced)
			}
			wait := target.PollInterval
			if synced > 0 && err == nil {
				wait = 10 * time.Millisecond
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				goto shutdown
			case <-timer.C:
			}
		}
	} else {
		<-ctx.Done()
	}

shutdown:
	if mode == app.ModeAll || mode == app.ModeAPI {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}
	return ctx.Err()
}
