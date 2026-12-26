package blocktime

import (
	"context"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// fakeHeaderReader 模拟每块间隔 12 秒、创世时间 1000 的线性出块序列。
// fakeHeaderReader simulates blocks with timestamp = 1000 + height*12.
type fakeHeaderReader struct {
	calls int
}

// BatchHeaders 返回指定高度区间的模拟区块时间戳。
// BatchHeaders returns synthetic blocks for [fromHeight, toHeight].
func (f *fakeHeaderReader) BatchHeaders(_ context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	f.calls++
	out := make([]model.RawBlock, 0, toHeight-fromHeight+1)
	for h := fromHeight; h <= toHeight; h++ {
		out = append(out, model.RawBlock{Height: h, Timestamp: 1000 + h*12})
	}
	return out, nil
}

// TestResolveRangeBinarySearch 验证按时间戳二分换算起止区块高度的边界精度与调用次数。
// TestResolveRangeBinarySearch verifies timestamp-to-block binary search bounds and error handling.
func TestResolveRangeBinarySearch(t *testing.T) {
	ctx := context.Background()
	fr := &fakeHeaderReader{}
	// 高度 0 -> 1000, 高度 10 -> 1120, 高度 20 -> 1240, 高度 100 -> 2200
	fromH, toH, err := ResolveRange(ctx, fr, 100, 1115, 1245)
	if err != nil {
		t.Fatalf("ResolveRange failed: %v", err)
	}
	// >= 1115 的最小块是 10 (ts=1120)；<= 1245 的最大块是 20 (ts=1240)
	if fromH != 10 || toH != 20 {
		t.Fatalf("expected [10, 20], got [%d, %d]", fromH, toH)
	}
	if fr.calls > 20 {
		t.Fatalf("expected O(log N) calls, got %d", fr.calls)
	}

	// 起始时间晚于最新块应报错。
	// Start time past head must return an error.
	if _, _, err := ResolveRange(ctx, fr, 100, 99999, 0); err == nil {
		t.Fatal("expected error for start time after head")
	}
	// 终止时间早于创世块应报错。
	// End time before genesis must return an error.
	if _, _, err := ResolveRange(ctx, fr, 100, 0, 500); err == nil {
		t.Fatal("expected error for end time before genesis")
	}
}
