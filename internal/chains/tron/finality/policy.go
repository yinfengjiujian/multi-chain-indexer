package finality

import (
	"context"
	"fmt"
	"strings"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 TRONFinalityPolicy 实现 ports.FinalityPolicy 接口。
// Compile-time check ensuring TRONFinalityPolicy satisfies ports.FinalityPolicy.
var _ ports.FinalityPolicy = (*TRONFinalityPolicy)(nil)

// PolicyOptions 配置波场 TRON 的确认滞后与分叉深度阈值。
// PolicyOptions configures confirmation lag, solidified-head mode, and max reorg depth for TRON.
type PolicyOptions struct {
	// 安全头相对最新高度的确认缓冲块数（use_finalized_head=false 时生效）。
	// Confirmation lag behind latest head when not using solidified head.
	Confirmations uint64
	// 是否优先使用 /walletsolidity/getnowblock 固化高度。
	// Whether to follow TRON's native solidified head.
	UseFinalizedHead bool
	// 最大允许自动回滚深度（预留给 Runner 安全阀）。
	// Maximum allowed automatic rollback depth.
	MaxReorgDepth uint64
}

// TRONFinalityPolicy 实现波场 TRON 的安全头推进与 parentHash 连续性校验。
// TRONFinalityPolicy implements safe-head calculation and parentHash continuity checks for TRON.
type TRONFinalityPolicy struct {
	// 策略参数配置。
	// Policy configuration options.
	opts PolicyOptions
}

// NewTRONFinalityPolicy 创建一个波场 TRON 最终性策略实例。
// NewTRONFinalityPolicy constructs a TRON finality policy.
func NewTRONFinalityPolicy(opts PolicyOptions) *TRONFinalityPolicy {
	return &TRONFinalityPolicy{opts: opts}
}

// ChainType 返回固定家族标识 tron。
// ChainType returns model.ChainTypeTRON.
func (p *TRONFinalityPolicy) ChainType() model.ChainType { return model.ChainTypeTRON }

// MaxReorgDepth 返回允许的最大自动回滚深度。
// MaxReorgDepth returns the configured maximum rollback depth.
func (p *TRONFinalityPolicy) MaxReorgDepth() uint64 { return p.opts.MaxReorgDepth }

// SafeHead 返回当前可安全索引的波场区块高度（支持固化块或 confirmations 缓冲）。
// SafeHead returns the safe block height using either solidified head or confirmation lag.
func (p *TRONFinalityPolicy) SafeHead(ctx context.Context, adapter ports.ChainAdapter) (uint64, error) {
	if p.opts.UseFinalizedHead {
		if fp, ok := adapter.(ports.FinalizedHeightProvider); ok {
			return fp.FinalizedHeight(ctx)
		}
		return 0, fmt.Errorf("%w: tron adapter does not support solidified head", coreerrors.ErrFatalConfig)
	}
	latest, err := adapter.LatestHeight(ctx)
	if err != nil {
		return 0, err
	}
	if latest <= p.opts.Confirmations {
		return 0, nil
	}
	return latest - p.opts.Confirmations, nil
}

// VerifyContinuity 校验下一个区块的 ParentHash 是否与上一规范区块 Hash 严格一致。
// VerifyContinuity returns true when next.ParentHash matches localPrev.Hash.
func (p *TRONFinalityPolicy) VerifyContinuity(localPrev *model.RawBlock, next *model.RawBlock) bool {
	if localPrev == nil || next == nil {
		return true
	}
	return strings.EqualFold(localPrev.Hash, next.ParentHash)
}
