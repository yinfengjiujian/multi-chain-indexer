package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/tokenmeta"
	trontokenmeta "github.com/yinfengjiujian/multi-chain-indexer/internal/chains/tron/tokenmeta"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/config"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/backfill"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/observability/metrics"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/postgres"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/webhook"
)

// bgJob 定义一个随 root ctx 取消自动退出的后台定时任务函数。
// bgJob represents a background loop function that exits cleanly when ctx is canceled.
type bgJob func(context.Context)

// newBackfillJob 为单条链构造独立的多链历史回填后台任务（可安全挂载在 all / indexer / api 任意模式下）。
// newBackfillJob builds the standalone historical backfill loop usable across all, indexer, and api modes.
func newBackfillJob(
	logger *slog.Logger,
	st networkStore,
	netID uint64,
	rpcScanner backfill.RPCHistoryScanner,
	providers *backfill.HistoryProviderRegistry,
) bgJob {
	bfWorker := backfill.NewWorker(
		st,
		rpcScanner,
		providers,
		st,
		backfill.WorkerOptions{
			ChainNetworkID: netID,
			Interval:       5 * time.Second,
			ChunkSize:      25,
			Logger:         logger,
		},
	)
	return func(jobCtx context.Context) {
		_ = bfWorker.Run(jobCtx)
	}
}

// buildChainBackgroundJobs 为单条链装配 tokenmeta（仅 EVM）、AddressReloader 与 webhook 后台任务。
// buildChainBackgroundJobs creates tokenmeta (EVM only), AddressReloader, and webhook background jobs for one chain.
func buildChainBackgroundJobs(
	logger *slog.Logger,
	met *metrics.Registry,
	st networkStore,
	pgStore *postgres.IngestPostgresStore,
	target config.ChainConfig,
	netID uint64,
	tasks []runner.TaskBinding,
) ([]bgJob, error) {
	var jobs []bgJob

	// 1) 代币元数据自动补全 Worker（EVM 走 eth_call，TRON 走 triggerconstantcontract 补全 TRC-20 与原生 TRX）。
	// 1) Token metadata enrichment worker (EVM eth_call or TRON triggerconstantcontract).
	var tmResolver tokenmeta.MetaResolver
	switch target.Adapter {
	case model.ChainTypeEVM:
		tmResolver = tokenmeta.NewResolver(target.RPCURL, tokenmeta.Options{Timeout: target.RPCTimeout})
	case model.ChainTypeTRON:
		tmResolver = trontokenmeta.NewResolver(target.RPCURL, trontokenmeta.Options{
			APIKey:  resolveTRONAPIKey(target.Key),
			Timeout: target.RPCTimeout,
		})
	}
	if tmResolver != nil {
		tmWorker := tokenmeta.NewWorker(tmResolver, st, tokenmeta.WorkerOptions{
			ChainNetworkID: netID,
			Interval:       30 * time.Second,
			BatchSize:      20,
			Logger:         logger,
			OnUpdated: func(n uint64) {
				met.AddCounter("indexer_tokens_enriched_total", n)
			},
		})
		jobs = append(jobs, func(jobCtx context.Context) {
			_ = tmWorker.Run(jobCtx)
		})
	}

	// 仅 PostgreSQL 模式挂载基于表轮询的热加载器与持久化 Webhook 投递队列。
	// Attach DB-backed watched address reloaders and webhook worker only when PostgreSQL is active.
	if pgStore == nil {
		return jobs, nil
	}

	// 2) 为所有包含 AddressScope（含 CompositeScope 内嵌）的任务挂载增量热加载器。
	// 2) Attach incremental reloaders to every AddressScope (including nested composite scopes).
	for _, tb := range tasks {
		for _, addrScope := range scope.ExtractAddressScopes(tb.Scope) {
			reloader, err := scope.NewAddressReloader(addrScope, pgAddressLoader{
				store:          pgStore,
				chainNetworkID: netID,
			}, 500)
			if err != nil {
				return nil, err
			}
			taskKey := tb.TaskKey
			jobs = append(jobs, func(jobCtx context.Context) {
				runAddressReloader(jobCtx, logger, target.Key, taskKey, reloader, 10*time.Second)
			})
		}
	}

	// 3) Webhook 持久化队列投递与退避重试 Worker。
	// 3) Persistent webhook delivery and retry worker.
	whWorker := webhook.NewWorker(nil, pgDeliveryStore{store: pgStore}, webhook.WorkerOptions{
		ChainNetworkID: netID,
		Interval:       5 * time.Second,
		BatchSize:      20,
		Logger:         logger,
		OnDelivered: func(n uint64) {
			met.AddCounter("indexer_webhooks_delivered_total", n)
		},
	})
	jobs = append(jobs, func(jobCtx context.Context) {
		_ = whWorker.Run(jobCtx)
	})

	return jobs, nil
}

// startBackgroundJobs 并发启动所有后台任务并返回 wait 回调，用于在退出前等待全部收尾完成。
// startBackgroundJobs launches all background jobs and returns a wait callback for graceful shutdown.
func startBackgroundJobs(ctx context.Context, jobs []bgJob) func() {
	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Add(1)
		go func(fn bgJob) {
			defer wg.Done()
			fn(ctx)
		}(job)
	}
	return wg.Wait
}

// runAddressReloader 按固定间隔执行 AddressScope 增量热加载，直到 ctx 取消。
// runAddressReloader periodically syncs watched_address changes into an AddressScope until ctx is canceled.
func runAddressReloader(
	ctx context.Context,
	logger *slog.Logger,
	network string,
	taskKey string,
	reloader *scope.AddressReloader,
	interval time.Duration,
) {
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
