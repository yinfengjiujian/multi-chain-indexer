package memory

import (
	"context"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// TestSyncGapCoalescingAndLifecycle 验证相邻缺口自动合并、非 open 不合并以及状态更新。
// TestSyncGapCoalescingAndLifecycle verifies open gap coalescing, isolation of resolved rows, and status transitions.
func TestSyncGapCoalescingAndLifecycle(t *testing.T) {
	ctx := context.Background()
	store := NewIngestMemoryStore()

	g1, err := store.RecordSyncGap(ctx, model.SyncGap{ChainNetworkID: 1, FromHeight: 100, ToHeight: 109, Reason: "4444"})
	if err != nil {
		t.Fatalf("record g1: %v", err)
	}
	// 相邻区间 [110, 119] 应自动合并成 [100, 119]。
	// Adjacent range [110, 119] should coalesce into [100, 119].
	g2, err := store.RecordSyncGap(ctx, model.SyncGap{ChainNetworkID: 1, FromHeight: 110, ToHeight: 119, Reason: "4444"})
	if err != nil {
		t.Fatalf("record g2: %v", err)
	}
	if g2.ID != g1.ID || g2.FromHeight != 100 || g2.ToHeight != 119 {
		t.Fatalf("expected coalesced [100,119] id=%d, got %+v", g1.ID, g2)
	}

	jobID := int64(7)
	if err := store.UpdateSyncGapStatus(ctx, 1, g1.ID, model.GapStatusResolved, &jobID); err != nil {
		t.Fatalf("update status: %v", err)
	}
	// 已 resolved 后再登记相邻区间不得覆盖旧行。
	// New adjacent gap after resolution must create a fresh row.
	g3, err := store.RecordSyncGap(ctx, model.SyncGap{ChainNetworkID: 1, FromHeight: 120, ToHeight: 129, Reason: "4444"})
	if err != nil {
		t.Fatalf("record g3: %v", err)
	}
	if g3.ID == g1.ID {
		t.Fatalf("expected new gap row after previous gap resolved")
	}

	openItems, err := store.ListSyncGaps(ctx, 1, "open", 10)
	if err != nil || len(openItems) != 1 || openItems[0].FromHeight != 120 {
		t.Fatalf("unexpected open gaps: %+v err=%v", openItems, err)
	}
}
