package main

import (
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
)

// TestResolveInitialStartBlock 验证多任务合并起步高度计算在空列表、全 0、单非零、多非零与混合场景下的行为。
// TestResolveInitialStartBlock verifies initial start block selection for empty, all-zero, single, multiple, and mixed tasks.
func TestResolveInitialStartBlock(t *testing.T) {
	// 测试用例定义（名称、输入任务绑定列表、期望起步高度）。
	// Test case struct holding case name, input task bindings, and expected start height.
	tests := []struct {
		// 用例名称。
		// Case name.
		name string
		// 输入任务绑定列表。
		// Input task bindings.
		tasks []runner.TaskBinding
		// 期望的首次无游标起步高度。
		// Expected initial start block height.
		want uint64
	}{
		{
			name:  "empty tasks",
			tasks: nil,
			want:  0,
		},
		{
			name: "all zero starts from safe head",
			tasks: []runner.TaskBinding{
				{TaskKey: "erc20", StartBlock: 0},
				{TaskKey: "erc721", StartBlock: 0},
			},
			want: 0,
		},
		{
			name: "single non-zero overrides zero default",
			tasks: []runner.TaskBinding{
				{TaskKey: "erc20", StartBlock: 0},
				{TaskKey: "erc721", StartBlock: 12403200},
			},
			want: 12403200,
		},
		{
			name: "multiple non-zero picks minimum",
			tasks: []runner.TaskBinding{
				{TaskKey: "erc20", StartBlock: 12403500},
				{TaskKey: "erc721", StartBlock: 12403200},
				{TaskKey: "native", StartBlock: 12404000},
			},
			want: 12403200,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveInitialStartBlock(tc.tasks); got != tc.want {
				t.Fatalf("resolveInitialStartBlock() = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestBackfillLockKeyDistinctFromNetworkLock 验证历史回填专用锁键与主扫描锁键确定且相互隔离。
// TestBackfillLockKeyDistinctFromNetworkLock verifies backfill lock keys are deterministic and disjoint from live ingest lock keys.
func TestBackfillLockKeyDistinctFromNetworkLock(t *testing.T) {
	net := "ethereum-sepolia"
	mainKey := networkLockKey(net)
	bfKey := backfillLockKey(net)
	if bfKey <= 0 || mainKey <= 0 {
		t.Fatalf("expected non-negative positive lock keys: main=%d backfill=%d", mainKey, bfKey)
	}
	if mainKey == bfKey {
		t.Fatalf("expected backfillLockKey to differ from networkLockKey, both=%d", bfKey)
	}
	if bfKey != backfillLockKey(net) {
		t.Fatalf("expected deterministic backfillLockKey")
	}
}
