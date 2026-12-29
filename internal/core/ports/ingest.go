package ports

import (
	"context"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// IngestStore 定义单链多任务一次采集扇出所需的最小原子存储契约（供 engine 与 storage 解耦共享）。
// IngestStore defines the minimal atomic persistence contract shared by engine and storage layers.
type IngestStore interface {
	// GetMountedCursor 返回指定网络中已挂载任务的最低已有游标及对应哈希；无匹配游标时 found 为 false。
	// GetMountedCursor returns the lowest existing cursor and its hash among the mounted tasks, or found=false if none match.
	GetMountedCursor(ctx context.Context, chainNetworkID uint64, taskKeys []string) (height uint64, hash string, found bool, err error)
	// GetRawBlock 读取指定链网络与高度的已落库规范区块摘要；不存在时返回 (nil, nil)。
	// GetRawBlock loads the stored canonical block summary at (chainNetworkID, height), returning (nil, nil) if absent.
	GetRawBlock(ctx context.Context, chainNetworkID uint64, height uint64) (*model.RawBlock, error)
	// SaveIngestBatch 在单个原子操作内幂等写入区块及所有任务的解码结果与游标。
	// SaveIngestBatch atomically persists blocks alongside decoded records and cursors for all tasks.
	SaveIngestBatch(ctx context.Context, chainNetworkID uint64, blocks []model.RawBlock, commits []model.TaskCommit) error
	// RollbackNetworkFrom 原子删除指定链网络高度 >= fromHeight 的区块与关联结果并回退游标。
	// RollbackNetworkFrom atomically removes blocks >= fromHeight and rewinds cursors for the given network.
	RollbackNetworkFrom(ctx context.Context, chainNetworkID uint64, fromHeight uint64) error
}

// QueryStore 定义对外查询 API 所需的只读契约，确保 API 层不直接依赖具体数据库实现。
// QueryStore defines the read-only persistence contract consumed by the HTTP API layer.
type QueryStore interface {
	// GetNetworkCursor 读取指定链网络当前已提交的游标高度与哈希。
	// GetNetworkCursor returns the committed tip height and hash for the given network.
	GetNetworkCursor(ctx context.Context, chainNetworkID uint64) (height uint64, hash string, found bool, err error)
	// ListDecodedTransfers 按 (block_number DESC, id DESC) 执行 Keyset 游标分页查询。
	// ListDecodedTransfers executes keyset-paginated queries ordered by (block_number DESC, id DESC).
	ListDecodedTransfers(ctx context.Context, filter model.DecodedTransferFilter) ([]model.StoredTransfer, error)
	// ListTaskOverviews 查询指定链网络下的全部任务配置与最新游标进度、Reorg 计数。
	// ListTaskOverviews returns all tasks alongside cursor progress and reorg counts for the given network.
	ListTaskOverviews(ctx context.Context, chainNetworkID uint64) ([]model.TaskOverview, error)
	// ListNetworks 列出数据库中已存在的全部链网络（包含当前未开启实时采集的历史只读链）。
	// ListNetworks lists all chain networks persisted in storage, including inactive historical networks.
	ListNetworks(ctx context.Context) ([]model.ChainNetworkInfo, error)
}
