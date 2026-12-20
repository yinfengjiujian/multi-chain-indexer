package chain

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/yinfengjiujian/eth-event-indexer/internal/domain"
)

// TransferEventTopic 是 keccak256("Transfer(address,address,uint256)")。
// TransferEventTopic is keccak256("Transfer(address,address,uint256)").
var TransferEventTopic = common.HexToHash("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef")

// EthClient 封装 go-ethereum ethclient 实现 domain.ChainClient。
// EthClient wraps go-ethereum's ethclient to implement domain.ChainClient.
type EthClient struct {
	client *ethclient.Client
}

// Dial 建立到以太坊 JSON-RPC 节点的连接。
// Dial establishes a connection to an Ethereum JSON-RPC endpoint.
func Dial(ctx context.Context, rpcURL string) (*EthClient, error) {
	c, err := ethclient.DialContext(ctx, rpcURL)
	if err != nil {
		return nil, fmt.Errorf("dial rpc %s: %w", rpcURL, err)
	}
	return &EthClient{client: c}, nil
}

// ChainID 查询所连接以太坊网络的链 ID。
// ChainID returns the chain ID of the connected Ethereum network.
func (e *EthClient) ChainID(ctx context.Context) (*big.Int, error) {
	return e.client.ChainID(ctx)
}

// LatestBlockNumber 获取链上当前最新区块高度。
// LatestBlockNumber returns the latest block number on the chain.
func (e *EthClient) LatestBlockNumber(ctx context.Context) (uint64, error) {
	return e.client.BlockNumber(ctx)
}

// BlockByNumber 按高度拉取规范链区块头并转换为 domain.Block。
// BlockByNumber fetches the canonical block header at the given height and converts it to domain.Block.
func (e *EthClient) BlockByNumber(ctx context.Context, number uint64) (*domain.Block, error) {
	header, err := e.client.HeaderByNumber(ctx, new(big.Int).SetUint64(number))
	if err != nil {
		return nil, err
	}
	return &domain.Block{
		Number:     header.Number.Uint64(),
		Hash:       strings.ToLower(header.Hash().Hex()),
		ParentHash: strings.ToLower(header.ParentHash.Hex()),
		Timestamp:  header.Time,
	}, nil
}

// FetchTransfers 查询指定区块区间和可选合约列表内的 ERC-20 Transfer 事件。
// FetchTransfers queries ERC-20 Transfer events within the given block range and optional contract address list.
func (e *EthClient) FetchTransfers(ctx context.Context, fromBlock, toBlock uint64, contracts []string) ([]domain.TransferEvent, error) {
	query := ethereum.FilterQuery{
		FromBlock: new(big.Int).SetUint64(fromBlock),
		ToBlock:   new(big.Int).SetUint64(toBlock),
		Topics:    [][]common.Hash{{TransferEventTopic}},
	}
	if len(contracts) > 0 {
		addrs := make([]common.Address, 0, len(contracts))
		for _, hexAddr := range contracts {
			if !common.IsHexAddress(hexAddr) {
				return nil, fmt.Errorf("invalid contract address %q", hexAddr)
			}
			addrs = append(addrs, common.HexToAddress(hexAddr))
		}
		query.Addresses = addrs
	}

	logs, err := e.client.FilterLogs(ctx, query)
	if err != nil {
		return nil, err
	}

	events := make([]domain.TransferEvent, 0, len(logs))
	for _, l := range logs {
		ev, ok := DecodeERC20TransferLog(l)
		if !ok {
			continue
		}
		events = append(events, ev)
	}
	return events, nil
}

// DecodeERC20TransferLog 解码标准 ERC-20 Transfer 日志；跳过 ERC-721（4 个 topic）或已回滚日志。
// DecodeERC20TransferLog decodes a standard ERC-20 Transfer log, skipping ERC-721 (4 topics) and removed logs.
func DecodeERC20TransferLog(l types.Log) (domain.TransferEvent, bool) {
	if l.Removed {
		return domain.TransferEvent{}, false
	}
	// 标准 ERC-20 Transfer 有 3 个 topic: [signature, from, to]，data 为 32 字节 uint256 金额
	// A standard ERC-20 Transfer has 3 topics [signature, from, to] and a 32-byte uint256 amount in data.
	if len(l.Topics) != 3 || l.Topics[0] != TransferEventTopic || len(l.Data) < 32 {
		return domain.TransferEvent{}, false
	}
	amount := new(big.Int).SetBytes(l.Data[:32])
	return domain.TransferEvent{
		BlockNumber: l.BlockNumber,
		BlockHash:   strings.ToLower(l.BlockHash.Hex()),
		TxHash:      strings.ToLower(l.TxHash.Hex()),
		TxIndex:     l.TxIndex,
		LogIndex:    l.Index,
		Token:       strings.ToLower(l.Address.Hex()),
		From:        strings.ToLower(common.BytesToAddress(l.Topics[1].Bytes()).Hex()),
		To:          strings.ToLower(common.BytesToAddress(l.Topics[2].Bytes()).Hex()),
		Amount:      amount,
		AmountRaw:   amount.String(),
	}, true
}

// Close 关闭底层以太坊 RPC 客户端连接。
// Close closes the underlying Ethereum RPC client connection.
func (e *EthClient) Close() {
	e.client.Close()
}
