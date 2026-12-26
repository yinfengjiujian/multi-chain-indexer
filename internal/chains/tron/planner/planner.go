package planner

import (
	"context"
	"sort"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 TRONPlanner 实现 QueryPlanner 与 PlanMerger 接口。
// Compile-time checks ensuring TRONPlanner implements QueryPlanner and PlanMerger.
var (
	_ ports.QueryPlanner = (*TRONPlanner)(nil)
	_ ports.PlanMerger   = (*TRONPlanner)(nil)
)

// TRONPlanner 负责把任务 Scope 翻译并合并为单次采集的 TRON 查询计划。
// TRONPlanner translates and merges task scopes into a single-fetch TRON QueryPlan.
type TRONPlanner struct{}

// NewTRONPlanner 创建 TRON 查询计划器实例。
// NewTRONPlanner constructs a TRONPlanner.
func NewTRONPlanner() *TRONPlanner { return &TRONPlanner{} }

// ChainType 返回固定家族标识 tron。
// ChainType returns model.ChainTypeTRON.
func (p *TRONPlanner) ChainType() model.ChainType { return model.ChainTypeTRON }

// BuildPlan 根据任务 Scope 与区块区间构建单个 TRON QueryPlan（TopicsOrTypes 留空由 Ingestor 按任务解码器精确填充）。
// BuildPlan creates a QueryPlan for a single TRON task, leaving TopicsOrTypes empty so Ingestor derives them from each decoder.
func (p *TRONPlanner) BuildPlan(_ context.Context, sc ports.Scope, fromHeight, toHeight uint64) (model.QueryPlan, error) {
	plan := model.QueryPlan{
		FromHeight: fromHeight,
		ToHeight:   toHeight,
	}
	if sc == nil {
		plan.FullScan = true
		return plan, nil
	}
	params := sc.Params()
	if full, _ := params["fullScan"].(bool); full {
		plan.FullScan = true
	}
	if rawContracts, ok := params["contracts"].([]string); ok && len(rawContracts) > 0 {
		plan.Contracts = append([]string(nil), rawContracts...)
	} else {
		plan.FullScan = true
	}
	return plan, nil
}

// Merge 将同一条波场网络上多个启用任务的查询计划合并为最小并集，确保每块只抓一次。
// Merge combines multiple task QueryPlans into a deduplicated union plan.
func (p *TRONPlanner) Merge(plans []model.QueryPlan) (model.QueryPlan, error) {
	if len(plans) == 0 {
		return model.QueryPlan{}, nil
	}
	merged := model.QueryPlan{
		FromHeight: plans[0].FromHeight,
		ToHeight:   plans[0].ToHeight,
	}
	topicSet := make(map[string]struct{})
	contractSet := make(map[string]struct{})
	for _, pl := range plans {
		if pl.FromHeight < merged.FromHeight {
			merged.FromHeight = pl.FromHeight
		}
		if pl.ToHeight > merged.ToHeight {
			merged.ToHeight = pl.ToHeight
		}
		if pl.FullScan {
			merged.FullScan = true
		}
		for _, c := range pl.Contracts {
			if c != "" {
				contractSet[c] = struct{}{}
			}
		}
		for _, t := range pl.TopicsOrTypes {
			if t != "" {
				topicSet[t] = struct{}{}
			}
		}
	}
	if !merged.FullScan {
		for c := range contractSet {
			merged.Contracts = append(merged.Contracts, c)
		}
		sort.Strings(merged.Contracts)
	}
	for t := range topicSet {
		merged.TopicsOrTypes = append(merged.TopicsOrTypes, t)
	}
	sort.Strings(merged.TopicsOrTypes)
	return merged, nil
}
