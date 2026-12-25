package planner

import (
	"context"
	"reflect"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
)

// TestEVMPlannerBuildAndMerge 验证各类 Scope 转 QueryPlan 以及多任务计划合并去重逻辑。
// TestEVMPlannerBuildAndMerge verifies Scope-to-QueryPlan translation and multi-task union merging.
func TestEVMPlannerBuildAndMerge(t *testing.T) {
	ctx := context.Background()
	p := NewEVMPlanner()

	fullPlan, err := p.BuildPlan(ctx, scope.NewFullScope(), 100, 150)
	if err != nil || !fullPlan.FullScan {
		t.Fatalf("expected FullScan=true, got %+v err=%v", fullPlan, err)
	}

	addrPlan, err := p.BuildPlan(ctx, scope.NewAddressScope([]string{"0xAlice"}), 100, 150)
	if err != nil || !addrPlan.FullScan {
		t.Fatalf("expected address scope not pushed down (FullScan=true), got %+v err=%v", addrPlan, err)
	}

	c1, err := p.BuildPlan(ctx, scope.NewContractScope([]string{"0xTokenB", "0xTokenA"}), 100, 150)
	if err != nil || c1.FullScan || !reflect.DeepEqual(c1.Contracts, []string{"0xtokena", "0xtokenb"}) {
		t.Fatalf("unexpected contract plan c1: %+v err=%v", c1, err)
	}

	c2, err := p.BuildPlan(ctx, scope.NewContractScope([]string{"0xTokenC", "0xTokenA"}), 120, 180)
	if err != nil {
		t.Fatalf("unexpected c2 err: %v", err)
	}

	// 两个合约任务合并：取并集、高度取外包区间。
	// Merging two contract tasks yields unioned contracts and enclosing height range.
	c1.TopicsOrTypes = []string{"0xT1"}
	c2.TopicsOrTypes = []string{"0xT2", "0xT1"}
	mergedContracts, err := p.Merge([]model.QueryPlan{c1, c2})
	if err != nil {
		t.Fatalf("merge error: %v", err)
	}
	if mergedContracts.FullScan || mergedContracts.FromHeight != 100 || mergedContracts.ToHeight != 180 {
		t.Fatalf("unexpected merged bounds: %+v", mergedContracts)
	}
	if !reflect.DeepEqual(mergedContracts.Contracts, []string{"0xtokena", "0xtokenb", "0xtokenc"}) {
		t.Fatalf("unexpected merged contracts: %+v", mergedContracts.Contracts)
	}
	if !reflect.DeepEqual(mergedContracts.TopicsOrTypes, []string{"0xt1", "0xt2"}) {
		t.Fatalf("unexpected merged topics: %+v", mergedContracts.TopicsOrTypes)
	}

	// 混入全量任务后合并结果必须退化为 FullScan=true，不得漏掉 full 任务事件。
	// Mixing a full-scan task must yield FullScan=true with no contract filter.
	mergedFull, err := p.Merge([]model.QueryPlan{c1, fullPlan})
	if err != nil || !mergedFull.FullScan || len(mergedFull.Contracts) != 0 || len(mergedFull.TopicsOrTypes) != 0 {
		t.Fatalf("expected full union plan, got %+v err=%v", mergedFull, err)
	}

	// 组合 AND Scope（合约 + 地址）应下推合约白名单减少 RPC 流量。
	// Composite AND (contract + address) should push down contract filter to save RPC calls.
	andScope, err := scope.NewCompositeScope(
		scope.OpAND,
		scope.NewContractScope([]string{"0xUSDC"}),
		scope.NewAddressScope([]string{"0xAlice"}),
	)
	if err != nil {
		t.Fatalf("composite error: %v", err)
	}
	andPlan, err := p.BuildPlan(ctx, andScope, 10, 20)
	if err != nil || andPlan.FullScan || !reflect.DeepEqual(andPlan.Contracts, []string{"0xusdc"}) {
		t.Fatalf("unexpected composite AND plan: %+v err=%v", andPlan, err)
	}

	if _, err := p.BuildPlan(ctx, scope.NewFullScope(), 20, 10); err == nil {
		t.Fatal("expected error for inverted range")
	}
	if _, err := p.Merge(nil); err == nil {
		t.Fatal("expected error for empty merge slice")
	}

	// 仅原生 ETH 任务的 FullScan 不得擦除日志合约任务的 Contracts 过滤条件。
	// A full-scan native-only plan must NOT strip contract filters from log-based tasks.
	nativeFull := model.QueryPlan{
		FromHeight:    100,
		ToHeight:      150,
		FullScan:      true,
		TopicsOrTypes: []string{decoder.TopicNativeTransfer},
	}
	mergedMixed, err := p.Merge([]model.QueryPlan{c1, nativeFull})
	if err != nil {
		t.Fatalf("mixed contract+native merge error: %v", err)
	}
	if mergedMixed.FullScan || !reflect.DeepEqual(mergedMixed.Contracts, []string{"0xtokena", "0xtokenb"}) {
		t.Fatalf("expected contract filter preserved alongside native plan, got %+v", mergedMixed)
	}
	if !reflect.DeepEqual(mergedMixed.TopicsOrTypes, []string{"0xt1", decoder.TopicNativeTransfer}) {
		t.Fatalf("unexpected mixed topics: %+v", mergedMixed.TopicsOrTypes)
	}
}
