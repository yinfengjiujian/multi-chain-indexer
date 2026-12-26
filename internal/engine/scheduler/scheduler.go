package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
)

// Worker 描述单条链网络在 Scheduler 中的独立运行单元（彼此隔离，互不阻塞）。
// Worker represents a single chain network loop managed independently by the Scheduler.
type Worker struct {
	// 链网络标识（如 ethereum-sepolia），用于日志追踪。
	// Chain network key used in logs.
	Network string
	// 追平安全头后的轮询间隔时间。
	// Polling interval when caught up to the safe head.
	PollInterval time.Duration
	// 单轮采集回调，返回本轮新提交的区块数与错误。
	// Single sync iteration callback returning ingested block count and error.
	SyncOnce func(ctx context.Context) (uint64, error)
	// 本轮成功提交新区块后的指标回调（可选）。
	// Optional metrics hook invoked after blocks are committed.
	OnSynced func(blocks uint64)
	// 本轮同步报错后的指标回调（可选）。
	// Optional metrics hook invoked on sync failure.
	OnError func(err error)
}

// Scheduler 负责并发启动多条链的 Worker 协程，并在收到退出信号时统一优雅停机。
// Scheduler runs multiple chain workers concurrently and coordinates graceful shutdown on context cancellation.
type Scheduler struct {
	// 所有待并发调度的链 Worker 列表。
	// Chain workers managed by this Scheduler.
	workers []Worker
	// 结构化日志记录器。
	// Structured logger instance.
	log *slog.Logger
}

// New 校验并创建多链并发 Scheduler 实例。
// New validates workers and constructs a multi-chain Scheduler.
func New(logger *slog.Logger, workers ...Worker) (*Scheduler, error) {
	if len(workers) == 0 {
		return nil, fmt.Errorf("scheduler requires at least one worker")
	}
	if logger == nil {
		logger = slog.Default()
	}
	copied := make([]Worker, len(workers))
	for i, w := range workers {
		if w.SyncOnce == nil {
			return nil, fmt.Errorf("worker %q must define SyncOnce", w.Network)
		}
		if w.PollInterval <= 0 {
			w.PollInterval = 5 * time.Second
		}
		copied[i] = w
	}
	return &Scheduler{workers: copied, log: logger}, nil
}

// Run 为每条链启动独立协程并行执行 SyncOnce 循环，直到 ctx 被取消且所有协程安全退出。
// Run spawns one goroutine per worker and blocks until ctx is canceled and all workers exit cleanly.
func (s *Scheduler) Run(ctx context.Context) error {
	// WaitGroup 类似 Java 的 CountDownLatch：等待所有链协程都退出后再返回。
	// WaitGroup mirrors Java's CountDownLatch, waiting for all worker goroutines to finish.
	var wg sync.WaitGroup
	for _, w := range s.workers {
		wg.Add(1)
		// 将 worker 作为函数参数显式传入 goroutine，避免闭包误共享变量。
		// Pass worker explicitly to the goroutine to isolate each chain loop.
		go func(worker Worker) {
			defer wg.Done()
			s.runWorker(ctx, worker)
		}(w)
	}
	wg.Wait()
	return ctx.Err()
}

// runWorker 执行单条链的轮询同步循环；单条链报错只记录并重试，绝不拖垮其他链。
// runWorker executes one chain's polling loop; errors stay isolated to this worker and retry next tick.
func (s *Scheduler) runWorker(ctx context.Context, w Worker) {
	s.log.Info("chain worker started", "network", w.Network, "pollInterval", w.PollInterval)
	defer s.log.Info("chain worker stopped", "network", w.Network)

	for {
		synced, err := w.SyncOnce(ctx)
		wait := w.PollInterval
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if w.OnError != nil {
				w.OnError(err)
			}
			if errors.Is(err, coreerrors.ErrHistoryPruned) {
				// 节点裁剪历史时延长重试间隔并输出清晰排障建议，避免刷爆日志与无意义请求。
				// Back off and emit actionable diagnostics on pruned history instead of hammering the node.
				if wait < 30*time.Second {
					wait = 30 * time.Second
				}
				s.log.Error("chain history pruned by RPC node; configure an archive node in rpc_urls or enable gap_policy=skip_and_record",
					"network", w.Network,
					"retryIn", wait,
					"err", err,
				)
			} else {
				s.log.Error("chain sync iteration failed", "network", w.Network, "err", err)
			}
		} else if synced > 0 && w.OnSynced != nil {
			w.OnSynced(synced)
		}

		// 若本轮追到新块则仅等 10ms 立即追赶下一批；否则等待配置的 wait。
		// Catch up quickly (10ms) when new blocks arrived; otherwise sleep wait.
		if synced > 0 && err == nil {
			wait = 10 * time.Millisecond
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
