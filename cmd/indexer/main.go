package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/api"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/config"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/postgres"
)

// main 初始化配置、RPC 客户端、存储层、索引器与 HTTP API 服务，并优雅处理退出信号。
// main initializes config, RPC client, store, indexer, and HTTP API server, and handles graceful shutdown signals.
func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.LoadFromEnv()
	if err != nil {
		logger.Error("load config failed", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ethClient, err := evm.Dial(ctx, cfg.RPCURL)
	if err != nil {
		logger.Error("connect rpc failed", "err", err)
		os.Exit(1)
	}
	defer ethClient.Close()

	chainID, err := ethClient.ChainID(ctx)
	if err != nil {
		logger.Error("query chainId failed", "err", err)
		os.Exit(1)
	}

	var st ports.Store
	if cfg.DatabaseURL != "" {
		pg, err := postgres.NewPostgresStore(ctx, cfg.DatabaseURL)
		if err != nil {
			logger.Error("connect postgres failed", "err", err)
			os.Exit(1)
		}
		st = pg
		logger.Info("using PostgreSQL store")
	} else {
		st = memory.NewMemoryStore()
		logger.Warn("DATABASE_URL empty; using ephemeral in-memory store")
	}
	defer func() { _ = st.Close() }()

	idx := runner.New(ethClient, st, runner.Options{
		CursorName:    cfg.CursorName,
		Contracts:     cfg.ContractAddresses,
		StartBlock:    cfg.StartBlock,
		Confirmations: cfg.Confirmations,
		BatchSize:     cfg.BatchSize,
		PollInterval:  cfg.PollInterval,
		Logger:        logger,
	})

	httpSrv := api.NewServer(st, ethClient, cfg.CursorName).NewHTTPServer(cfg.HTTPAddr)

	go func() {
		logger.Info("HTTP API listening", "addr", cfg.HTTPAddr, "chainId", chainID.String())
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP server failed", "err", err)
			stop()
		}
	}()

	logger.Info("starting ERC-20 event indexer",
		"chainId", chainID.String(),
		"cursor", cfg.CursorName,
		"confirmations", cfg.Confirmations,
		"batchSize", cfg.BatchSize,
		"contracts", len(cfg.ContractAddresses),
	)

	if err := idx.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("indexer exited with error", "err", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	logger.Info("graceful shutdown complete")
}
