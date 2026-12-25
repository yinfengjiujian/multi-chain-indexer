package finality

import (
	"context"
	"fmt"
	"strings"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 EVMFinalityPolicy 实现 ports.FinalityPolicy 接口。
// Compile-time check ensuring EVMFinalityPolicy implements ports.FinalityPolicy.
var _ ports.FinalityPolicy = (*EVMFinalityPolicy)(nil)

// PolicyOptions 配置 EVM 最终性策略参数（确认缓冲、原生 finalized 标签开关与最大回滚深度）。
// PolicyOptions configures EVM finality settings including confirmation lag, finalized head usage, and max reorg depth.
type PolicyOptions struct {
	// 确认数缓冲（未开 UseFinalizedHead 时追 latest - Confirmations）。
	// Confirmation lag behind chain head.
	Confirmations uint64
	// 是否优先追链原生 finalized 高度标签。
	// Whether to prefer the native finalized tag.
	UseFinalizedHead bool
	// 自动回滚最大深度阈值（0 表示不限，超限返回 ErrReorgTooDeep）。
	// Maximum automatic rollback depth before refusing deletion.
	MaxReorgDepth uint64
}

// EVMFinalityPolicy 实现 EVM 链的安全头计算、parentHash 连续性校验与 Reorg 深度安全阀。
// EVMFinalityPolicy implements EVM safe-head computation, parentHash continuity checking, and reorg depth guards.
type EVMFinalityPolicy struct {
	// 最终性策略参数。
	// Finality policy options.
	opts PolicyOptions
}

// NewEVMFinalityPolicy 创建 EVMFinalityPolicy 实例。
// NewEVMFinalityPolicy constructs an EVMFinalityPolicy instance.
func NewEVMFinalityPolicy(opts PolicyOptions) *EVMFinalityPolicy {
	return &EVMFinalityPolicy{opts: opts}
}

// ChainType 返回所属链家族 evm。
// ChainType returns the chain type evm.
func (p *EVMFinalityPolicy) ChainType() model.ChainType { return model.ChainTypeEVM }

// SafeHead 计算可安全索引的最高区块高度；优先使用原生 finalized 标签（当开启且适配器支持时）。
// SafeHead returns the highest safe block height, preferring the native finalized tag when enabled and supported.
func (p *EVMFinalityPolicy) SafeHead(ctx context.Context, adapter ports.ChainAdapter) (uint64, error) {
	// 若配置开启 use_finalized_head 且当前链适配器支持 FinalizedHeightProvider，则直接追原生 finalized。
	// When use_finalized_head is enabled and supported by the adapter, follow the native finalized height.
	if p.opts.UseFinalizedHead {
		if fp, ok := adapter.(ports.FinalizedHeightProvider); ok {
			return fp.FinalizedHeight(ctx)
		}
	}
	// 否则回退到“最新块高度 - 确认数缓冲”，避免无符号整数下溢。
	// Otherwise fall back to latest - confirmations, guarding against uint64 underflow.
	latest, err := adapter.LatestHeight(ctx)
	if err != nil {
		return 0, err
	}
	if latest < p.opts.Confirmations {
		return 0, nil
	}
	return latest - p.opts.Confirmations, nil
}

// VerifyContinuity 校验下一区块的 ParentHash 是否衔接上一规范区块 Hash；不一致返回 false。
// VerifyContinuity reports whether next.ParentHash matches localPrev.Hash (case-insensitive).
func (p *EVMFinalityPolicy) VerifyContinuity(localPrev *model.RawBlock, next *model.RawBlock) bool {
	if localPrev == nil || next == nil {
		return true
	}
	return strings.EqualFold(localPrev.Hash, next.ParentHash)
}

// CheckReorgDepth 校验分叉回滚深度是否超过安全阈值；超限时返回 ErrReorgTooDeep 阻止自动删库。
// CheckReorgDepth returns ErrReorgTooDeep if the rollback depth exceeds the configured MaxReorgDepth safety limit.
func (p *EVMFinalityPolicy) CheckReorgDepth(localTip, forkBlock uint64) error {
	if p.opts.MaxReorgDepth == 0 || forkBlock > localTip {
		return nil
	}
	depth := localTip - forkBlock + 1
	if depth > p.opts.MaxReorgDepth {
		return fmt.Errorf("%w: depth=%d exceeds max_reorg_depth=%d (tip=%d fork=%d)",
			coreerrors.ErrReorgTooDeep, depth, p.opts.MaxReorgDepth, localTip, forkBlock)
	}
	return nil
}
