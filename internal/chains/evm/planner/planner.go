package planner

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 EVMPlanner 同时实现 QueryPlanner 与 PlanMerger 接口。
// Compile-time checks ensuring EVMPlanner satisfies both QueryPlanner and PlanMerger.
var (
	_ ports.QueryPlanner = (*EVMPlanner)(nil)
	_ ports.PlanMerger   = (*EVMPlanner)(nil)
)

// EVMPlanner 将任务 Scope 翻译为 EVM QueryPlan，并将同链多任务计划合并为最小并集请求。
// EVMPlanner translates task scopes into EVM QueryPlans and merges multi-task plans into a minimal union query.
type EVMPlanner struct{}

// NewEVMPlanner 创建 EVM 查询规划与合并器实例。
// NewEVMPlanner creates an EVM query planner and merger.
func NewEVMPlanner() *EVMPlanner { return &EVMPlanner{} }

// ChainType 返回所属链家族 evm。
// ChainType returns the chain type evm.
func (p *EVMPlanner) ChainType() model.ChainType { return model.ChainTypeEVM }

// BuildPlan 根据 Scope.Params 生成单个任务的 EVM 查询计划（地址监听类默认不下推海量地址）。
// BuildPlan constructs an EVM QueryPlan from Scope.Params without pushing large watch-address sets down to RPC.
func (p *EVMPlanner) BuildPlan(_ context.Context, scope ports.Scope, fromHeight, toHeight uint64) (model.QueryPlan, error) {
	if fromHeight > toHeight {
		return model.QueryPlan{}, fmt.Errorf("invalid range: fromHeight (%d) > toHeight (%d)", fromHeight, toHeight)
	}
	plan := model.QueryPlan{
		FromHeight: fromHeight,
		ToHeight:   toHeight,
	}
	if scope == nil {
		plan.FullScan = true
		return plan, nil
	}

	params := scope.Params()
	if full, ok := params["fullScan"].(bool); ok && full {
		plan.FullScan = true
		return plan, nil
	}
	if pushDown, ok := params["pushDown"].(bool); ok && !pushDown {
		// 海量监听地址不下推给 RPC FilterQuery，改为按区间/Topic 拉回后在内存 O(1) 匹配。
		// Large watched-address sets are not pushed down; events are fetched and matched in memory.
		plan.FullScan = true
		return plan, nil
	}
	if contracts := extractStringSlice(params["contracts"]); len(contracts) > 0 {
		plan.Contracts = uniqueSortedLower(contracts)
		return plan, nil
	}
	if rawChildren, ok := params["scopes"].([]map[string]any); ok {
		op, _ := params["op"].(string)
		return buildCompositePlan(op, rawChildren, fromHeight, toHeight), nil
	}

	// 未知参数或空合约列表默认不扩大为全链扫描，保持安全兜底。
	// Unknown params or empty contract lists fall back to FullScan=false so we avoid unintended full scans.
	return plan, nil
}

// Merge 将同链多个任务的 QueryPlan 合并为一个最小请求并集，保证每个区块区间只拉一次 RPC。
// Merge combines multiple QueryPlans into a minimal union plan so each block range is fetched once.
func (p *EVMPlanner) Merge(plans []model.QueryPlan) (model.QueryPlan, error) {
	if len(plans) == 0 {
		return model.QueryPlan{}, fmt.Errorf("cannot merge empty plan slice")
	}

	merged := model.QueryPlan{
		FromHeight: plans[0].FromHeight,
		ToHeight:   plans[0].ToHeight,
	}

	// 用零字节 struct{} 集合收集所有任务需要的合约地址与 Topic 并集。
	// Collect deduplicated unions of contract addresses and topics using zero-byte sets.
	// 关键细节：仅原生 ETH 转账任务（evm:native_transfer）的 FullScan 不得擦除日志任务的合约白名单。
	// Key nuance: a native-only plan's FullScan must NOT wipe out contract filters on log-based tasks.
	contractSet := make(map[string]struct{})
	topicSet := make(map[string]struct{})
	hasUnrestrictedTopics := false
	hasLogPlan := false
	logFullScan := false

	for _, pl := range plans {
		// 高度区间取覆盖所有任务的最宽范围 [min(from), max(to)]。
		// Expand the merged height window to [min(from), max(to)].
		if pl.FromHeight < merged.FromHeight {
			merged.FromHeight = pl.FromHeight
		}
		if pl.ToHeight > merged.ToHeight {
			merged.ToHeight = pl.ToHeight
		}

		isNativeOnly := isNativeOnlyPlan(pl)
		if !isNativeOnly {
			hasLogPlan = true
			if pl.FullScan {
				logFullScan = true
			} else {
				for _, c := range pl.Contracts {
					if norm := strings.ToLower(strings.TrimSpace(c)); norm != "" {
						contractSet[norm] = struct{}{}
					}
				}
			}
		}

		// 若任一日志任务未限定 Topic，合并结果也不能限定 Topic，否则会漏掉事件。
		// If any log task leaves topics unrestricted, omit topic filtering on the union plan.
		if len(pl.TopicsOrTypes) == 0 {
			hasUnrestrictedTopics = true
		} else {
			for _, t := range pl.TopicsOrTypes {
				if norm := strings.ToLower(strings.TrimSpace(t)); norm != "" {
					topicSet[norm] = struct{}{}
				}
			}
		}
	}

	// 若没有日志任务或任一日志任务需要全量扫描，合并计划标记 FullScan=true 并清空合约过滤。
	// Mark FullScan=true when there are no log plans or any log plan requires full log scanning.
	if !hasLogPlan || logFullScan {
		merged.FullScan = true
		merged.Contracts = nil
	} else {
		merged.FullScan = false
		merged.Contracts = sortedKeys(contractSet)
	}
	if !hasUnrestrictedTopics {
		merged.TopicsOrTypes = sortedKeys(topicSet)
	}
	return merged, nil
}

// isNativeOnlyPlan 判断查询计划是否仅请求原生 ETH 转账（不涉及 receipt logs 查询）。
// isNativeOnlyPlan reports whether a QueryPlan only requests native coin transfers (no receipt logs).
func isNativeOnlyPlan(pl model.QueryPlan) bool {
	if len(pl.TopicsOrTypes) == 0 {
		return false
	}
	for _, t := range pl.TopicsOrTypes {
		if strings.ToLower(strings.TrimSpace(t)) != decoder.TopicNativeTransfer {
			return false
		}
	}
	return true
}

// buildCompositePlan 针对 AND/OR 组合 Scope 推导可安全下推的合约过滤条件。
// buildCompositePlan derives safe contract push-down hints for AND/OR composite scopes.
func buildCompositePlan(op string, children []map[string]any, fromHeight, toHeight uint64) model.QueryPlan {
	plan := model.QueryPlan{FromHeight: fromHeight, ToHeight: toHeight}
	if strings.EqualFold(op, "and") {
		for _, child := range children {
			params, _ := child["params"].(map[string]any)
			if contracts := extractStringSlice(params["contracts"]); len(contracts) > 0 {
				plan.Contracts = uniqueSortedLower(contracts)
				return plan
			}
		}
		plan.FullScan = true
		return plan
	}

	// OR 组合只要有任意分支需全扫，就必须 FullScan；否则取合约并集。
	// For OR, if any branch requires a full scan we must FullScan; otherwise union contract hints.
	set := make(map[string]struct{})
	for _, child := range children {
		params, _ := child["params"].(map[string]any)
		if full, ok := params["fullScan"].(bool); ok && full {
			plan.FullScan = true
			return plan
		}
		if pushDown, ok := params["pushDown"].(bool); ok && !pushDown {
			plan.FullScan = true
			return plan
		}
		for _, c := range extractStringSlice(params["contracts"]) {
			if norm := strings.ToLower(strings.TrimSpace(c)); norm != "" {
				set[norm] = struct{}{}
			}
		}
	}
	plan.Contracts = sortedKeys(set)
	return plan
}

// extractStringSlice 从 Params 的 any 值中安全提取 []string。
// extractStringSlice safely extracts a []string from an untyped Params entry.
func extractStringSlice(v any) []string {
	if ss, ok := v.([]string); ok {
		return ss
	}
	return nil
}

// uniqueSortedLower 将字符串切片小写归一化、去重并按字典序排序。
// uniqueSortedLower lowercases, deduplicates, and sorts a string slice.
func uniqueSortedLower(items []string) []string {
	set := make(map[string]struct{}, len(items))
	for _, raw := range items {
		if norm := strings.ToLower(strings.TrimSpace(raw)); norm != "" {
			set[norm] = struct{}{}
		}
	}
	return sortedKeys(set)
}

// sortedKeys 将集合键按字典序导出为切片。
// sortedKeys returns the sorted keys of a string set.
func sortedKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
