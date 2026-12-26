package model

import "time"

// BackfillMode 定义历史数据回填的执行方式。
// BackfillMode defines the execution mode of a historical backfill job.
type BackfillMode string

const (
	// BackfillModeRPCRange 表示通过标准 RPC 按地址集合与区块高度（或时间区间）补齐历史。
	// BackfillModeRPCRange scans targeted address logs/blocks over a height or time range via standard RPC.
	BackfillModeRPCRange BackfillMode = "rpc_range"
	// BackfillModeAlchemy 表示通过 Alchemy alchemy_getAssetTransfers 精准拉取地址历史交易并回填。
	// BackfillModeAlchemy fetches address history via Alchemy alchemy_getAssetTransfers.
	BackfillModeAlchemy BackfillMode = "alchemy"
)

// BackfillStatus 定义历史回填任务的生命周期状态。
// BackfillStatus defines the lifecycle state of a backfill job.
type BackfillStatus string

const (
	// BackfillStatusPending 表示任务已创建等待后台 Worker 执行。
	// BackfillStatusPending indicates a queued backfill job awaiting execution.
	BackfillStatusPending BackfillStatus = "pending"
	// BackfillStatusRunning 表示任务正在后台分批执行。
	// BackfillStatusRunning indicates a job actively being processed.
	BackfillStatusRunning BackfillStatus = "running"
	// BackfillStatusCompleted 表示任务已全部补齐完成。
	// BackfillStatusCompleted indicates all requested history has been processed.
	BackfillStatusCompleted BackfillStatus = "completed"
	// BackfillStatusFailed 表示任务遇到不可恢复错误而终止。
	// BackfillStatusFailed indicates the job halted due to an error.
	BackfillStatusFailed BackfillStatus = "failed"
	// BackfillStatusCancelled 表示任务已被用户手动取消。
	// BackfillStatusCancelled indicates the job was cancelled by an operator.
	BackfillStatusCancelled BackfillStatus = "cancelled"
)

// BackfillJob 描述 backfill_job 表中的单条独立历史回填任务（不修改主游标 indexer_cursor）。
// BackfillJob represents a standalone historical backfill job independent from indexer_cursor.
type BackfillJob struct {
	// 自增主键 ID。
	// Primary key ID.
	ID int64 `json:"id"`
	// 所属链网络 ID（chain_network.id）。
	// Owning chain network ID.
	ChainNetworkID uint64 `json:"chainNetworkId"`
	// 回填模式（rpc_range 或 alchemy）。
	// Execution mode (rpc_range or alchemy).
	Mode BackfillMode `json:"mode"`
	// 写入 chain_transfer 时使用的任务标识（默认 "backfill"）。
	// Task key written to chain_transfer (defaults to "backfill").
	TaskKey string `json:"taskKey"`
	// 需要补齐历史的钱包/合约地址列表。
	// Target addresses to backfill.
	Addresses []string `json:"addresses"`
	// 资产类别列表（如 erc20 / erc721 / native / external / internal）。
	// Asset categories to fetch.
	Categories []string `json:"categories"`
	// 起始区块高度（含）。
	// Inclusive start block height.
	FromHeight uint64 `json:"fromHeight"`
	// 结束区块高度（含）。
	// Inclusive end block height.
	ToHeight uint64 `json:"toHeight"`
	// 可选起始时间（UTC，rpc_range 按时间换算高度时记录）。
	// Optional start timestamp when resolved from time range.
	FromTime *time.Time `json:"fromTime,omitempty"`
	// 可选终止时间（UTC，rpc_range 按时间换算高度时记录）。
	// Optional end timestamp when resolved from time range.
	ToTime *time.Time `json:"toTime,omitempty"`
	// 当前已处理的最新区块高度（rpc_range 断点续补游标）。
	// Last completed block height for rpc_range resume.
	CurrentHeight uint64 `json:"currentHeight"`
	// 当前翻页游标（alchemy 模式断点续补游标）。
	// Resume page key for Alchemy pagination.
	PageKey string `json:"pageKey,omitempty"`
	// 任务状态（pending / running / completed / failed / cancelled）。
	// Current lifecycle status.
	Status BackfillStatus `json:"status"`
	// 已扫描区块数或已拉取分页数。
	// Scanned block or page counter.
	ScannedCount uint64 `json:"scannedCount"`
	// 已处理的转账记录数。
	// Total transfer records persisted.
	InsertedCount uint64 `json:"insertedCount"`
	// 最近一次错误摘要。
	// Last error summary message.
	LastError string `json:"lastError"`
	// 任务创建时间。
	// Creation timestamp.
	CreatedAt time.Time `json:"createdAt"`
	// 最近更新时间。
	// Last update timestamp.
	UpdatedAt time.Time `json:"updatedAt"`
}

// BackfillProgress 封装回填 Worker 推进单个分片后的进度快照。
// BackfillProgress holds the progress fields persisted after each backfill chunk or page.
type BackfillProgress struct {
	// 当前任务状态。
	// Updated job status.
	Status BackfillStatus
	// 更新后的起始高度（用于按时间换算或 0->latest 固定边界后回写）。
	// Resolved start block height.
	FromHeight uint64
	// 更新后的结束高度。
	// Resolved end block height.
	ToHeight uint64
	// 更新后的当前完成高度。
	// Latest completed block height.
	CurrentHeight uint64
	// Alchemy 下一页游标。
	// Next Alchemy page key cursor.
	PageKey string
	// 本批新增扫描区块数/分页数增量。
	// Scanned counter delta.
	ScannedDelta uint64
	// 本批新增写入转账记录数增量。
	// Inserted transfer delta.
	InsertedDelta uint64
	// 错误摘要（无错误传空串）。
	// Last error message.
	LastError string
}
