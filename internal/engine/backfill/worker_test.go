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

// fakeAlchemy 模拟单地址 from -> to 分页返回。
// fakeAlchemy mocks Alchemy paginated history queries across from and to directions.
type fakeAlchemy struct{}

func (f *fakeAlchemy) FetchAssetTransfers(_ context.Context, _, _ uint64, fromAddr, toAddr string, _ []string, pageKey string) (AlchemyPage, error) {
	if fromAddr != "" && pageKey == "" {
		return AlchemyPage{
			PageKey: "p2",
			Transfers: []AlchemyTransfer{{
				BlockHeight: 5, TxHash: "0xa1", UniqueID: "alc:1", From: fromAddr, To: "0xb",
				Category: "external", TokenAddress: model.NativeTokenAddress, Symbol: "ETH", Decimals: 18, AmountRaw: "1000",
			}},
		}, nil
	}
	if toAddr != "" {
		return AlchemyPage{
			Transfers: []AlchemyTransfer{{
				BlockHeight: 6, TxHash: "0xa2", UniqueID: "alc:2", From: "0xc", To: toAddr,
				Category: "erc20", TokenAddress: "0xusdc", Symbol: "USDC", Decimals: 6, AmountRaw: "2000000",
			}},
		}, nil
	}
	return AlchemyPage{}, nil
}

// TestBackfillDualModesWithoutTouchingCursor 验证 RPC 区间（含时间换算）与 Alchemy 分页回填绝不修改主游标。
// TestBackfillDualModesWithoutTouchingCursor verifies both backfill modes complete without altering indexer_cursor.
func TestBackfillDualModesWithoutTouchingCursor(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewIngestMemoryStore()
	netID, _ := mem.EnsureNetwork(ctx, model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111"})

	// 先写入主游标在高度 99，验证回填完成后主游标纹丝不动。
	// Seed live cursor at height 99 and ensure backfill leaves it untouched.
	_ = mem.SaveIngestBatch(ctx, netID, []model.RawBlock{{ChainNetworkID: netID, Height: 99, Hash: "0xh99"}}, []model.TaskCommit{
		{TaskKey: "live", LastBlock: 99, LastHash: "0xh99"},
	})

	w := NewWorker(mem, &fakeRPCScanner{}, &fakeAlchemy{}, mem, WorkerOptions{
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
	if doneRPC.Status != model.BackfillStatusCompleted || doneRPC.FromHeight != 10 || doneRPC.ToHeight != 14 || doneRPC.InsertedCount != 2 {
		t.Fatalf("unexpected completed rpc job: %+v", doneRPC)
	}

	// 2) Alchemy 双方向分页回填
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

	// 主游标必须仍停在 99。
	// Live cursor must remain untouched at 99.
	h, hash, ok, _ := mem.GetNetworkCursor(ctx, netID)
	if !ok || h != 99 || hash != "0xh99" {
		t.Fatalf("backfill corrupted live cursor: ok=%v h=%d hash=%q", ok, h, hash)
	}
}
