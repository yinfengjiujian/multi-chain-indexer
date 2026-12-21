package runner

import (
	"context"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// fakeChain 是用于单测的假链实现，支持模拟正常出块与分叉重组。
// fakeChain is a fake chain client for unit tests supporting normal block production and reorgs.
type fakeChain struct {
	blocks    map[uint64]model.Block
	transfers []model.TransferEvent
	latest    uint64
}

// ChainID 返回固定的 Sepolia 测试网链 ID（11155111）。
// ChainID returns the fixed Sepolia testnet chain ID (11155111).
func (f *fakeChain) ChainID(context.Context) (*big.Int, error) { return big.NewInt(11155111), nil }

// LatestBlockNumber 返回模拟链当前的最新区块高度。
// LatestBlockNumber returns the fake chain's current latest block height.
func (f *fakeChain) LatestBlockNumber(context.Context) (uint64, error) {
	return f.latest, nil
}

// BlockByNumber 返回指定高度的模拟区块副本；不存在时返回错误。
// BlockByNumber returns a copy of the fake block at the given height, or an error if missing.
func (f *fakeChain) BlockByNumber(_ context.Context, number uint64) (*model.Block, error) {
	b, ok := f.blocks[number]
	if !ok {
		return nil, fmt.Errorf("block %d not found", number)
	}
	cp := b
	return &cp, nil
}

// FetchTransfers 返回落在 [fromBlock, toBlock] 区间内的模拟转账事件。
// FetchTransfers returns fake transfer events whose block number falls within [fromBlock, toBlock].
func (f *fakeChain) FetchTransfers(_ context.Context, fromBlock, toBlock uint64, _ []string) ([]model.TransferEvent, error) {
	var out []model.TransferEvent
	for _, ev := range f.transfers {
		if ev.BlockNumber >= fromBlock && ev.BlockNumber <= toBlock {
			out = append(out, ev)
		}
	}
	return out, nil
}

// TestIndexerBackfillConfirmationsAndReorg 验证历史回填、确认数缓冲以及 Reorg 回滚重扫逻辑。
// TestIndexerBackfillConfirmationsAndReorg verifies backfill, confirmation buffering, and reorg rollback/re-indexing.
func TestIndexerBackfillConfirmationsAndReorg(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewMemoryStore()

	// 规范链 A：区块 1..6（confirmations=1 -> safeHead=5）
	// Canonical chain A: blocks 1..6 (confirmations=1 -> safeHead=5)
	fc := &fakeChain{
		latest: 6,
		blocks: map[uint64]model.Block{
			1: {Number: 1, Hash: "0xa1", ParentHash: "0x00", Timestamp: 100},
			2: {Number: 2, Hash: "0xa2", ParentHash: "0xa1", Timestamp: 112},
			3: {Number: 3, Hash: "0xa3", ParentHash: "0xa2", Timestamp: 124},
			4: {Number: 4, Hash: "0xa4", ParentHash: "0xa3", Timestamp: 136},
			5: {Number: 5, Hash: "0xa5", ParentHash: "0xa4", Timestamp: 148},
			6: {Number: 6, Hash: "0xa6", ParentHash: "0xa5", Timestamp: 160},
		},
		transfers: []model.TransferEvent{
			{BlockNumber: 2, BlockHash: "0xa2", TxHash: "0xt2", LogIndex: 0, Token: "0xtok", From: "0x1", To: "0x2", Amount: big.NewInt(100), AmountRaw: "100"},
			{BlockNumber: 4, BlockHash: "0xa4", TxHash: "0xt4", LogIndex: 0, Token: "0xtok", From: "0x2", To: "0x3", Amount: big.NewInt(50), AmountRaw: "50"},
			{BlockNumber: 5, BlockHash: "0xa5", TxHash: "0xt5", LogIndex: 0, Token: "0xtok", From: "0x3", To: "0x4", Amount: big.NewInt(25), AmountRaw: "25"},
		},
	}

	idx := New(fc, mem, Options{
		CursorName:    "test",
		StartBlock:    1,
		Confirmations: 1,
		BatchSize:     3,
		PollInterval:  10 * time.Millisecond,
	})

	// 第一批：区块 1..3
	// First batch: blocks 1..3
	n, err := idx.SyncOnce(ctx)
	if err != nil || n != 3 {
		t.Fatalf("expected 3 blocks synced, got n=%d err=%v", n, err)
	}
	// 第二批：区块 4..5（区块 6 因 confirmations=1 暂不索引）
	// Second batch: blocks 4..5 (block 6 held back by confirmations=1)
	n, err = idx.SyncOnce(ctx)
	if err != nil || n != 2 {
		t.Fatalf("expected 2 blocks synced, got n=%d err=%v", n, err)
	}
	cur, err := mem.GetCursor(ctx, "test")
	if err != nil || cur == nil || cur.LastBlock != 5 || cur.LastHash != "0xa5" {
		t.Fatalf("unexpected cursor: %+v err=%v", cur, err)
	}
	// 相同高度下第三次调用应为空操作
	// Third call at same height is a no-op
	n, err = idx.SyncOnce(ctx)
	if err != nil || n != 0 {
		t.Fatalf("expected no-op sync, got n=%d err=%v", n, err)
	}

	// 模拟从区块 4 开始的 Reorg（区块 1..3 保持不变，4..6 被分支 B 替换）
	// Simulate reorg starting at block 4 (blocks 1..3 stay identical, 4..6 replaced with branch B)
	fc.blocks[4] = model.Block{Number: 4, Hash: "0xb4", ParentHash: "0xa3", Timestamp: 137}
	fc.blocks[5] = model.Block{Number: 5, Hash: "0xb5", ParentHash: "0xb4", Timestamp: 149}
	fc.blocks[6] = model.Block{Number: 6, Hash: "0xb6", ParentHash: "0xb5", Timestamp: 161}
	fc.blocks[7] = model.Block{Number: 7, Hash: "0xb7", ParentHash: "0xb6", Timestamp: 173}
	fc.latest = 7
	fc.transfers = []model.TransferEvent{
		{BlockNumber: 2, BlockHash: "0xa2", TxHash: "0xt2", LogIndex: 0, Token: "0xtok", From: "0x1", To: "0x2", Amount: big.NewInt(100), AmountRaw: "100"},
		{BlockNumber: 4, BlockHash: "0xb4", TxHash: "0xt4b", LogIndex: 0, Token: "0xtok", From: "0x9", To: "0x8", Amount: big.NewInt(999), AmountRaw: "999"},
	}

	// SyncOnce 检测到 Reorg 后回滚到区块 3，并立即重扫分支 B（4..6）
	// SyncOnce detects reorg, rolls back to block 3, and immediately re-indexes branch B (4..6)
	n, err = idx.SyncOnce(ctx)
	if err != nil || n != 3 {
		t.Fatalf("expected 3 re-indexed blocks (4..6), got n=%d err=%v", n, err)
	}

	cur, err = mem.GetCursor(ctx, "test")
	if err != nil || cur == nil || cur.LastBlock != 6 || cur.LastHash != "0xb6" || cur.ReorgEvents != 1 {
		t.Fatalf("unexpected cursor after reorg: %+v err=%v", cur, err)
	}

	events, err := mem.ListTransfers(ctx, model.TransferFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("expected exactly 2 canonical transfers after reorg, got %d: %+v", len(events), events)
	}
	if events[0].TxHash != "0xt4b" || events[1].TxHash != "0xt2" {
		t.Fatalf("unexpected transfers after reorg: %+v", events)
	}
}
