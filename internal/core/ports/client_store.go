package ports

import (
	"context"
	"math/big"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// ChainClient 抽象以太坊节点 RPC 读取能力，方便在单元测试中用 Fake 链模拟正常出块与 Reorg。
// ChainClient abstracts Ethereum node RPC read operations so unit tests can simulate normal blocks and reorgs with a fake chain.
type ChainClient interface {
	ChainID(ctx context.Context) (*big.Int, error)
	LatestBlockNumber(ctx context.Context) (uint64, error)
	BlockByNumber(ctx context.Context, number uint64) (*model.Block, error)
	FetchTransfers(ctx context.Context, fromBlock, toBlock uint64, contracts []string) ([]model.TransferEvent, error)
}

// Store 抽象持久化层能力；PostgreSQL 与内存实现共享同一契约。
// Store abstracts the persistence layer contract shared by PostgreSQL and in-memory implementations.
type Store interface {
	// GetCursor 读取指定名称的同步游标；不存在时返回 (nil, nil)。
	// GetCursor returns the sync cursor for the given name, or (nil, nil) if it does not exist.
	GetCursor(ctx context.Context, name string) (*model.SyncCursor, error)
	// GetBlock 读取已落库的指定高度区块摘要；不存在时返回 (nil, nil)。
	// GetBlock returns the stored block summary at the given height, or (nil, nil) if it does not exist.
	GetBlock(ctx context.Context, number uint64) (*model.Block, error)
	// SaveBatch 在单个事务内幂等写入一批连续区块、对应事件以及更新后的游标。
	// SaveBatch idempotently writes a contiguous batch of blocks, their events, and the updated cursor in a single transaction.
	SaveBatch(ctx context.Context, cursorName string, blocks []model.Block, events []model.TransferEvent, reorgDelta uint64) error
	// RollbackFrom 在单个事务内删除高度 >= fromBlock 的区块与关联事件，并把游标回退到 fromBlock-1。
	// RollbackFrom deletes blocks at height >= fromBlock along with their events and rewinds the cursor to fromBlock-1 in a single transaction.
	RollbackFrom(ctx context.Context, cursorName string, fromBlock uint64) error
	// ListTransfers 按区块高度与日志序号倒序分页查询转账记录。
	// ListTransfers returns paginated transfer records ordered by block number and log index descending.
	ListTransfers(ctx context.Context, filter model.TransferFilter) ([]model.TransferEvent, error)
	// Stats 返回当前已索引的总区块数、总事件数。
	// Stats returns the total number of indexed blocks and transfer events.
	Stats(ctx context.Context) (blocks int64, transfers int64, err error)
	Close() error
}
