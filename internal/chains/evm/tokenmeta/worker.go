package tokenmeta

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// MetaResolver 抽象单代币元数据解析契约（供 EVM eth_call 与 TRON triggerconstantcontract 共用）。
// MetaResolver abstracts single-token metadata resolution across chain families.
type MetaResolver interface {
	Resolve(ctx context.Context, contractAddress string) (model.TokenMeta, error)
}

// TokenMetaStore 抽象代币元数据补全 Worker 所需的最小存储读写契约。
// TokenMetaStore abstracts the minimal persistence operations required by the token metadata worker.
type TokenMetaStore interface {
	ListPendingTokens(ctx context.Context, chainNetworkID uint64, limit int) ([]string, error)
	UpdateTokenMeta(ctx context.Context, chainNetworkID uint64, meta model.TokenMeta) error
}

// WorkerOptions 配置代币元数据补全 Worker 的轮询间隔、批大小与失败冷却时间。
// WorkerOptions configures polling interval, batch size, and failure cooldown for tokenmeta.Worker.
type WorkerOptions struct {
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64
	// 每轮扫描待补全代币的时间间隔。
	// Polling interval.
	Interval time.Duration
	// 单轮最多解析的代币数量。
	// Max tokens resolved per cycle.
	BatchSize int
	// 失败或空字段合约的冷却时间（避免反复请求）。
	// Retry cooldown for failing/empty contracts.
	FailCooldown time.Duration
	// 结构化日志记录器。
	// Structured logger.
	Logger *slog.Logger
	// 本轮成功回填数量后的指标回调（可选）。
	// Optional metrics hook invoked on updates.
	OnUpdated func(count uint64)
}

// Worker 定期扫描未补全 symbol/decimals 的代币并异步调用链上只读接口回填数据库。
// Worker periodically resolves pending token metadata via chain RPC calls and persists updates.
type Worker struct {
	// 代币元数据解析器（EVM eth_call 或 TRON triggerconstantcontract，带内存缓存）。
	// Underlying token metadata resolver.
	resolver MetaResolver
	// 元数据读写存储接口（PG 或内存）。
	// Storage backend implementing TokenMetaStore.
	store TokenMetaStore
	// Worker 运行参数。
	// Worker configuration options.
	opts WorkerOptions

	// 互斥锁，保护 cooldown 映射并发安全。
	// Mutex guarding the cooldown map.
	mu sync.Mutex
	// 合约地址 -> 冷却截止时间映射（0x 小写，Base58 保留大小写）。
	// Per-contract cooldown expiration timestamps.
	cooldown map[string]time.Time
}

// NewWorker 创建代币元数据后台补全 Worker（采用简单定时器 + context，不使用多余 channel）。
// NewWorker constructs a background token metadata enrichment worker using a timer and context.
func NewWorker(resolver MetaResolver, store TokenMetaStore, opts WorkerOptions) *Worker {
	if opts.Interval <= 0 {
		opts.Interval = 30 * time.Second
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 20
	}
	if opts.FailCooldown <= 0 {
		opts.FailCooldown = 10 * time.Minute
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Worker{
		resolver: resolver,
		store:    store,
		opts:     opts,
		cooldown: make(map[string]time.Time),
	}
}

// SeedNative 将原生币哨兵记录（NATIVE）幂等写入 chain_token，确保原生转账立即具备符号与小数位。
// SeedNative idempotently seeds the NATIVE sentinel token row so native transfers render symbol/decimals immediately.
func (w *Worker) SeedNative(ctx context.Context) error {
	meta, err := w.resolver.Resolve(ctx, model.NativeTokenAddress)
	if err != nil {
		return err
	}
	return w.store.UpdateTokenMeta(ctx, w.opts.ChainNetworkID, meta)
}

// RunOnce 执行单轮代币元数据补全，对失败或无返回合约施加冷却期以免阻塞正常代币。
// RunOnce runs one enrichment cycle, applying per-contract cooldowns to failing or empty tokens.
func (w *Worker) RunOnce(ctx context.Context) (int, error) {
	if w.resolver == nil || w.store == nil {
		return 0, nil
	}
	pending, err := w.store.ListPendingTokens(ctx, w.opts.ChainNetworkID, w.opts.BatchSize)
	if err != nil {
		return 0, err
	}
	if len(pending) == 0 {
		return 0, nil
	}

	now := time.Now()
	updated := 0
	for _, addr := range pending {
		if err := ctx.Err(); err != nil {
			return updated, err
		}
		key := normalizeCooldownKey(addr)
		if w.inCooldown(key, now) {
			continue
		}
		meta, err := w.resolver.Resolve(ctx, addr)
		if err != nil {
			w.markCooldown(key, now)
			w.opts.Logger.Debug("token metadata resolve failed; cooling down",
				"networkID", w.opts.ChainNetworkID,
				"token", key,
				"err", err,
			)
			continue
		}
		// 若合约成功响应但 symbol 与 decimals 均为空/0，仍写入 name 并进入冷却避免重复请求。
		// If a contract returns empty symbol and zero decimals, cool down to avoid polling it every tick.
		if meta.Symbol == "" && meta.Decimals == 0 {
			w.markCooldown(key, now)
		}
		if err := w.store.UpdateTokenMeta(ctx, w.opts.ChainNetworkID, meta); err != nil {
			w.opts.Logger.Warn("token metadata update failed",
				"networkID", w.opts.ChainNetworkID,
				"token", key,
				"err", err,
			)
			continue
		}
		updated++
	}
	if updated > 0 && w.opts.OnUpdated != nil {
		w.opts.OnUpdated(uint64(updated))
	}
	return updated, nil
}

// Run 持续按固定间隔执行补全循环，直到 ctx 被取消后优雅退出。
// Run loops RunOnce at the configured interval until ctx is canceled.
func (w *Worker) Run(ctx context.Context) error {
	// 启动时先尽力初始化 NATIVE 元信息（失败仅告警，不阻断主流程）。
	// Best-effort seed NATIVE metadata on startup without blocking the main loop on error.
	if err := w.SeedNative(ctx); err != nil && ctx.Err() == nil {
		w.opts.Logger.Warn("failed to seed native token metadata", "networkID", w.opts.ChainNetworkID, "err", err)
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if n, err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
			w.opts.Logger.Warn("tokenmeta worker cycle failed", "networkID", w.opts.ChainNetworkID, "err", err)
		} else if n > 0 {
			w.opts.Logger.Info("enriched token metadata", "networkID", w.opts.ChainNetworkID, "count", n)
		}

		timer := time.NewTimer(w.opts.Interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// inCooldown 检查指定合约地址是否仍处于失败冷却期内。
// inCooldown reports whether a token address is still within its retry cooldown window.
func (w *Worker) inCooldown(key string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	until, ok := w.cooldown[key]
	if !ok {
		return false
	}
	if now.After(until) {
		delete(w.cooldown, key)
		return false
	}
	return true
}

// markCooldown 为失败或无有效字段的合约登记冷却截止时间。
// markCooldown records the cooldown expiration timestamp for a failing or empty token.
func (w *Worker) markCooldown(key string, now time.Time) {
	w.mu.Lock()
	w.cooldown[key] = now.Add(w.opts.FailCooldown)
	w.mu.Unlock()
}

// normalizeCooldownKey 对 0x 地址转小写，对 Base58 地址（TRON/Solana）保留大小写敏感性。
// normalizeCooldownKey lowercases 0x addresses while preserving Base58 casing.
func normalizeCooldownKey(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strings.ToLower(s)
	}
	return s
}
