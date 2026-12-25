package scanner

import (
	"context"
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/decoder"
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

// fakeNativeReader 在 fakeReader 基础上实现可选 nativeTxReader 接口，记录原生与日志调用次数。
// fakeNativeReader extends fakeReader with nativeTxReader to track native vs. log RPC invocations.
type fakeNativeReader struct {
	fakeReader
	nativeCalls [][2]uint64
	logCalls    int
}

// FilterLogs 统计 FilterLogs 被调用次数后委托给嵌入的 fakeReader。
// FilterLogs counts log queries and delegates to the embedded fakeReader.
func (f *fakeNativeReader) FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	f.logCalls++
	return f.fakeReader.FilterLogs(ctx, q)
}

// BatchNativeTxEvents 记录原生区块查询分片并返回一个模拟原生转账事件。
// BatchNativeTxEvents records native chunk bounds and emits one synthetic native event per chunk.
func (f *fakeNativeReader) BatchNativeTxEvents(_ context.Context, fromHeight, toHeight uint64) ([]model.RawEvent, error) {
	f.nativeCalls = append(f.nativeCalls, [2]uint64{fromHeight, toHeight})
	return []model.RawEvent{{
		// 故意留空 ChainNetworkID=0，验证 EVMScanner 会正确回填 s.opts.ChainNetworkID。
		// Deliberately leave ChainNetworkID=0 to verify EVMScanner stamps s.opts.ChainNetworkID.
		ChainNetworkID: 0,
		ChainType:      model.ChainTypeEVM,
		BlockHeight:    fromHeight,
		TxHash:         "0xnative",
		EventIndex:     "tx",
		TopicOrType:    decoder.TopicNativeTransfer,
	}}, nil
}

// TestEVMScannerNativeOnDemand 验证原生 ETH 采集仅在计划包含 TopicNativeTransfer 时按需触发。
// TestEVMScannerNativeOnDemand verifies native block fetching runs only when TopicNativeTransfer is requested.
func TestEVMScannerNativeOnDemand(t *testing.T) {
	ctx := context.Background()

	// 1) 仅原生计划：应跳过 FilterLogs，只调用 BatchNativeTxEvents。
	// 1) Native-only plan must skip FilterLogs and only invoke BatchNativeTxEvents.
	nr := &fakeNativeReader{}
	sc := NewEVMScanner(nr, Options{ChainNetworkID: 9, HeaderBatchSize: 3})
	events, err := sc.FetchEvents(ctx, model.QueryPlan{
		FromHeight:    10,
		ToHeight:      14,
		FullScan:      true,
		TopicsOrTypes: []string{decoder.TopicNativeTransfer},
	})
	if err != nil {
		t.Fatalf("native-only FetchEvents failed: %v", err)
	}
	if nr.logCalls != 0 || len(nr.nativeCalls) != 2 || len(events) != 2 {
		t.Fatalf("unexpected native-only calls: logCalls=%d nativeCalls=%+v events=%d", nr.logCalls, nr.nativeCalls, len(events))
	}
	if events[0].ChainNetworkID != 9 || events[1].ChainNetworkID != 9 {
		t.Fatalf("expected Scanner to stamp ChainNetworkID=9 onto native events, got %+v", events)
	}

	// 2) 原生 + ERC-20 混合计划：应同时调用 BatchNativeTxEvents 与 FilterLogs。
	// 2) Mixed native + ERC-20 plan must invoke both native and log scanners.
	nrMixed := &fakeNativeReader{}
	scMixed := NewEVMScanner(nrMixed, Options{ChainNetworkID: 9, HeaderBatchSize: 10})
	eventsMixed, err := scMixed.FetchEvents(ctx, model.QueryPlan{
		FromHeight:    10,
		ToHeight:      11,
		FullScan:      true,
		TopicsOrTypes: []string{decoder.TopicNativeTransfer, mapper.TransferEventTopic.Hex()},
	})
	if err != nil {
		t.Fatalf("mixed FetchEvents failed: %v", err)
	}
	if nrMixed.logCalls != 1 || len(nrMixed.nativeCalls) != 1 || len(eventsMixed) != 3 {
		t.Fatalf("unexpected mixed calls: logCalls=%d nativeCalls=%+v events=%d", nrMixed.logCalls, nrMixed.nativeCalls, len(eventsMixed))
	}

	// 3) 仅日志计划：绝不触发 BatchNativeTxEvents。
	// 3) Log-only plan must never invoke BatchNativeTxEvents.
	nrLogOnly := &fakeNativeReader{}
	scLogOnly := NewEVMScanner(nrLogOnly, Options{ChainNetworkID: 9, HeaderBatchSize: 10})
	if _, err := scLogOnly.FetchEvents(ctx, model.QueryPlan{
		FromHeight:    10,
		ToHeight:      11,
		FullScan:      true,
		TopicsOrTypes: []string{mapper.TransferEventTopic.Hex()},
	}); err != nil {
		t.Fatalf("log-only FetchEvents failed: %v", err)
	}
	if len(nrLogOnly.nativeCalls) != 0 || nrLogOnly.logCalls != 1 {
		t.Fatalf("expected zero native calls for log-only plan: nativeCalls=%+v logCalls=%d", nrLogOnly.nativeCalls, nrLogOnly.logCalls)
	}

	// 4) 底层 reader 不支持 nativeTxReader 时必须显式报错。
	// 4) Return an explicit error when the reader does not implement nativeTxReader.
	unsupported := NewEVMScanner(&fakeReader{}, Options{ChainNetworkID: 9})
	if _, err := unsupported.FetchEvents(ctx, model.QueryPlan{
		FromHeight:    10,
		ToHeight:      10,
		FullScan:      true,
		TopicsOrTypes: []string{decoder.TopicNativeTransfer},
	}); err == nil {
		t.Fatalf("expected error for unsupported native reader")
	}
}
