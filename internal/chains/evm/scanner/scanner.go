package scanner

import (
	"context"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/decoder"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/chains/evm/mapper"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 EVMScanner 实现 BlockScanner 与 EventScanner 接口。
// Compile-time checks ensuring EVMScanner satisfies BlockScanner and EventScanner.
var (
	_ ports.BlockScanner = (*EVMScanner)(nil)
	_ ports.EventScanner = (*EVMScanner)(nil)
)

// rpcReader 抽象扫描器依赖的最小 EVM 读取能力，方便单测注入假实现模拟超限拆批。
// rpcReader abstracts the minimal EVM client calls needed by EVMScanner for easy unit testing.
type rpcReader interface {
	BatchHeaders(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error)
	FilterLogs(ctx context.Context, query ethereum.FilterQuery) ([]types.Log, error)
}

// nativeTxReader 是可选能力接口：仅当合并计划包含 TopicNativeTransfer 时才拉取完整区块交易。
// nativeTxReader is an optional interface invoked only when the merged plan requests TopicNativeTransfer.
type nativeTxReader interface {
	BatchNativeTxEvents(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawEvent, error)
}

// Options 配置 EVM 扫描器的网络 ID 与单次批量拉头上限。
// Options configures the network identifier and header batch chunk size for EVMScanner.
type Options struct {
	// 所属链网络 ID（用于给原始区块与事件统一盖章）。
	// Owning chain network ID stamped onto raw blocks and events.
	ChainNetworkID uint64
	// 单次批量拉取区块头/完整区块的分片上限。
	// Max blocks fetched per batch chunk.
	HeaderBatchSize uint64
}

// EVMScanner 实现按批量拉头与遇超限自动二分拆批的 EVM 原始数据采集器。
// EVMScanner fetches EVM raw blocks in batches and recursively bisects log queries on ErrRangeTooLarge.
type EVMScanner struct {
	// 底层最小 RPC 读取接口（方便单测注入假实现）。
	// Minimal RPC reader interface for easy testing.
	reader rpcReader
	// 扫描器参数配置。
	// Scanner options.
	opts Options
}

// NewEVMScanner 创建 EVMScanner 实例。
// NewEVMScanner creates a new EVMScanner instance.
func NewEVMScanner(reader rpcReader, opts Options) *EVMScanner {
	if opts.HeaderBatchSize == 0 {
		opts.HeaderBatchSize = 25
	}
	return &EVMScanner{reader: reader, opts: opts}
}

// FetchBlocks 按 HeaderBatchSize 切片调用批量拉头，获取 [fromHeight, toHeight] 闭区间区块摘要。
// FetchBlocks fetches raw blocks over [fromHeight, toHeight] in chunks of HeaderBatchSize.
func (s *EVMScanner) FetchBlocks(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	if fromHeight > toHeight {
		return nil, fmt.Errorf("invalid block range: %d > %d", fromHeight, toHeight)
	}
	total := int(toHeight - fromHeight + 1)
	out := make([]model.RawBlock, 0, total)

	for start := fromHeight; start <= toHeight; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := start + s.opts.HeaderBatchSize - 1
		if end > toHeight {
			end = toHeight
		}
		batch, err := s.reader.BatchHeaders(ctx, start, end)
		if err != nil {
			return nil, fmt.Errorf("batch headers [%d,%d]: %w", start, end, err)
		}
		out = append(out, batch...)
		start = end + 1
	}
	return out, nil
}

// FetchEvents 根据合并后的 QueryPlan 执行 eth_getLogs，并在遇到 ErrRangeTooLarge 时自动二分拆批。
// FetchEvents fetches raw events for a QueryPlan, automatically bisecting the range on ErrRangeTooLarge.
func (s *EVMScanner) FetchEvents(ctx context.Context, plan model.QueryPlan) ([]model.RawEvent, error) {
	if plan.FromHeight > plan.ToHeight {
		return nil, fmt.Errorf("invalid event range: %d > %d", plan.FromHeight, plan.ToHeight)
	}

	var addrs []common.Address
	if !plan.FullScan && len(plan.Contracts) > 0 {
		addrs = make([]common.Address, 0, len(plan.Contracts))
		for _, raw := range plan.Contracts {
			if !common.IsHexAddress(raw) {
				return nil, fmt.Errorf("invalid contract address %q", raw)
			}
			addrs = append(addrs, common.HexToAddress(raw))
		}
	}

	var (
		logTopics  []string
		wantNative bool
	)
	for _, raw := range plan.TopicsOrTypes {
		if raw == decoder.TopicNativeTransfer {
			wantNative = true
			continue
		}
		logTopics = append(logTopics, raw)
	}

	var events []model.RawEvent
	// 若计划请求原生 ETH 转账且底层 reader 支持，则按 HeaderBatchSize 分片拉取完整交易。
	// Fetch native ETH transfers in HeaderBatchSize chunks only when explicitly requested by the plan.
	if wantNative {
		nr, ok := s.reader.(nativeTxReader)
		if !ok {
			return nil, fmt.Errorf("native transfer scanning not supported by configured reader")
		}
		for start := plan.FromHeight; start <= plan.ToHeight; {
			end := start + s.opts.HeaderBatchSize - 1
			if end > plan.ToHeight {
				end = plan.ToHeight
			}
			chunk, err := nr.BatchNativeTxEvents(ctx, start, end)
			if err != nil {
				return nil, fmt.Errorf("batch native txs [%d,%d]: %w", start, end, err)
			}
			// 统一以 Scanner 绑定的 ChainNetworkID 回填，避免 Dial 阶段尚未获知 netID 导致其为 0。
			// Stamp Scanner's ChainNetworkID onto native events in case the client was dialed before EnsureNetwork.
			for i := range chunk {
				chunk[i].ChainNetworkID = s.opts.ChainNetworkID
			}
			events = append(events, chunk...)
			start = end + 1
		}
	}

	// 仅在计划需要日志事件（无 topic 限制，或存在非原生日志 topic）时才调用 FilterLogs。
	// Call FilterLogs only when log events are actually needed by the merged plan.
	wantLogs := len(plan.TopicsOrTypes) == 0 || len(logTopics) > 0
	if !wantLogs {
		return events, nil
	}

	var topics [][]common.Hash
	if len(logTopics) > 0 {
		topic0 := make([]common.Hash, 0, len(logTopics))
		for _, raw := range logTopics {
			topic0 = append(topic0, common.HexToHash(raw))
		}
		topics = [][]common.Hash{topic0}
	}

	logs, err := s.filterLogsBisect(ctx, plan.FromHeight, plan.ToHeight, addrs, topics)
	if err != nil {
		return nil, err
	}

	for _, l := range logs {
		events = append(events, mapper.LogToRawEvent(s.opts.ChainNetworkID, l))
	}
	return events, nil
}

// filterLogsBisect 递归二分拆分超出 RPC 限制的区块范围；若单块仍超限则返回原始错误待人工干预。
// filterLogsBisect recursively splits block ranges rejected with ErrRangeTooLarge; single-block overflow returns an error.
func (s *EVMScanner) filterLogsBisect(
	ctx context.Context,
	fromHeight, toHeight uint64,
	addrs []common.Address,
	topics [][]common.Hash,
) ([]types.Log, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	query := ethereum.FilterQuery{
		FromBlock: new(big.Int).SetUint64(fromHeight),
		ToBlock:   new(big.Int).SetUint64(toHeight),
		Addresses: addrs,
		Topics:    topics,
	}
	logs, err := s.reader.FilterLogs(ctx, query)
	if err == nil {
		return logs, nil
	}
	// 如果不是范围超限错误，或已经拆成单个区块仍然超限，则停止递归直接报错。
	// Stop recursing on non-range errors or single-block overflow to avoid infinite recursion.
	if !errors.Is(err, coreerrors.ErrRangeTooLarge) || fromHeight == toHeight {
		return nil, fmt.Errorf("filter logs [%d,%d]: %w", fromHeight, toHeight, err)
	}

	// 将 [fromHeight, toHeight] 从中点二分拆成左右两半分别递归查询，最后合并结果。
	// Bisect [fromHeight, toHeight] at mid, query both halves recursively, and concatenate results.
	mid := fromHeight + (toHeight-fromHeight)/2
	left, err := s.filterLogsBisect(ctx, fromHeight, mid, addrs, topics)
	if err != nil {
		return nil, err
	}
	right, err := s.filterLogsBisect(ctx, mid+1, toHeight, addrs, topics)
	if err != nil {
		return nil, err
	}
	return append(left, right...), nil
}
