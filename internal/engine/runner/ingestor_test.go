package runner

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/finality"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/mapper"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/planner"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

// fakeAdapter 为 Ingestor 单测提供可控最新高度。
// fakeAdapter supplies a controllable latest height for Ingestor unit tests.
type fakeAdapter struct{ latest uint64 }

// ChainType 返回固定链家族 evm。
// ChainType returns evm.
func (a *fakeAdapter) ChainType() model.ChainType { return model.ChainTypeEVM }

// Network 返回测试网络名称。
// Network returns the stub network name.
func (a *fakeAdapter) Network() string { return "ethereum-sepolia" }

// NetworkIdentity 返回测试网络身份。
// NetworkIdentity returns a stub network identity.
func (a *fakeAdapter) NetworkIdentity(context.Context) (model.NetworkIdentity, error) {
	return model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "ethereum-sepolia", NativeChainID: "11155111"}, nil
}

// LatestHeight 返回预设最新高度。
// LatestHeight returns the configured latest height.
func (a *fakeAdapter) LatestHeight(context.Context) (uint64, error) { return a.latest, nil }

// Close 为空操作。
// Close is a no-op.
func (a *fakeAdapter) Close() error { return nil }

// fakeScanner 记录 FetchEvents 调用次数与合并计划，用于断言单链仅拉 1 次 RPC。
// fakeScanner counts FetchEvents calls and captures the merged QueryPlan to assert single-fetch fan-out.
type fakeScanner struct {
	blocks     map[uint64]model.RawBlock
	events     []model.RawEvent
	eventCalls int
	lastPlan   model.QueryPlan
}

// FetchBlocks 返回指定高度区间内的模拟区块。
// FetchBlocks returns synthetic blocks over the given inclusive range.
func (s *fakeScanner) FetchBlocks(_ context.Context, from, to uint64) ([]model.RawBlock, error) {
	out := make([]model.RawBlock, 0, to-from+1)
	for h := from; h <= to; h++ {
		b, ok := s.blocks[h]
		if !ok {
			return nil, fmt.Errorf("missing block %d", h)
		}
		out = append(out, b)
	}
	return out, nil
}

// FetchEvents 记录调用次数并按合并计划高度区间返回模拟事件。
// FetchEvents counts calls and returns synthetic events matching the merged plan height bounds.
func (s *fakeScanner) FetchEvents(_ context.Context, plan model.QueryPlan) ([]model.RawEvent, error) {
	s.eventCalls++
	s.lastPlan = plan
	var out []model.RawEvent
	for _, ev := range s.events {
		if ev.BlockHeight >= plan.FromHeight && ev.BlockHeight <= plan.ToHeight {
			out = append(out, ev)
		}
	}
	return out, nil
}

// fakeIngestStore 是面向 Ingestor 单测的内存原子存储。
// fakeIngestStore is an in-memory atomic store for Ingestor unit tests.
type fakeIngestStore struct {
	blocks  map[uint64]model.RawBlock
	records map[string][]model.DecodedRecord
	cursors map[string]uint64
	hashes  map[string]string
}

// newFakeIngestStore 创建一个空的 fakeIngestStore。
// newFakeIngestStore creates an empty fakeIngestStore.
func newFakeIngestStore() *fakeIngestStore {
	return &fakeIngestStore{
		blocks:  make(map[uint64]model.RawBlock),
		records: make(map[string][]model.DecodedRecord),
		cursors: make(map[string]uint64),
		hashes:  make(map[string]string),
	}
}

// GetMountedCursor 返回测试中挂载任务的最低已有游标。
// GetMountedCursor returns the lowest existing cursor among mounted test tasks.
func (st *fakeIngestStore) GetMountedCursor(_ context.Context, _ uint64, keys []string) (height uint64, hash string, found bool, err error) {
	for _, key := range keys {
		if h, ok := st.cursors[key]; ok && (!found || h < height) {
			height, hash, found = h, st.hashes[key], true
		}
	}
	return height, hash, found, nil
}

// GetRawBlock 读取指定高度的区块副本。
// GetRawBlock returns a copy of the stored block at height h.
func (st *fakeIngestStore) GetRawBlock(_ context.Context, _ uint64, h uint64) (*model.RawBlock, error) {
	b, ok := st.blocks[h]
	if !ok {
		return nil, nil
	}
	cp := b
	return &cp, nil
}

// SaveIngestBatch 写入区块、各任务解码记录与游标。
// SaveIngestBatch stores blocks, per-task decoded records, and updated cursors.
func (st *fakeIngestStore) SaveIngestBatch(_ context.Context, _ uint64, blocks []model.RawBlock, commits []model.TaskCommit) error {
	for _, b := range blocks {
		st.blocks[b.Height] = b
	}
	for _, c := range commits {
		st.records[c.TaskKey] = append(st.records[c.TaskKey], c.Records...)
		st.cursors[c.TaskKey] = c.LastBlock
		st.hashes[c.TaskKey] = c.LastHash
	}
	return nil
}

// RollbackNetworkFrom 删除高度 >= fromHeight 的区块与解码记录并回退游标。
// RollbackNetworkFrom removes blocks and decoded records >= fromHeight and rewinds the cursor.
func (st *fakeIngestStore) RollbackNetworkFrom(_ context.Context, _ uint64, fromHeight uint64) error {
	for h := range st.blocks {
		if h >= fromHeight {
			delete(st.blocks, h)
		}
	}
	for key, recs := range st.records {
		kept := recs[:0]
		for _, r := range recs {
			if r.Transfer != nil && r.Transfer.BlockHeight < fromHeight {
				kept = append(kept, r)
			}
		}
		st.records[key] = kept
	}
	for key, h := range st.cursors {
		if h < fromHeight {
			continue
		}
		if prev, ok := st.blocks[fromHeight-1]; fromHeight != 0 && ok {
			st.cursors[key], st.hashes[key] = prev.Height, prev.Hash
		} else {
			delete(st.cursors, key)
			delete(st.hashes, key)
		}
	}
	return nil
}

// TestMountedCursorResume 验证仅修改挂载任务后可连续续扫，并按挂载任务重扫分叉区块。
// TestMountedCursorResume verifies consecutive batches and reorg replay after a task is unmounted.
func TestMountedCursorResume(t *testing.T) {
	ctx := context.Background()
	st := memory.NewIngestMemoryStore()
	sc := &fakeScanner{blocks: map[uint64]model.RawBlock{
		1: {Height: 1, Hash: "h1"}, 2: {Height: 2, Hash: "h2", ParentHash: "h1"},
		3: {Height: 3, Hash: "h3", ParentHash: "h2"},
	}}
	pl := planner.NewEVMPlanner()
	newRunner := func(keys ...string) *Ingestor {
		t.Helper()
		var tasks []TaskBinding
		for _, key := range keys {
			tasks = append(tasks, TaskBinding{TaskKey: key, Scope: scope.NewFullScope(), Decoder: decoder.NewERC20TransferDecoder()})
		}
		ing, err := NewIngestor(&fakeAdapter{latest: 4}, sc, sc, pl, pl, finality.NewEVMFinalityPolicy(
			finality.PolicyOptions{Confirmations: 1, MaxReorgDepth: 2}), st, tasks,
			IngestorOptions{ChainNetworkID: 1, StartBlock: 1, BatchSize: 1})
		if err != nil {
			t.Fatal(err)
		}
		return ing
	}
	syncAt := func(ing *Ingestor, height uint64) {
		t.Helper()
		n, err := ing.SyncOnce(ctx)
		if err != nil || n != 1 || sc.lastPlan.FromHeight != height {
			t.Fatalf("want batch at %d, got plan=%+v n=%d err=%v", height, sc.lastPlan, n, err)
		}
	}
	syncAt(newRunner("A", "B"), 1)
	ing := newRunner("A")
	syncAt(ing, 2)
	syncAt(ing, 3)
	sc.blocks[3] = model.RawBlock{Height: 3, Hash: "fork3", ParentHash: "h2"}
	syncAt(ing, 3)
	if h, hash, ok, err := st.GetMountedCursor(ctx, 1, []string{"A", "B"}); h != 1 || hash != "h1" || !ok || err != nil {
		t.Fatalf("re-mounted B should still be at height 1: %d, %q, %t, %v", h, hash, ok, err)
	}
	syncAt(newRunner("A", "B"), 2)
}

// TestIngestorFanOutAndReorgGuard 验证双任务一次拉取内存扇出以及超深 Reorg 安全阀熔断。
// TestIngestorFanOutAndReorgGuard verifies single-fetch two-task fan-out and ErrReorgTooDeep protection.
func TestIngestorFanOutAndReorgGuard(t *testing.T) {
	ctx := context.Background()
	usdc := common.HexToAddress("0xAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	dai := common.HexToAddress("0xBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB")
	alice := common.HexToAddress("0x1111111111111111111111111111111111111111")
	bob := common.HexToAddress("0x2222222222222222222222222222222222222222")
	amountData := common.LeftPadBytes(big.NewInt(500).Bytes(), 32)

	sc := &fakeScanner{
		blocks: map[uint64]model.RawBlock{
			1: {ChainNetworkID: 1, Height: 1, Hash: "0xa1", ParentHash: "0x00"},
			2: {ChainNetworkID: 1, Height: 2, Hash: "0xa2", ParentHash: "0xa1"},
			3: {ChainNetworkID: 1, Height: 3, Hash: "0xa3", ParentHash: "0xa2"},
		},
		events: []model.RawEvent{
			mapper.LogToRawEvent(1, types.Log{
				Address: usdc, Topics: []common.Hash{mapper.TransferEventTopic, common.BytesToHash(alice.Bytes()), common.BytesToHash(bob.Bytes())},
				Data: amountData, BlockNumber: 1, BlockHash: common.HexToHash("0xa1"), TxHash: common.HexToHash("0xt1"), Index: 0,
			}),
			mapper.LogToRawEvent(1, types.Log{
				Address: dai, Topics: []common.Hash{mapper.TransferEventTopic, common.BytesToHash(alice.Bytes()), common.BytesToHash(bob.Bytes())},
				Data: amountData, BlockNumber: 2, BlockHash: common.HexToHash("0xa2"), TxHash: common.HexToHash("0xt2"), Index: 0,
			}),
		},
	}

	adapter := &fakeAdapter{latest: 4} // confirmations=1 -> safeHead=3
	st := newFakeIngestStore()
	dec := decoder.NewERC20TransferDecoder()
	pl := planner.NewEVMPlanner()
	pol := finality.NewEVMFinalityPolicy(finality.PolicyOptions{Confirmations: 1, MaxReorgDepth: 2})

	ing, err := NewIngestor(adapter, sc, sc, pl, pl, pol, st, []TaskBinding{
		{TaskKey: "erc20_all", StartBlock: 1, Scope: scope.NewFullScope(), Decoder: dec},
		{TaskKey: "usdc_only", StartBlock: 1, Scope: scope.NewContractScope([]string{usdc.Hex()}), Decoder: dec},
	}, IngestorOptions{ChainNetworkID: 1, BatchSize: 10, StartBlock: 1})
	if err != nil {
		t.Fatalf("NewIngestor failed: %v", err)
	}

	n, err := ing.SyncOnce(ctx)
	if err != nil || n != 3 {
		t.Fatalf("expected 3 blocks ingested, got n=%d err=%v", n, err)
	}
	// 断言两个任务共享了唯一 1 次 EventScanner.FetchEvents 调用，且计划保留 Transfer topic 优化。
	// Assert both tasks shared exactly 1 FetchEvents call with FullScan=true and Transfer topic preserved.
	if sc.eventCalls != 1 || !sc.lastPlan.FullScan || len(sc.lastPlan.TopicsOrTypes) != 1 {
		t.Fatalf("expected single union fetch, got calls=%d plan=%+v", sc.eventCalls, sc.lastPlan)
	}
	if len(st.records["erc20_all"]) != 2 || len(st.records["usdc_only"]) != 1 {
		t.Fatalf("unexpected fan-out counts: all=%d usdc=%d", len(st.records["erc20_all"]), len(st.records["usdc_only"]))
	}
	if st.cursors["erc20_all"] != 3 || st.cursors["usdc_only"] != 3 {
		t.Fatalf("unexpected cursors: %+v", st.cursors)
	}

	// 模拟深度为 3（区块 1,2,3 全分叉）的 Reorg，超过 MaxReorgDepth=2 时必须熔断并保留原有数据。
	// Simulate depth-3 reorg exceeding MaxReorgDepth=2; rollback must be refused.
	sc.blocks[1] = model.RawBlock{ChainNetworkID: 1, Height: 1, Hash: "0xb1", ParentHash: "0x00"}
	sc.blocks[2] = model.RawBlock{ChainNetworkID: 1, Height: 2, Hash: "0xb2", ParentHash: "0xb1"}
	sc.blocks[3] = model.RawBlock{ChainNetworkID: 1, Height: 3, Hash: "0xb3", ParentHash: "0xb2"}
	if _, err := ing.SyncOnce(ctx); !errors.Is(err, coreerrors.ErrReorgTooDeep) {
		t.Fatalf("expected ErrReorgTooDeep, got %v", err)
	}
	if len(st.blocks) != 3 {
		t.Fatalf("expected local blocks untouched on ErrReorgTooDeep, got %d", len(st.blocks))
	}
}
