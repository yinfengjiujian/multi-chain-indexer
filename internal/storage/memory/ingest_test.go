package memory

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// TestEVMTransferPositions 验证两种写入顺序均保留不同位置的同额日志和独立原生转账。
// TestEVMTransferPositions preserves equal-valued logs and distinct native traces in both ingestion orders.
func TestEVMTransferPositions(t *testing.T) {
	for _, first := range []string{"live", "backfill"} {
		t.Run(first, func(t *testing.T) {
			ctx := context.Background()
			st := NewIngestMemoryStore()
			netID, err := st.EnsureNetwork(ctx, model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "test"})
			if err != nil {
				t.Fatal(err)
			}
			var logs []model.DecodedRecord
			for _, idx := range []string{"14", "15", "tx", "alc:internal:0", "alc:internal:1"} {
				tr := &model.DecodedTransfer{ChainNetworkID: netID, TxHash: "hash", BlockHeight: 1, EventIndex: idx,
					TokenAddress: "token", FromAddress: "from", ToAddress: "to", Amount: big.NewInt(23), TransferType: model.TransferTypeToken}
				if len(logs) >= 2 {
					tr.TokenAddress, tr.TransferType = model.NativeTokenAddress, model.TransferTypeNative
				}
				logs = append(logs, model.DecodedRecord{Transfer: tr})
			}
			blocks := []model.RawBlock{{ChainNetworkID: netID, Height: 1, Hash: "block"}}
			live := func() {
				if err := st.SaveIngestBatch(ctx, netID, blocks, []model.TaskCommit{{TaskKey: "live", Records: logs[:3]}}); err != nil {
					t.Fatal(err)
				}
			}
			backfill := func(want uint64) {
				n, err := st.SaveBackfillBatch(ctx, netID, blocks, []model.TaskCommit{{TaskKey: "backfill", Records: logs}})
				if n != want || err != nil {
					t.Fatalf("inserted %d want %d: %v", n, want, err)
				}
			}
			if first == "live" {
				live()
				backfill(2)
			} else {
				backfill(5)
				live()
			}
			backfill(0)
			rows, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 10})
			if err != nil || len(rows) != 5 {
				t.Fatalf("expected five positions, got %v: %v", rows, err)
			}
			for taskKey, want := range map[string]int{"live": 3, "backfill": 5, "unmatched": 0} {
				hits, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, TaskKey: taskKey})
				if err != nil || len(hits) != want {
					t.Fatalf("filter %s returned %d rows, want %d: %v", taskKey, len(hits), want, err)
				}
				if taskKey == "live" {
					for _, row := range hits {
						if row.TaskKey != first || len(row.TaskKeys) != 2 || row.TaskKeys[0] != "backfill" || row.TaskKeys[1] != "live" {
							t.Fatalf("lost first writer or memberships: %+v", row)
						}
					}
				}
			}
		})
	}
}

// TestIngestMemoryStoreIdempotencyKeysetAndRollback 验证防混库、幂等写入、Keyset 翻页与分叉回滚。
// TestIngestMemoryStoreIdempotencyKeysetAndRollback verifies network mismatch check, idempotency, keyset paging, and rollback.
func TestIngestMemoryStoreIdempotencyKeysetAndRollback(t *testing.T) {
	ctx := context.Background()
	st := NewIngestMemoryStore()

	netID, err := st.EnsureNetwork(ctx, model.NetworkIdentity{
		ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111", GenesisHash: "0xgen",
	})
	if err != nil || netID != 1 {
		t.Fatalf("unexpected EnsureNetwork: id=%d err=%v", netID, err)
	}
	if _, err := st.EnsureNetwork(ctx, model.NetworkIdentity{
		ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "1",
	}); !errors.Is(err, coreerrors.ErrNetworkMismatch) {
		t.Fatalf("expected ErrNetworkMismatch, got %v", err)
	}
	if err := st.SyncTasks(ctx, netID, []model.TaskSpec{
		{TaskKey: "erc20_all", DecoderName: "erc20_transfer", DecoderVersion: "v1", ScopeName: "full", Enabled: true},
	}); err != nil {
		t.Fatalf("SyncTasks failed: %v", err)
	}

	blocks := []model.RawBlock{
		{ChainNetworkID: netID, Height: 10, Hash: "0xh10", ParentHash: "0xh9"},
		{ChainNetworkID: netID, Height: 11, Hash: "0xh11", ParentHash: "0xh10"},
	}
	mkRec := func(h uint64, tx, idx string) model.DecodedRecord {
		return model.DecodedRecord{
			Kind: "erc20_transfer",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: netID, BlockHeight: h, TxHash: tx, EventIndex: idx,
				TokenAddress: "0xtok", FromAddress: "0xa", ToAddress: "0xb", Amount: big.NewInt(100),
				TransferType: model.TransferTypeToken,
			},
		}
	}
	commit := []model.TaskCommit{{
		TaskKey: "erc20_all", LastBlock: 11, LastHash: "0xh11",
		Records: []model.DecodedRecord{mkRec(10, "0xt1", "0"), mkRec(11, "0xt2", "0"), mkRec(11, "0xt3", "1")},
	}}

	// 重复写入应保持幂等不产生重复行。
	// Duplicate SaveIngestBatch calls must remain idempotent.
	if err := st.SaveIngestBatch(ctx, netID, blocks, commit); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIngestBatch(ctx, netID, blocks, commit); err != nil {
		t.Fatal(err)
	}

	page1, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 2})
	if err != nil || len(page1) != 2 || page1[0].Transfer.TxHash != "0xt3" || page1[1].Transfer.TxHash != "0xt2" {
		t.Fatalf("unexpected page1: %+v err=%v", page1, err)
	}
	page2, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{
		ChainNetworkID: netID, Limit: 2, HasCursor: true,
		CursorBlock: page1[1].Transfer.BlockHeight, CursorID: page1[1].ID,
	})
	if err != nil || len(page2) != 1 || page2[0].Transfer.TxHash != "0xt1" {
		t.Fatalf("unexpected page2: %+v err=%v", page2, err)
	}

	// 回滚区块 11 后，仅保留区块 10 与其对应事件，游标退回 10。
	// Rolling back block 11 leaves only block 10 and rewinds the cursor to 10.
	if err := st.RollbackNetworkFrom(ctx, netID, 11); err != nil {
		t.Fatal(err)
	}
	tipH, tipHash, ok, _ := st.GetNetworkCursor(ctx, netID)
	if !ok || tipH != 10 || tipHash != "0xh10" {
		t.Fatalf("unexpected cursor after rollback: ok=%v h=%d hash=%q", ok, tipH, tipHash)
	}
	after, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 10})
	if err != nil || len(after) != 1 || after[0].Transfer.TxHash != "0xt1" {
		t.Fatalf("unexpected rows after rollback: %+v err=%v", after, err)
	}

	// 验证待补全代币查询与元数据更新回填到转账查询结果。
	// Verify ListPendingTokens and UpdateTokenMeta enrich ListDecodedTransfers responses.
	pending, err := st.ListPendingTokens(ctx, netID, 10)
	if err != nil || len(pending) != 1 || pending[0] != "0xtok" {
		t.Fatalf("unexpected pending tokens: %+v err=%v", pending, err)
	}
	if err := st.UpdateTokenMeta(ctx, netID, model.TokenMeta{
		ContractAddress: "0xtok", Symbol: "USDC", Name: "USD Coin", Decimals: 6, TokenType: "ERC20",
	}); err != nil {
		t.Fatalf("UpdateTokenMeta failed: %v", err)
	}
	enriched, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 10})
	if err != nil || len(enriched) != 1 || enriched[0].Transfer.TokenSymbol != "USDC" || enriched[0].Transfer.TokenDecimals != 6 {
		t.Fatalf("expected enriched USDC metadata, got %+v err=%v", enriched, err)
	}
	pendingAfter, err := st.ListPendingTokens(ctx, netID, 10)
	if err != nil || len(pendingAfter) != 0 {
		t.Fatalf("expected no pending tokens after update, got %+v err=%v", pendingAfter, err)
	}

	// 历史不透明 ID 不足以判定其身份，不能屏蔽后续实时日志。
	// Legacy opaque IDs are not proof of identity and must not hide subsequent live logs.
	alcBackfill := []model.TaskCommit{{
		TaskKey: "bf_alchemy",
		Records: []model.DecodedRecord{{
			Kind: "alchemy_erc20",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: netID, BlockHeight: 10, TxHash: "0xrev", EventIndex: "alc:legacy:0",
				TokenAddress: "0xtok", FromAddress: "0xa", ToAddress: "0xb", Amount: big.NewInt(55),
				TransferType: model.TransferTypeToken,
			},
		}},
	}}
	inserted, err := st.SaveBackfillBatch(ctx, netID, blocks[:1], alcBackfill)
	if err != nil {
		t.Fatal(err)
	}
	if inserted != 1 {
		t.Fatalf("expected 1 inserted row from alcBackfill, got %d", inserted)
	}
	dupInserted, err := st.SaveBackfillBatch(ctx, netID, blocks[:1], alcBackfill)
	if err != nil {
		t.Fatal(err)
	}
	if dupInserted != 0 {
		t.Fatalf("expected 0 inserted rows on duplicate backfill, got %d", dupInserted)
	}
	liveAfter := []model.TaskCommit{{
		TaskKey: "erc20_all", LastBlock: 10, LastHash: "0xh10",
		Records: []model.DecodedRecord{{
			Kind: "erc20_transfer",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: netID, BlockHeight: 10, TxHash: "0xrev", EventIndex: "0",
				TokenAddress: "0xtok", FromAddress: "0xa", ToAddress: "0xb", Amount: big.NewInt(55),
				TransferType: model.TransferTypeToken,
			},
		}},
	}}
	if err := st.SaveIngestBatch(ctx, netID, blocks[:1], liveAfter); err != nil {
		t.Fatal(err)
	}
	allRows, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var revCount int
	for _, r := range allRows {
		if r.Transfer.TxHash == "0xrev" {
			revCount++
		}
	}
	if revCount != 2 {
		t.Fatalf("expected opaque and canonical rows for 0xrev across backfill->live, got %d", revCount)
	}

	// 验证命中监听地址时自动入队 webhook_delivery（跳过未订阅 transfer 的端点与重复交易）。
	// Verify watched_address hits auto-enqueue webhook deliveries while skipping unsubscribed endpoints and duplicates.
	if _, err := st.CreateWatchedAddress(ctx, netID, "0xWatchMe", "vip", true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateWebhookEndpoint(ctx, model.WebhookEndpoint{
		ChainNetworkID: netID, Name: "hook-transfer", URL: "https://example.com/hook", Events: []string{"transfer"}, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateWebhookEndpoint(ctx, model.WebhookEndpoint{
		ChainNetworkID: netID, Name: "hook-reorg-only", URL: "https://example.com/reorg", Events: []string{"reorg"}, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	hitBatch := []model.TaskCommit{{
		TaskKey: "erc20_all", LastBlock: 10, LastHash: "0xh10",
		Records: []model.DecodedRecord{{
			Kind: "erc20_transfer",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: netID, BlockHeight: 10, TxHash: "0xwatch_tx", EventIndex: "2",
				TokenAddress: "0xtok", FromAddress: "0xother", ToAddress: "0xwatchme", Amount: big.NewInt(99),
				TransferType: model.TransferTypeToken, DecoderName: "erc20_transfer", DecoderVersion: "v1",
			},
		}},
	}}
	if err := st.SaveIngestBatch(ctx, netID, blocks[:1], hitBatch); err != nil {
		t.Fatal(err)
	}
	// 再次写入同笔交易不得重复入队。
	// Re-ingesting the same transfer must not enqueue duplicate deliveries.
	if _, err := st.SaveBackfillBatch(ctx, netID, blocks[:1], hitBatch); err != nil {
		t.Fatal(err)
	}
	deliveries, err := st.ListWebhookDeliveries(ctx, netID, "pending", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(deliveries) != 1 || deliveries[0].EndpointName != "hook-transfer" || !strings.HasPrefix(deliveries[0].EventID, "1:0xwatch_tx:2:") {
		t.Fatalf("expected 1 webhook delivery for hook-transfer, got %+v", deliveries)
	}
	if err := st.RollbackNetworkFrom(ctx, netID, 10); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ListWebhookDeliveries(ctx, netID, "pending", 20); err != nil || len(got) != 0 {
		t.Fatalf("unsent orphan must not dispatch: %+v err=%v", got, err)
	}
	if err := st.RetryWebhookDelivery(ctx, netID, deliveries[0].ID); !errors.Is(err, coreerrors.ErrNotFound) {
		t.Fatalf("orphan retry: %v", err)
	}

	// 验证波场 TRC-20 代币占位标签与 EVM 区分（写入 token_type == "TRC20"）。
	// Verify TRON token placeholders are classified as TRC20 rather than ERC20.
	tronNetID, err := st.EnsureNetwork(ctx, model.NetworkIdentity{
		ChainType: model.ChainTypeTRON, Network: "tron-nile", NativeChainID: "0xcd8690dc",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIngestBatch(ctx, tronNetID, []model.RawBlock{{ChainNetworkID: tronNetID, ChainType: model.ChainTypeTRON, Height: 70, Hash: "h70"}}, []model.TaskCommit{{
		TaskKey: "nile_trc20_all", LastBlock: 70, LastHash: "h70",
		Records: []model.DecodedRecord{{
			Kind: "trc20_transfer",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: tronNetID, BlockHeight: 70, TxHash: "tron_tx1", EventIndex: "0",
				TokenAddress: "TXYZopYRdj2D9XRtbG411XZZ3kM5VkAeBf", FromAddress: "TFrom", ToAddress: "TTo",
				Amount: big.NewInt(1000000), TransferType: model.TransferTypeToken,
			},
		}},
	}}); err != nil {
		t.Fatal(err)
	}
	tronPending, err := st.ListPendingTokens(ctx, tronNetID, 10)
	if err != nil || len(tronPending) != 1 || tronPending[0] != "TXYZopYRdj2D9XRtbG411XZZ3kM5VkAeBf" {
		t.Fatalf("expected pending TRC20 token to be listed, got %v err=%v", tronPending, err)
	}
	if gotType := memoryTokenType(model.ChainTypeTRON, model.TransferTypeToken); gotType != "TRC20" {
		t.Fatalf("expected TRC20, got %q", gotType)
	}
	if gotType := memoryTokenType(model.ChainTypeSolana, model.TransferTypeToken); gotType != "SPL" {
		t.Fatalf("expected SPL, got %q", gotType)
	}
}
