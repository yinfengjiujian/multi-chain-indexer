package backfill

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// fakeRPCScanner 模拟标准 RPC 按时间换算高度、分片拉头与定向扫描。
// fakeRPCScanner mocks RPC timestamp resolution, headers, and range scanning.
type fakeRPCScanner struct{}

func (f *fakeRPCScanner) LatestHeight(context.Context) (uint64, error) { return 20, nil }
func (f *fakeRPCScanner) ResolveTimeRange(_ context.Context, _ uint64, _, _ int64) (uint64, uint64, error) {
	return 10, 14, nil
}
func (f *fakeRPCScanner) FetchBlocks(_ context.Context, from, to uint64) ([]model.RawBlock, error) {
	out := make([]model.RawBlock, 0, to-from+1)
	for h := from; h <= to; h++ {
		out = append(out, model.RawBlock{Height: h, Hash: "0xh_real", Timestamp: 1000 + h})
	}
	return out, nil
}
func (f *fakeRPCScanner) ScanRange(_ context.Context, from, _ uint64, addrs, _ []string) ([]model.DecodedRecord, error) {
	return []model.DecodedRecord{{
		Kind: "erc20_transfer",
		Transfer: &model.DecodedTransfer{
			BlockHeight: from, TxHash: "0xrpc_tx", EventIndex: "0",
			TokenAddress: "0xusdc", FromAddress: addrs[0], ToAddress: "0xother",
			Amount: big.NewInt(500), TransferType: model.TransferTypeToken,
			DecoderName: "erc20_transfer", DecoderVersion: "v1",
		},
	}}, nil
}

// fakeHistoryProvider 模拟可插拔的任意链历史 API 提供方（用于同时验证 EVM alchemy 与 TRON trongrid）。
// fakeHistoryProvider mocks a pluggable HistoryProvider for multi-chain worker tests.
type fakeHistoryProvider struct {
	name      string
	chainType model.ChainType
}

func (f *fakeHistoryProvider) Name() string               { return f.name }
func (f *fakeHistoryProvider) ChainType() model.ChainType { return f.chainType }
func (f *fakeHistoryProvider) FetchTransfers(_ context.Context, q HistoryQuery) (HistoryPage, error) {
	if q.FromAddr != "" && q.PageKey == "" {
		cat := "external"
		if f.chainType == model.ChainTypeTRON {
			cat = "trx"
		}
		return HistoryPage{
			PageKey: "p2",
			Transfers: []HistoryTransfer{{
				BlockHeight: 5, TxHash: f.name + "_a1", EventIndex: "tx", From: q.FromAddr, To: "0xb",
				Category: cat, TokenAddress: model.NativeTokenAddress, Symbol: "NATIVE", Decimals: 18, AmountRaw: "1000",
			}},
		}, nil
	}
	if q.ToAddr != "" {
		cat := "erc20"
		if f.chainType == model.ChainTypeTRON {
			cat = "trc20"
		}
		return HistoryPage{
			Transfers: []HistoryTransfer{{
				BlockHeight: 6, TxHash: f.name + "_a2", EventIndex: "3", From: "0xc", To: q.ToAddr,
				Category: cat, TokenAddress: "0xusdc", Symbol: "USDC", Decimals: 6, AmountRaw: "2000000",
			}},
		}, nil
	}
	return HistoryPage{}, nil
}

// TestBackfillMultiChainPluginsWithoutTouchingCursor 验证 rpc_range、alchemy(EVM) 与 trongrid(TRON) 共用同一 Worker 且不改主游标。
// TestBackfillMultiChainPluginsWithoutTouchingCursor verifies pluggable multi-chain providers execute cleanly without mutating indexer_cursor.
func TestBackfillMultiChainPluginsWithoutTouchingCursor(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewIngestMemoryStore()
	netID, _ := mem.EnsureNetwork(ctx, model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111"})

	_ = mem.SaveIngestBatch(ctx, netID, []model.RawBlock{{ChainNetworkID: netID, Height: 99, Hash: "0xh99"}}, []model.TaskCommit{
		{TaskKey: "live", LastBlock: 99, LastHash: "0xh99"},
	})

	reg := NewHistoryProviderRegistry()
	if err := reg.Register(&fakeHistoryProvider{name: "alchemy", chainType: model.ChainTypeEVM}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(&fakeHistoryProvider{name: "trongrid", chainType: model.ChainTypeTRON}); err != nil {
		t.Fatal(err)
	}

	w := NewWorker(mem, &fakeRPCScanner{}, reg, mem, WorkerOptions{
		ChainNetworkID: netID,
		ChunkSize:      3,
	})

	// 1) RPC 时间区间回填
	now := time.Now().UTC()
	earlier := now.Add(-time.Hour)
	rpcJob, err := mem.CreateBackfillJob(ctx, model.BackfillJob{
		ChainNetworkID: netID, Mode: model.BackfillModeRPCRange, TaskKey: "bf_rpc",
		Addresses: []string{"0xalice"}, Categories: []string{"erc20"}, FromTime: &earlier, ToTime: &now,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		worked, err := w.RunOnce(ctx)
		if err != nil {
			t.Fatalf("rpc backfill step failed: %v", err)
		}
		if !worked {
			break
		}
	}
	doneRPC, _ := mem.GetBackfillJob(ctx, netID, rpcJob.ID)
	// 两个分片均返回同一笔 0xrpc_tx#0，去重后真实新增条数应为 1。
	// Both chunks return the same 0xrpc_tx#0, so real inserted count must be 1 after dedup.
	if doneRPC.Status != model.BackfillStatusCompleted || doneRPC.FromHeight != 10 || doneRPC.ToHeight != 14 || doneRPC.InsertedCount != 1 {
		t.Fatalf("unexpected completed rpc job: %+v", doneRPC)
	}

	// 2) EVM Alchemy 插件回填
	alcJob, err := mem.CreateBackfillJob(ctx, model.BackfillJob{
		ChainNetworkID: netID, Mode: model.BackfillModeAlchemy, TaskKey: "bf_alc",
		Addresses: []string{"0xalice"}, Categories: []string{"external", "erc20"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		worked, err := w.RunOnce(ctx)
		if err != nil {
			t.Fatalf("alchemy backfill step failed: %v", err)
		}
		if !worked {
			break
		}
	}
	doneAlc, _ := mem.GetBackfillJob(ctx, netID, alcJob.ID)
	if doneAlc.Status != model.BackfillStatusCompleted || doneAlc.InsertedCount != 2 || doneAlc.ScannedCount != 3 {
		t.Fatalf("unexpected completed alchemy job: %+v", doneAlc)
	}

	// 3) 无需改动 Worker，直接运行 TRON TronGrid 插件任务（验证多链顶层设计）。
	// 3) Run a TRON trongrid plugin job through the exact same Worker without changing engine code.
	tronJob, err := mem.CreateBackfillJob(ctx, model.BackfillJob{
		ChainNetworkID: netID, Mode: model.BackfillMode("trongrid"), TaskKey: "bf_tron",
		Addresses: []string{"TBase58Alice"}, Categories: []string{"trx", "trc20"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		worked, err := w.RunOnce(ctx)
		if err != nil {
			t.Fatalf("trongrid backfill step failed: %v", err)
		}
		if !worked {
			break
		}
	}
	doneTron, _ := mem.GetBackfillJob(ctx, netID, tronJob.ID)
	if doneTron.Status != model.BackfillStatusCompleted || doneTron.InsertedCount != 2 {
		t.Fatalf("unexpected completed trongrid job: %+v", doneTron)
	}

	// 4) 重复执行相同 alchemy 任务，去重后真实新增条数必须为 0。
	// 4) Re-running the same alchemy job must record InsertedCount == 0 when every row is a duplicate.
	dupAlcJob, err := mem.CreateBackfillJob(ctx, model.BackfillJob{
		ChainNetworkID: netID, Mode: model.BackfillModeAlchemy, TaskKey: "bf_alc_dup",
		Addresses: []string{"0xalice"}, Categories: []string{"external", "erc20"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		worked, err := w.RunOnce(ctx)
		if err != nil {
			t.Fatalf("dup alchemy backfill step failed: %v", err)
		}
		if !worked {
			break
		}
	}
	doneDupAlc, _ := mem.GetBackfillJob(ctx, netID, dupAlcJob.ID)
	if doneDupAlc.Status != model.BackfillStatusCompleted || doneDupAlc.InsertedCount != 0 {
		t.Fatalf("expected 0 inserted rows on duplicate alchemy job, got %+v", doneDupAlc)
	}

	// 主游标必须仍停在 99。
	// Live cursor must remain untouched at 99.
	h, hash, ok, _ := mem.GetNetworkCursor(ctx, netID)
	if !ok || h != 99 || hash != "0xh99" {
		t.Fatalf("backfill corrupted live cursor: ok=%v h=%d hash=%q", ok, h, hash)
	}
}
