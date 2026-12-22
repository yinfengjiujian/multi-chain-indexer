package scanner

import (
	"context"
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/mapper"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// fakeReader 模拟批量拉头以及对超过 maxSpan 区块范围返回 ErrRangeTooLarge 的 RPC 行为。
// fakeReader simulates batched header calls and returns ErrRangeTooLarge when log span exceeds maxSpan.
type fakeReader struct {
	headerChunks [][2]uint64
	maxSpan      uint64
	alwaysLarge  bool
}

// BatchHeaders 记录每次分批范围并生成对应模拟区块。
// BatchHeaders records chunk bounds and returns synthetic raw blocks.
func (f *fakeReader) BatchHeaders(_ context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	f.headerChunks = append(f.headerChunks, [2]uint64{fromHeight, toHeight})
	out := make([]model.RawBlock, 0, toHeight-fromHeight+1)
	for h := fromHeight; h <= toHeight; h++ {
		out = append(out, model.RawBlock{Height: h, ChainType: model.ChainTypeEVM})
	}
	return out, nil
}

// FilterLogs 在查询跨度超出 maxSpan 时返回 ErrRangeTooLarge 以触发二分拆批。
// FilterLogs returns ErrRangeTooLarge if the requested span exceeds maxSpan to exercise bisection.
func (f *fakeReader) FilterLogs(_ context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	from := q.FromBlock.Uint64()
	to := q.ToBlock.Uint64()
	if f.alwaysLarge || (f.maxSpan > 0 && to-from+1 > f.maxSpan) {
		return nil, coreerrors.ErrRangeTooLarge
	}
	out := make([]types.Log, 0, to-from+1)
	for h := from; h <= to; h++ {
		out = append(out, types.Log{
			Address:     common.HexToAddress("0x1111111111111111111111111111111111111111"),
			Topics:      []common.Hash{mapper.TransferEventTopic},
			BlockNumber: h,
			Index:       0,
		})
	}
	return out, nil
}

// TestEVMScannerBatchHeadersAndBisect 验证分批拉头切片与 ErrRangeTooLarge 递归二分拆批。
// TestEVMScannerBatchHeadersAndBisect verifies chunked header fetching and recursive bisection on ErrRangeTooLarge.
func TestEVMScannerBatchHeadersAndBisect(t *testing.T) {
	ctx := context.Background()
	fr := &fakeReader{maxSpan: 3}
	sc := NewEVMScanner(fr, Options{ChainNetworkID: 9, HeaderBatchSize: 4})

	blocks, err := sc.FetchBlocks(ctx, 1, 10)
	if err != nil || len(blocks) != 10 {
		t.Fatalf("expected 10 blocks, got len=%d err=%v", len(blocks), err)
	}
	if len(fr.headerChunks) != 3 || fr.headerChunks[0] != [2]uint64{1, 4} || fr.headerChunks[2] != [2]uint64{9, 10} {
		t.Fatalf("unexpected header chunks: %+v", fr.headerChunks)
	}

	events, err := sc.FetchEvents(ctx, model.QueryPlan{
		FromHeight: 1,
		ToHeight:   10,
		FullScan:   true,
	})
	if err != nil || len(events) != 10 {
		t.Fatalf("expected 10 bisected events, got len=%d err=%v", len(events), err)
	}
	if events[0].ChainNetworkID != 9 || events[0].BlockHeight != 1 || events[9].BlockHeight != 10 {
		t.Fatalf("unexpected event order/identity: first=%+v last=%+v", events[0], events[9])
	}

	// 单块仍然超限时应返回 ErrRangeTooLarge，避免无限递归。
	// Single-block overflow must stop recursing and return ErrRangeTooLarge.
	overflow := NewEVMScanner(&fakeReader{alwaysLarge: true}, Options{ChainNetworkID: 9})
	if _, err := overflow.FetchEvents(ctx, model.QueryPlan{FromHeight: 5, ToHeight: 5, FullScan: true}); !errors.Is(err, coreerrors.ErrRangeTooLarge) {
		t.Fatalf("expected ErrRangeTooLarge on single block overflow, got %v", err)
	}
}
