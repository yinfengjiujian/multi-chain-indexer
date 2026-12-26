package client

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/core/types"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 FailoverClient 同时实现 ChainAdapter 与 FinalizedHeightProvider 接口。
// Compile-time checks ensuring FailoverClient implements ChainAdapter and FinalizedHeightProvider.
var (
	_ ports.ChainAdapter            = (*FailoverClient)(nil)
	_ ports.FinalizedHeightProvider = (*FailoverClient)(nil)
)

// evmEndpoint 定义单节点 RPC 客户端能力，方便单测注入假节点验证故障切换。
// evmEndpoint defines the per-endpoint EVM client contract so unit tests can inject fake nodes.
type evmEndpoint interface {
	ports.ChainAdapter
	ports.FinalizedHeightProvider
	BatchHeaders(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error)
	FilterLogs(ctx context.Context, query ethereum.FilterQuery) ([]types.Log, error)
	BatchNativeTxEvents(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawEvent, error)
	Close() error
}

// FailoverOptions 配置主备多 RPC 故障切换的冷却时长、时钟源与可观测回调。
// FailoverOptions configures cooldown duration, clock injection, and failover observability hooks.
type FailoverOptions struct {
	// 单节点发生限流/超时/网络错误后的冷却时长（冷却期间优先跳过该节点）。
	// Cooldown applied to an endpoint after retryable failures.
	Cooldown time.Duration
	// 可选时钟函数（默认 time.Now，便于单测确定性推进时间）。
	// Optional clock function for deterministic unit tests.
	Now func() time.Time
	// 发生主备切换时的通知回调（参数为源节点索引、目标节点索引及触发错误）。
	// Optional hook invoked whenever a call fails over from one endpoint to another.
	OnFailover func(fromIdx, toIdx int, err error)
}

// FailoverClient 封装按顺序排列的主备 EVM RPC 节点，在限流、超时、历史裁剪或策略受限时自动切换。
// FailoverClient wraps ordered primary/backup EVM endpoints and fails over on rate limits, timeouts, pruned history, or node policy blocks.
type FailoverClient struct {
	// 保护冷却状态并发读写的互斥锁（不使用多余 channel）。
	// Mutex protecting per-endpoint cooldown timestamps.
	mu sync.Mutex
	// 有序节点列表（索引 0 为主节点，后续为备用/归档节点）。
	// Ordered endpoint clients (index 0 is primary, remainder are backups/archive nodes).
	endpoints []evmEndpoint
	// 与 endpoints 一一对应的限流/故障冷却截止时间。
	// Per-endpoint cooldown deadlines after transient failures.
	cooldownUntil []time.Time
	// 冷却时长配置。
	// Cooldown duration after retryable errors.
	cooldown time.Duration
	// 获取当前时间的函数。
	// Clock function.
	now func() time.Time
	// 故障切换回调（可选）。
	// Optional failover hook.
	onFailover func(fromIdx, toIdx int, err error)
}

// NewFailoverClient 使用已构造的节点列表创建 FailoverClient（至少包含 1 个节点）。
// NewFailoverClient constructs a FailoverClient from one or more ordered endpoints.
func NewFailoverClient(endpoints []evmEndpoint, opts FailoverOptions) (*FailoverClient, error) {
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("failover client requires at least one endpoint")
	}
	cd := opts.Cooldown
	if cd <= 0 {
		cd = 30 * time.Second
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	copied := make([]evmEndpoint, len(endpoints))
	copy(copied, endpoints)
	return &FailoverClient{
		endpoints:     copied,
		cooldownUntil: make([]time.Time, len(copied)),
		cooldown:      cd,
		now:           nowFn,
		onFailover:    opts.OnFailover,
	}, nil
}

// DialFailover 按顺序连接所有配置的 RPC 地址，返回支持主备切换的客户端。
// DialFailover connects all configured RPC URLs in order and returns a failover-capable client.
func DialFailover(ctx context.Context, rawURLs []string, opts Options, foOpts FailoverOptions) (*FailoverClient, error) {
	if len(rawURLs) == 0 {
		return nil, fmt.Errorf("dial failover (%s): no rpc urls configured", opts.Network)
	}
	endpoints := make([]evmEndpoint, 0, len(rawURLs))
	var firstErr error
	for _, u := range rawURLs {
		cli, err := Dial(ctx, u, opts)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		endpoints = append(endpoints, cli)
	}
	if len(endpoints) == 0 {
		return nil, firstErr
	}
	return NewFailoverClient(endpoints, foOpts)
}

// EndpointCount 返回当前已挂载的节点数量。
// EndpointCount returns the number of mounted RPC endpoints.
func (f *FailoverClient) EndpointCount() int {
	return len(f.endpoints)
}

// ChainType 返回固定链家族 evm。
// ChainType returns evm.
func (f *FailoverClient) ChainType() model.ChainType {
	return f.endpoints[0].ChainType()
}

// Network 返回网络名称标识。
// Network returns the network key identifier.
func (f *FailoverClient) Network() string {
	return f.endpoints[0].Network()
}

// NetworkIdentity 按主备顺序查询节点链 ID 与创世哈希。
// NetworkIdentity queries chain ID and genesis hash with automatic failover.
func (f *FailoverClient) NetworkIdentity(ctx context.Context) (model.NetworkIdentity, error) {
	var out model.NetworkIdentity
	err := f.callWithFailover(ctx, func(ep evmEndpoint) error {
		id, err := ep.NetworkIdentity(ctx)
		if err == nil {
			out = id
		}
		return err
	})
	return out, err
}

// LatestHeight 按主备顺序查询最新区块高度。
// LatestHeight queries the latest block height with automatic failover.
func (f *FailoverClient) LatestHeight(ctx context.Context) (uint64, error) {
	var out uint64
	err := f.callWithFailover(ctx, func(ep evmEndpoint) error {
		h, err := ep.LatestHeight(ctx)
		if err == nil {
			out = h
		}
		return err
	})
	return out, err
}

// FinalizedHeight 按主备顺序查询链原生 finalized 高度。
// FinalizedHeight queries the finalized block height with automatic failover.
func (f *FailoverClient) FinalizedHeight(ctx context.Context) (uint64, error) {
	var out uint64
	err := f.callWithFailover(ctx, func(ep evmEndpoint) error {
		h, err := ep.FinalizedHeight(ctx)
		if err == nil {
			out = h
		}
		return err
	})
	return out, err
}

// BatchHeaders 按主备顺序批量拉取区块头摘要。
// BatchHeaders fetches block headers with automatic failover.
func (f *FailoverClient) BatchHeaders(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	var out []model.RawBlock
	err := f.callWithFailover(ctx, func(ep evmEndpoint) error {
		blocks, err := ep.BatchHeaders(ctx, fromHeight, toHeight)
		if err == nil {
			out = blocks
		}
		return err
	})
	return out, err
}

// FilterLogs 按主备顺序执行 eth_getLogs，并在节点报 4444/限流/-32701 时自动切到备节点/归档节点。
// FilterLogs executes eth_getLogs with failover on pruned history, rate limits, or node address restrictions.
func (f *FailoverClient) FilterLogs(ctx context.Context, query ethereum.FilterQuery) ([]types.Log, error) {
	var out []types.Log
	err := f.callWithFailover(ctx, func(ep evmEndpoint) error {
		logs, err := ep.FilterLogs(ctx, query)
		if err == nil {
			out = logs
		}
		return err
	})
	return out, err
}

// BatchNativeTxEvents 按主备顺序批量采集完整区块与原生转账回执。
// BatchNativeTxEvents fetches full blocks and native transfer receipts with automatic failover.
func (f *FailoverClient) BatchNativeTxEvents(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawEvent, error) {
	var out []model.RawEvent
	err := f.callWithFailover(ctx, func(ep evmEndpoint) error {
		events, err := ep.BatchNativeTxEvents(ctx, fromHeight, toHeight)
		if err == nil {
			out = events
		}
		return err
	})
	return out, err
}

// Close 关闭全部已连接的节点客户端。
// Close closes all mounted endpoint clients.
func (f *FailoverClient) Close() error {
	var firstErr error
	for _, ep := range f.endpoints {
		if err := ep.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// callWithFailover 先尝试非冷却节点，再兜底尝试冷却中节点；遇到 ErrHistoryPruned/ErrRetryable/策略限制时立即切换。
// callWithFailover tries healthy endpoints before cooling-down ones and fails over on pruned/retryable/policy errors.
func (f *FailoverClient) callWithFailover(ctx context.Context, fn func(evmEndpoint) error) error {
	order := f.endpointOrder()
	var lastErr error
	sawPruned := false

	for i, idx := range order {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := ClassifyRPCError(fn(f.endpoints[idx]))
		if err == nil {
			return nil
		}
		lastErr = err
		if errors.Is(err, coreerrors.ErrHistoryPruned) {
			sawPruned = true
		}

		// 仅对可重试错误设置节点冷却；4444 历史裁剪只影响旧高度，不拉黑该节点的最新块查询。
		// Cool down endpoints only on transient failures; 4444 pruned errors still allow live-head reads.
		if errors.Is(err, coreerrors.ErrRetryable) {
			f.markCooldown(idx)
		}

		// 非故障切换类错误（如 ErrRangeTooLarge，留给上层二分拆批）或已是最后一个节点时直接返回。
		// Return immediately if the error is not failover-worthy (e.g., ErrRangeTooLarge) or no backup remains.
		if !isFailoverWorthy(err) || i == len(order)-1 {
			break
		}
		if f.onFailover != nil {
			f.onFailover(idx, order[i+1], err)
		}
	}

	// 若多个节点中有任意节点报告历史被裁剪且最终全部失败，优先透出 ErrHistoryPruned 供上层准确诊断。
	// Prefer surfacing ErrHistoryPruned when backups are exhausted after a pruned-history response.
	if sawPruned && lastErr != nil && !errors.Is(lastErr, coreerrors.ErrHistoryPruned) {
		return fmt.Errorf("%w: %v", coreerrors.ErrHistoryPruned, lastErr)
	}
	return lastErr
}

// endpointOrder 返回当前调用优先级序列（未冷却节点按配置顺序在前，冷却中节点排后兜底）。
// endpointOrder returns endpoint indices prioritizing non-cooling nodes followed by cooling backups.
func (f *FailoverClient) endpointOrder() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	healthy := make([]int, 0, len(f.endpoints))
	cooling := make([]int, 0)
	for i := range f.endpoints {
		if now.Before(f.cooldownUntil[i]) {
			cooling = append(cooling, i)
		} else {
			healthy = append(healthy, i)
		}
	}
	return append(healthy, cooling...)
}

// markCooldown 标记指定节点在冷却时长内暂时降级。
// markCooldown marks an endpoint as temporarily cooling down.
func (f *FailoverClient) markCooldown(idx int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cooldownUntil[idx] = f.now().Add(f.cooldown)
}

// isFailoverWorthy 判断某错误是否适合切换到下一个备用 RPC 节点重试。
// isFailoverWorthy reports whether err should trigger failover to the next configured endpoint.
func isFailoverWorthy(err error) bool {
	if errors.Is(err, coreerrors.ErrRetryable) || errors.Is(err, coreerrors.ErrHistoryPruned) {
		return true
	}
	return isNodePolicyRestricted(err)
}
