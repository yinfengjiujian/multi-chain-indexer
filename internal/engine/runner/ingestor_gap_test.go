package runner_test

import (
	"context"
	"errors"
	"testing"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// stubGapAdapter 为缺口策略测试提供固定安全头高度。
// stubGapAdapter supplies a fixed head height for pruned-history gap tests.
type stubGapAdapter struct{ head uint64 }

func (a stubGapAdapter) ChainType() model.ChainType { return model.ChainTypeEVM }
func (a stubGapAdapter) Network() string            { return "ethereum-sepolia" }
func (a stubGapAdapter) NetworkIdentity(context.Context) (model.NetworkIdentity, error) {
	return model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111"}, nil
}
func (a stubGapAdapter) LatestHeight(context.Context) (uint64, error) { return a.head, nil }
func (stubGapAdapter) Close() error                                   { return nil }

// stubGapScanner 提供连续区块头并在 FetchEvents 返回 ErrHistoryPruned。
// stubGapScanner yields continuous headers while returning ErrHistoryPruned from FetchEvents.
type stubGapScanner struct{}

func (stubGapScanner) FetchBlocks(_ context.Context, from, to uint64) ([]model.RawBlock, error) {
	var out []model.RawBlock
	for h := from; h <= to; h++ {
		out = append(out, model.RawBlock{
			ChainNetworkID: 1,
			ChainType:      model.ChainTypeEVM,
			Height:         h,
			Hash:           hashForHeight(h),
			ParentHash:     hashForHeight(h - 1),
			Timestamp:      h * 12,
		})
	}
	return out, nil
}

func (stubGapScanner) FetchEvents(context.Context, model.QueryPlan) ([]model.RawEvent, error) {
	return nil, coreerrors.ErrHistoryPruned
}

// hashForHeight 生成确定性区块哈希字符串用于连续性测试。
// hashForHeight generates deterministic mock block hashes for continuity checks.
func hashForHeight(h uint64) string {
	return "0x" + string(rune('a'+(h%26))) + "_hash"
}

// TestIngestorPrunedHistoryPolicies 验证 halt 与 skip_and_record 两种缺口策略的行为差异。
// TestIngestorPrunedHistoryPolicies verifies halt vs skip_and_record behavior on ErrHistoryPruned.
func TestIngestorPrunedHistoryPolicies(t *testing.T) {
	ctx := context.Background()

	t.Run("halt records gap and keeps cursor", func(t *testing.T) {
		store := memory.NewIngestMemoryStore()
		netID, err := store.EnsureNetwork(ctx, model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111"})
		if err != nil {
			t.Fatalf("EnsureNetwork failed: %v", err)
		}
		ing, err := runner.NewIngestor(
			stubGapAdapter{head: 20},
			stubGapScanner{},
			stubGapScanner{},
			&stubPlannerImpl{},
			&stubPlannerImpl{},
			&stubFinalityImpl{},
			store,
			[]runner.TaskBinding{{TaskKey: "erc20", Scope: &stubScopeImpl{}, Decoder: &stubDecoderImpl{}}},
			runner.IngestorOptions{
				ChainNetworkID: netID,
				BatchSize:      5,
				StartBlock:     10,
				GapStore:       store,
				GapPolicy:      model.GapPolicyHalt,
			},
		)
		if err != nil {
			t.Fatalf("NewIngestor failed: %v", err)
		}

		synced, err := ing.SyncOnce(ctx)
		if !errors.Is(err, coreerrors.ErrHistoryPruned) || synced != 0 {
			t.Fatalf("expected ErrHistoryPruned and synced=0, got synced=%d err=%v", synced, err)
		}
		if _, _, found, _ := store.GetNetworkCursor(ctx, netID); found {
			t.Fatalf("expected cursor untouched under halt policy")
		}
		gaps, _ := store.ListSyncGaps(ctx, netID, "", 10)
		if len(gaps) != 1 || gaps[0].FromHeight != 10 || gaps[0].ToHeight != 14 {
			t.Fatalf("unexpected gaps: %+v", gaps)
		}
	})

	t.Run("skip_and_record records gap and advances cursor with headers", func(t *testing.T) {
		store := memory.NewIngestMemoryStore()
		netID, _ := store.EnsureNetwork(ctx, model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111"})
		var gapHookCalls int
		ing, err := runner.NewIngestor(
			stubGapAdapter{head: 20},
			stubGapScanner{},
			stubGapScanner{},
			&stubPlannerImpl{},
			&stubPlannerImpl{},
			&stubFinalityImpl{},
			store,
			[]runner.TaskBinding{{TaskKey: "erc20", Scope: &stubScopeImpl{}, Decoder: &stubDecoderImpl{}}},
			runner.IngestorOptions{
				ChainNetworkID: netID,
				BatchSize:      5,
				StartBlock:     10,
				GapStore:       store,
				GapPolicy:      model.GapPolicySkipAndRecord,
				OnGapRecorded:  func(uint64, uint64, error) { gapHookCalls++ },
			},
		)
		if err != nil {
			t.Fatalf("NewIngestor failed: %v", err)
		}

		synced, err := ing.SyncOnce(ctx)
		if err != nil || synced != 5 {
			t.Fatalf("expected synced=5 nil error, got synced=%d err=%v", synced, err)
		}
		// 第二批连续缺口应自动合并为 [10, 19]。
		// Second consecutive pruned batch should coalesce into [10, 19].
		if _, err := ing.SyncOnce(ctx); err != nil {
			t.Fatalf("second SyncOnce failed: %v", err)
		}
		tip, _, found, _ := store.GetNetworkCursor(ctx, netID)
		if !found || tip != 19 {
			t.Fatalf("expected tip=19, got found=%v tip=%d", found, tip)
		}
		gaps, _ := store.ListSyncGaps(ctx, netID, "", 10)
		if len(gaps) != 1 || gaps[0].FromHeight != 10 || gaps[0].ToHeight != 19 || gapHookCalls != 2 {
			t.Fatalf("expected coalesced gap [10,19] and 2 hook calls, got %+v hooks=%d", gaps, gapHookCalls)
		}
	})
}

type stubPlannerImpl struct{}

func (stubPlannerImpl) ChainType() model.ChainType { return model.ChainTypeEVM }
func (stubPlannerImpl) BuildPlan(_ context.Context, _ ports.Scope, from, to uint64) (model.QueryPlan, error) {
	return model.QueryPlan{FromHeight: from, ToHeight: to, FullScan: true}, nil
}
func (stubPlannerImpl) Merge(plans []model.QueryPlan) (model.QueryPlan, error) {
	return plans[0], nil
}

type stubFinalityImpl struct{}

func (stubFinalityImpl) ChainType() model.ChainType { return model.ChainTypeEVM }
func (stubFinalityImpl) SafeHead(ctx context.Context, a ports.ChainAdapter) (uint64, error) {
	return a.LatestHeight(ctx)
}
func (stubFinalityImpl) VerifyContinuity(prev, curr *model.RawBlock) bool {
	return curr.ParentHash == prev.Hash
}
func (stubFinalityImpl) DetermineFinality(uint64, uint64) model.FinalityStatus {
	return model.FinalityConfirmed
}

type stubScopeImpl struct{}

func (stubScopeImpl) Name() string                                         { return "full" }
func (stubScopeImpl) Params() map[string]any                               { return nil }
func (stubScopeImpl) Validate() error                                      { return nil }
func (stubScopeImpl) Match(context.Context, *model.RawEvent) (bool, error) { return true, nil }

type stubDecoderImpl struct{}

func (stubDecoderImpl) Name() string               { return "erc20" }
func (stubDecoderImpl) Version() string            { return "v1" }
func (stubDecoderImpl) ChainType() model.ChainType { return model.ChainTypeEVM }
func (stubDecoderImpl) SupportedTypes() []string   { return []string{"0xtransfer"} }
func (stubDecoderImpl) Decode(context.Context, *model.RawEvent) ([]model.DecodedRecord, error) {
	return nil, nil
}
