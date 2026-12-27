package planner

import (
	"context"
	"strings"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 SolanaPlanner 实现 QueryPlanner 与 PlanMerger 接口。
// Compile-time assertions ensuring SolanaPlanner satisfies QueryPlanner and PlanMerger.
var (
	_ ports.QueryPlanner = (*SolanaPlanner)(nil)
	_ ports.PlanMerger   = (*SolanaPlanner)(nil)
)

// ContractHintProvider 允许 Scope 暴露待过滤的 SPL Mint 地址白名单（保留 Base58 大小写）。
// ContractHintProvider exposes SPL mint allowlist hints preserving Base58 case.
type ContractHintProvider interface {
	Contracts() []string
}

// AddressHintProvider 允许 Scope 暴露待监听的钱包地址列表。
// AddressHintProvider exposes watched Solana address hints.
type AddressHintProvider interface {
	Addresses() []string
}

// SolanaPlanner 将任务 Scope 翻译为 Solana 查询计划并合并多任务并集。
// SolanaPlanner translates scopes into Solana query plans and merges them for single-fetch fan-out.
type SolanaPlanner struct{}

// NewSolanaPlanner 创建 Solana 查询计划器实例。
// NewSolanaPlanner constructs a SolanaPlanner.
func NewSolanaPlanner() *SolanaPlanner { return &SolanaPlanner{} }

// ChainType 返回固定链家族标识 solana。
// ChainType returns model.ChainTypeSolana.
func (p *SolanaPlanner) ChainType() model.ChainType { return model.ChainTypeSolana }

// BuildPlan 根据单任务 Scope 生成 Slot 区间查询计划（TopicsOrTypes 留空交由 Ingestor 按解码器补填）。
// BuildPlan generates a per-task QueryPlan, letting Ingestor fill TopicsOrTypes from each decoder.
func (p *SolanaPlanner) BuildPlan(_ context.Context, sc ports.Scope, fromSlot, toSlot uint64) (model.QueryPlan, error) {
	plan := model.QueryPlan{
		FromHeight: fromSlot,
		ToHeight:   toSlot,
		FullScan:   true,
	}
	if cp, ok := sc.(ContractHintProvider); ok {
		if mints := cp.Contracts(); len(mints) > 0 {
			plan.Contracts = append([]string(nil), mints...)
			plan.FullScan = false
		}
	}
	if ap, ok := sc.(AddressHintProvider); ok {
		if addrs := ap.Addresses(); len(addrs) > 0 {
			plan.Addresses = append([]string(nil), addrs...)
		}
	}
	return plan, nil
}

// Merge 将同链多任务查询计划合并为最小并集（保留 Base58 Mint 大小写）。
// Merge unions multiple Solana query plans while preserving Base58 mint casing.
func (p *SolanaPlanner) Merge(plans []model.QueryPlan) (model.QueryPlan, error) {
	if len(plans) == 0 {
		return model.QueryPlan{FullScan: true}, nil
	}
	merged := model.QueryPlan{
		FromHeight: plans[0].FromHeight,
		ToHeight:   plans[0].ToHeight,
	}
	mintSet := make(map[string]struct{})
	addrSet := make(map[string]struct{})
	topicSet := make(map[string]struct{})
	for _, pl := range plans {
		if pl.FromHeight < merged.FromHeight {
			merged.FromHeight = pl.FromHeight
		}
		if pl.ToHeight > merged.ToHeight {
			merged.ToHeight = pl.ToHeight
		}
		if pl.FullScan || len(pl.Contracts) == 0 {
			merged.FullScan = true
		} else {
			for _, m := range pl.Contracts {
				if clean := strings.TrimSpace(m); clean != "" {
					mintSet[clean] = struct{}{}
				}
			}
		}
		for _, a := range pl.Addresses {
			if clean := strings.TrimSpace(a); clean != "" {
				addrSet[clean] = struct{}{}
			}
		}
		for _, t := range pl.TopicsOrTypes {
			if clean := strings.TrimSpace(t); clean != "" {
				topicSet[clean] = struct{}{}
			}
		}
	}
	if !merged.FullScan {
		for m := range mintSet {
			merged.Contracts = append(merged.Contracts, m)
		}
	}
	for a := range addrSet {
		merged.Addresses = append(merged.Addresses, a)
	}
	for t := range topicSet {
		merged.TopicsOrTypes = append(merged.TopicsOrTypes, t)
	}
	return merged, nil
}
