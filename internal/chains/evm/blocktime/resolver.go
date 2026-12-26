package blocktime

import (
	"context"
	"fmt"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// HeaderTimeReader 抽象按区块高度读取单块时间戳的最小能力，方便复用 EVMClient 或单测假实现。
// HeaderTimeReader abstracts fetching a single block header summary for timestamp binary search.
type HeaderTimeReader interface {
	BatchHeaders(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error)
}

// ResolveRange 将可选的起止时间戳（Unix 秒）二分换算为闭区间区块高度 [fromHeight, toHeight]。
// ResolveRange binary-searches block heights covering the inclusive Unix-second window [fromUnix, toUnix].
func ResolveRange(ctx context.Context, reader HeaderTimeReader, head uint64, fromUnix, toUnix int64) (uint64, uint64, error) {
	if reader == nil {
		return 0, 0, fmt.Errorf("header reader must not be nil")
	}
	if toUnix > 0 && fromUnix > toUnix {
		return 0, 0, fmt.Errorf("invalid time range: start %d > end %d", fromUnix, toUnix)
	}
	fromHeight := uint64(0)
	if fromUnix > 0 {
		h, err := ResolveHeightAtOrAfter(ctx, reader, head, uint64(fromUnix))
		if err != nil {
			return 0, 0, err
		}
		fromHeight = h
	}
	toHeight := head
	if toUnix > 0 {
		h, err := ResolveHeightAtOrBefore(ctx, reader, head, uint64(toUnix))
		if err != nil {
			return 0, 0, err
		}
		toHeight = h
	}
	if fromHeight > toHeight {
		return 0, 0, fmt.Errorf("no blocks found within time range [%d, %d]", fromUnix, toUnix)
	}
	return fromHeight, toHeight, nil
}

// ResolveHeightAtOrAfter 二分查找时间戳 >= targetUnix 的最小区块高度（约 log2(head) 次查询）。
// ResolveHeightAtOrAfter finds the smallest block height whose timestamp is >= targetUnix.
func ResolveHeightAtOrAfter(ctx context.Context, reader HeaderTimeReader, head, targetUnix uint64) (uint64, error) {
	lo, hi := uint64(0), head
	// 若最新块仍早于目标时间，则直接返回错误避免空扫。
	// Fail fast when even the tip block precedes targetUnix.
	tipTS, err := fetchTimestamp(ctx, reader, head)
	if err != nil {
		return 0, err
	}
	if tipTS < targetUnix {
		return 0, fmt.Errorf("target start time %d is after head block %d timestamp %d", targetUnix, head, tipTS)
	}
	for lo < hi {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		mid := lo + (hi-lo)/2
		ts, err := fetchTimestamp(ctx, reader, mid)
		if err != nil {
			return 0, err
		}
		if ts < targetUnix {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, nil
}

// ResolveHeightAtOrBefore 二分查找时间戳 <= targetUnix 的最大区块高度。
// ResolveHeightAtOrBefore finds the largest block height whose timestamp is <= targetUnix.
func ResolveHeightAtOrBefore(ctx context.Context, reader HeaderTimeReader, head, targetUnix uint64) (uint64, error) {
	lo, hi := uint64(0), head
	genesisTS, err := fetchTimestamp(ctx, reader, 0)
	if err != nil {
		return 0, err
	}
	if genesisTS > targetUnix {
		return 0, fmt.Errorf("target end time %d is before genesis timestamp %d", targetUnix, genesisTS)
	}
	for lo < hi {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		mid := lo + (hi-lo+1)/2
		ts, err := fetchTimestamp(ctx, reader, mid)
		if err != nil {
			return 0, err
		}
		if ts <= targetUnix {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo, nil
}

// fetchTimestamp 查询单个区块的时间戳（Unix 秒）。
// fetchTimestamp fetches the Unix timestamp of a single block height.
func fetchTimestamp(ctx context.Context, reader HeaderTimeReader, height uint64) (uint64, error) {
	blocks, err := reader.BatchHeaders(ctx, height, height)
	if err != nil {
		return 0, fmt.Errorf("fetch header %d timestamp: %w", height, err)
	}
	if len(blocks) == 0 {
		return 0, fmt.Errorf("missing header at height %d", height)
	}
	return blocks[0].Timestamp, nil
}
