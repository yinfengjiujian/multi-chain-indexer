package scope

import (
	"context"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// fakeAddressLoader 模拟按主键 ID 游标返回增量地址变更列表。
// fakeAddressLoader simulates cursor-based incremental watched-address loading.
type fakeAddressLoader struct {
	rows []AddressUpdate
}

// LoadAddressUpdatesSince 返回 ID 大于 afterID 的最多 limit 条记录。
// LoadAddressUpdatesSince returns up to limit rows whose ID exceeds afterID.
func (f *fakeAddressLoader) LoadAddressUpdatesSince(_ context.Context, afterID uint64, limit int) ([]AddressUpdate, error) {
	var out []AddressUpdate
	for _, row := range f.rows {
		if row.ID > afterID {
			out = append(out, row)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// TestAddressReloaderIncremental 验证新增、禁用移除与 ID 游标单调推进语义。
// TestAddressReloaderIncremental verifies incremental add, disable removal, and monotonic ID cursor tracking.
func TestAddressReloaderIncremental(t *testing.T) {
	ctx := context.Background()
	sc := NewAddressScope(nil)
	loader := &fakeAddressLoader{
		rows: []AddressUpdate{
			{ID: 1, Address: "0xAAA", Enabled: true},
			{ID: 2, Address: "0xBBB", Enabled: true},
		},
	}
	reloader, err := NewAddressReloader(sc, loader, 10)
	if err != nil {
		t.Fatalf("NewAddressReloader failed: %v", err)
	}

	applied, err := reloader.SyncOnce(ctx)
	if err != nil || applied != 2 || reloader.LastID() != 2 || sc.Count() != 2 {
		t.Fatalf("unexpected first sync: applied=%d lastID=%d count=%d err=%v", applied, reloader.LastID(), sc.Count(), err)
	}

	// 模拟新增禁用事件：将 0xaaa 下线并新增 Base58 地址。
	// Simulate disabling 0xaaa and adding a case-sensitive Base58 address.
	loader.rows = append(loader.rows,
		AddressUpdate{ID: 3, Address: "0xaaa", Enabled: false},
		AddressUpdate{ID: 4, Address: "TBase58Addr", Enabled: true},
	)
	applied, err = reloader.SyncOnce(ctx)
	if err != nil || applied != 2 || reloader.LastID() != 4 || sc.Count() != 2 {
		t.Fatalf("unexpected second sync: applied=%d lastID=%d count=%d err=%v", applied, reloader.LastID(), sc.Count(), err)
	}

	if ok, _ := sc.Match(ctx, &model.RawEvent{Participants: []string{"0xaaa"}}); ok {
		t.Fatalf("expected disabled address 0xaaa to be removed")
	}
	if ok, _ := sc.Match(ctx, &model.RawEvent{Participants: []string{"TBase58Addr"}}); !ok {
		t.Fatalf("expected newly enabled address TBase58Addr to match")
	}

	// 无新变更时返回 0。
	// Return 0 when no new updates exist beyond LastID.
	if n, err := reloader.SyncOnce(ctx); err != nil || n != 0 {
		t.Fatalf("expected 0 updates on idle sync, got n=%d err=%v", n, err)
	}

	// 验证 ExtractAddressScopes 能穿透 CompositeScope 找到内嵌 AddressScope。
	// Verify ExtractAddressScopes finds nested AddressScope instances inside CompositeScope.
	comp, err := NewCompositeScope(OpAND, NewContractScope([]string{"0x1"}), sc)
	if err != nil {
		t.Fatalf("NewCompositeScope failed: %v", err)
	}
	found := ExtractAddressScopes(comp)
	if len(found) != 1 || found[0] != sc {
		t.Fatalf("expected nested AddressScope to be extracted, got %+v", found)
	}
}
