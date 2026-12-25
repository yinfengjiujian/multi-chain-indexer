package client

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// 编译期断言，确保 EVMClient 同时实现 ChainAdapter 与 FinalizedHeightProvider 接口。
// Compile-time checks ensuring EVMClient implements ChainAdapter and FinalizedHeightProvider.
var (
	_ ports.ChainAdapter            = (*EVMClient)(nil)
	_ ports.FinalizedHeightProvider = (*EVMClient)(nil)
)

// Options 配置 EVMClient 连接、网络标识、单次请求超时与退避重试策略。
// Options configures EVMClient network metadata, per-request timeout, and retry policy.
type Options struct {
	// 网络名称（如 ethereum-sepolia）。
	// Network key identifier.
	Network string
	// 可选链网络 ID（Dial 后若尚未 EnsureNetwork 可为 0，由 EVMScanner 回填）。
	// Optional surrogate network ID (stamped later by EVMScanner if 0).
	ChainNetworkID uint64
	// 单次 RPC 请求超时时间。
	// Per-request timeout duration.
	RPCTimeout time.Duration
	// 可重试 RPC 错误的退避策略配置。
	// Retry backoff policy config.
	Retry RetryConfig
}

// EVMClient 封装 go-ethereum 的 rpc.Client 与 ethclient.Client，提供超时、重试、批量拉头与身份校验能力。
// EVMClient wraps go-ethereum rpc.Client and ethclient.Client with timeouts, retries, batched header fetching, and identity checks.
type EVMClient struct {
	// 底层 JSON-RPC 客户端（用于 BatchCallContext 等原生批量调用）。
	// Low-level JSON-RPC client for batch calls.
	rpcClient *rpc.Client
	// go-ethereum 封装客户端（用于 ChainID / BlockNumber / FilterLogs）。
	// Typed go-ethereum client wrapper.
	ethClient *ethclient.Client
	// 连接与重试参数配置。
	// Client configuration options.
	opts Options
}

// Dial 连接到指定 EVM JSON-RPC 节点并构造 EVMClient。
// Dial connects to the specified EVM JSON-RPC endpoint and constructs an EVMClient.
func Dial(ctx context.Context, rawURL string, opts Options) (*EVMClient, error) {
	if opts.RPCTimeout <= 0 {
		opts.RPCTimeout = 15 * time.Second
	}
	if opts.Retry.BaseDelay <= 0 {
		opts.Retry = DefaultRetryConfig()
	}

	dialCtx, cancel := context.WithTimeout(ctx, opts.RPCTimeout)
	defer cancel()

	rc, err := rpc.DialContext(dialCtx, rawURL)
	if err != nil {
		// 错误中不回显完整 rawURL，防止 API Key 泄露到日志。
		// Omit rawURL from the error message to prevent leaking API keys into logs.
		return nil, fmt.Errorf("dial evm rpc (%s): %w", opts.Network, ClassifyRPCError(err))
	}
	return &EVMClient{
		rpcClient: rc,
		ethClient: ethclient.NewClient(rc),
		opts:      opts,
	}, nil
}

// ChainType 返回固定链家族 evm。
// ChainType returns evm.
func (c *EVMClient) ChainType() model.ChainType { return model.ChainTypeEVM }

// Network 返回配置的网络名称（如 ethereum-sepolia）。
// Network returns the configured network key (e.g., ethereum-sepolia).
func (c *EVMClient) Network() string { return c.opts.Network }

// NetworkIdentity 查询节点真实 chain_id 与创世块哈希，供启动防混库强校验使用。
// NetworkIdentity queries the node's chain ID and genesis hash for startup mismatch protection.
func (c *EVMClient) NetworkIdentity(ctx context.Context) (model.NetworkIdentity, error) {
	var chainID *big.Int
	var genesisHash string

	err := c.withTimeoutAndRetry(ctx, func(callCtx context.Context) error {
		id, err := c.ethClient.ChainID(callCtx)
		if err != nil {
			return err
		}
		chainID = id

		var hdr rpcBlockHeader
		if err := c.rpcClient.CallContext(callCtx, &hdr, "eth_getBlockByNumber", "0x0", false); err != nil {
			return err
		}
		genesisHash = strings.ToLower(hdr.Hash)
		return nil
	})
	if err != nil {
		return model.NetworkIdentity{}, err
	}
	return model.NetworkIdentity{
		ChainType:     model.ChainTypeEVM,
		Network:       c.opts.Network,
		NativeChainID: chainID.String(),
		GenesisHash:   genesisHash,
	}, nil
}

// LatestHeight 返回节点当前最新区块高度。
// LatestHeight returns the latest block height reported by the node.
func (c *EVMClient) LatestHeight(ctx context.Context) (uint64, error) {
	var num uint64
	err := c.withTimeoutAndRetry(ctx, func(callCtx context.Context) error {
		n, err := c.ethClient.BlockNumber(callCtx)
		if err == nil {
			num = n
		}
		return err
	})
	return num, err
}

// FinalizedHeight 查询链原生 finalized 区块标签高度。
// FinalizedHeight queries the chain's native finalized block height tag.
func (c *EVMClient) FinalizedHeight(ctx context.Context) (uint64, error) {
	var num uint64
	err := c.withTimeoutAndRetry(ctx, func(callCtx context.Context) error {
		var hdr rpcBlockHeader
		if err := c.rpcClient.CallContext(callCtx, &hdr, "eth_getBlockByNumber", "finalized", false); err != nil {
			return err
		}
		if hdr.Number == "" {
			return fmt.Errorf("finalized block header missing number")
		}
		decoded, err := hexutil.DecodeUint64(hdr.Number)
		if err != nil {
			return err
		}
		num = decoded
		return nil
	})
	return num, err
}

// rpcBlockHeader 仅反序列化区块摘要核心字段，避免部分 L2/兼容链的非标准字段导致解析失败。
// rpcBlockHeader decodes only core block summary fields to stay resilient across EVM-compatible chains.
type rpcBlockHeader struct {
	Number     string `json:"number"`
	Hash       string `json:"hash"`
	ParentHash string `json:"parentHash"`
	Timestamp  string `json:"timestamp"`
}

// BatchHeaders 使用 JSON-RPC Batch 一次性拉取 [fromHeight, toHeight] 闭区间的区块摘要。
// BatchHeaders fetches block summaries for the inclusive range [fromHeight, toHeight] via JSON-RPC batching.
func (c *EVMClient) BatchHeaders(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error) {
	if fromHeight > toHeight {
		return nil, fmt.Errorf("invalid header range: %d > %d", fromHeight, toHeight)
	}
	// 构造 JSON-RPC Batch 请求数组，把 N 次 eth_getBlockByNumber 合并成 1 次 HTTP 往返。
	// Build a JSON-RPC batch array combining N header calls into a single HTTP round-trip.
	count := int(toHeight - fromHeight + 1)
	headers := make([]*rpcBlockHeader, count)
	elems := make([]rpc.BatchElem, count)
	for i := range count {
		num := fromHeight + uint64(i)
		elems[i] = rpc.BatchElem{
			Method: "eth_getBlockByNumber",
			// 第二个参数 false 表示只拉区块头摘要、不拉完整交易体，大幅节省带宽。
			// Passing false fetches only the header summary instead of full transactions.
			Args:   []any{hexutil.EncodeUint64(num), false},
			Result: &headers[i],
		}
	}

	// 携带单次超时与退避重试发出批量请求，并逐条校验子响应没有报错或返回空块。
	// Send the batch call with timeout/retry and verify every element succeeded and is non-nil.
	err := c.withTimeoutAndRetry(ctx, func(callCtx context.Context) error {
		if err := c.rpcClient.BatchCallContext(callCtx, elems); err != nil {
			return err
		}
		for i, el := range elems {
			if el.Error != nil {
				return el.Error
			}
			if headers[i] == nil || headers[i].Hash == "" {
				return fmt.Errorf("%w: missing block header %d", errMissingBlock, fromHeight+uint64(i))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// 将链原生十六进制字段转换为平台统一 model.RawBlock，哈希统一小写。
	// Convert hex RPC header fields into platform-unified model.RawBlock values with lowercase hashes.
	blocks := make([]model.RawBlock, count)
	for i, h := range headers {
		ts, err := hexutil.DecodeUint64(h.Timestamp)
		if err != nil {
			return nil, fmt.Errorf("decode block %d timestamp: %w", fromHeight+uint64(i), err)
		}
		blocks[i] = model.RawBlock{
			ChainNetworkID: c.opts.ChainNetworkID,
			ChainType:      model.ChainTypeEVM,
			Height:         fromHeight + uint64(i),
			Hash:           strings.ToLower(h.Hash),
			ParentHash:     strings.ToLower(h.ParentHash),
			Timestamp:      ts,
			Finality:       model.FinalityConfirmed,
		}
	}
	return blocks, nil
}

// errMissingBlock 标记 RPC 批量响应中缺少区块体（可能遇到节点延迟）。
// errMissingBlock marks a missing header entry in a batch RPC response.
var errMissingBlock = fmt.Errorf("rpc returned nil block")

// FilterLogs 携带单次超时与退避重试执行 eth_getLogs 查询。
// FilterLogs executes eth_getLogs with per-request timeout and retry classification.
func (c *EVMClient) FilterLogs(ctx context.Context, query ethereum.FilterQuery) ([]types.Log, error) {
	var logs []types.Log
	err := c.withTimeoutAndRetry(ctx, func(callCtx context.Context) error {
		res, err := c.ethClient.FilterLogs(callCtx, query)
		if err == nil {
			logs = res
		}
		return err
	})
	return logs, err
}

// Close 关闭底层 RPC 连接。
// Close closes the underlying RPC client connection.
func (c *EVMClient) Close() error {
	c.ethClient.Close()
	c.rpcClient.Close()
	return nil
}

// withTimeoutAndRetry 为每次尝试设置独立超时并委托 DoWithRetry 处理可重试错误。
// withTimeoutAndRetry wraps each attempt with its own timeout and delegates retry logic to DoWithRetry.
func (c *EVMClient) withTimeoutAndRetry(ctx context.Context, fn func(context.Context) error) error {
	return DoWithRetry(ctx, c.opts.Retry, func(outerCtx context.Context) error {
		callCtx, cancel := context.WithTimeout(outerCtx, c.opts.RPCTimeout)
		defer cancel()
		return fn(callCtx)
	})
}
