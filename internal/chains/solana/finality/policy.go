package finality

import (
	"context"
	"fmt"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 SolanaFinalityPolicy 实现 FinalityPolicy 接口。
// Compile-time check ensuring SolanaFinalityPolicy implements ports.FinalityPolicy.
var _ ports.FinalityPolicy = (*SolanaFinalityPolicy)(nil)

// PolicyOptions 配置 Solana 最终性策略（Slot 确认缓冲、是否追 finalized 与最大回滚深度）。
// PolicyOptions configures Solana finality lag, finalized head usage, and max reorg depth.
type PolicyOptions struct {
	// 安全 Slot 滞后缓冲（仅 use_finalized_head=false 且无原生确认头时生效）。
	// Confirmation slot lag fallback.
	Confirmations uint64
	// 是否优先使用 Solana finalized Slot（/getSlot?commitment=finalized）。
	// Whether to follow Solana's finalized commitment slot.
	UseFinalizedHead bool
	// 自动回滚最大 Slot 深度阈值（超过触发 ErrReorgTooDeep）。
	// Maximum automatic rollback depth before ErrReorgTooDeep.
	MaxReorgDepth uint64
}

// SolanaFinalityPolicy 实现 Solana Slot 最终性、跳块连续性与 Reorg 安全阀校验。
// SolanaFinalityPolicy enforces finalized/confirmed safe heads, skipped-slot continuity, and reorg guards.
type SolanaFinalityPolicy struct {
	// 策略参数。
	// Policy options.
	opts PolicyOptions
}

// NewSolanaFinalityPolicy 创建 Solana 最终性策略实例。
// NewSolanaFinalityPolicy constructs a SolanaFinalityPolicy.
func NewSolanaFinalityPolicy(opts PolicyOptions) *SolanaFinalityPolicy {
	if opts.MaxReorgDepth == 0 {
		opts.MaxReorgDepth = 64
	}
	return &SolanaFinalityPolicy{opts: opts}
}

// ChainType 返回固定链家族标识 solana。
// ChainType returns model.ChainTypeSolana.
func (p *SolanaFinalityPolicy) ChainType() model.ChainType { return model.ChainTypeSolana }

// SafeHead 返回当前可安全索引的最大 Slot 高度。
// SafeHead returns the highest safe Solana slot available for indexing.
func (p *SolanaFinalityPolicy) SafeHead(ctx context.Context, adapter ports.ChainAdapter) (uint64, error) {
	if p.opts.UseFinalizedHead {
		if fp, ok := adapter.(ports.FinalizedHeightProvider); ok {
			return fp.FinalizedHeight(ctx)
		}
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

// VerifyContinuity 校验前后区块连续性（Solana 允许跳过空 Slot，因此只要高度严格递增且相邻块哈希衔接即可）。
// VerifyContinuity checks block continuity while tolerating Solana's valid skipped slots.
func (p *SolanaFinalityPolicy) VerifyContinuity(prev, next *model.RawBlock) bool {
	if prev == nil || next == nil {
		return true
	}
	if next.Height <= prev.Height {
		return false
	}
	// 无跳块时严格要求 previousBlockhash == prev.Hash；发生跳块时允许按严格递增 Slot 继续。
	// Require exact previousBlockhash match when adjacent; tolerate skipped slots when Height jumps strictly forward.
	if next.Height == prev.Height+1 && prev.Hash != "" && next.ParentHash != "" {
		return prev.Hash == next.ParentHash
	}
	return true
}

// CheckReorgDepth 校验分叉回滚深度是否超过安全上限，超限返回 ErrReorgTooDeep 拒绝删库。
// CheckReorgDepth rejects automatic rollbacks deeper than MaxReorgDepth.
func (p *SolanaFinalityPolicy) CheckReorgDepth(localTip, forkSlot uint64) error {
	if localTip < forkSlot {
		return nil
	}
	depth := localTip - forkSlot + 1
	if depth > p.opts.MaxReorgDepth {
		return fmt.Errorf("%w: solana reorg depth %d exceeds max_reorg_depth=%d (tip=%d, fork=%d)",
			coreerrors.ErrReorgTooDeep, depth, p.opts.MaxReorgDepth, localTip, forkSlot)
	}
	return nil
}
