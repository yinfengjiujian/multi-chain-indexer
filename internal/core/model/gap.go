package model

import "time"

// GapStatus 定义区块同步缺口（sync_gap）的生命周期状态。
// GapStatus defines the lifecycle status of a recorded block sync gap.
type GapStatus string

const (
	// GapStatusOpen 表示缺口已登记但尚未补齐（待切换归档节点或手动回填）。
	// GapStatusOpen indicates an unrecovered block range awaiting archive access or backfill.
	GapStatusOpen GapStatus = "open"
	// GapStatusBackfilling 表示已关联回填任务正在补齐该区间。
	// GapStatusBackfilling indicates a backfill job is currently filling this gap.
	GapStatusBackfilling GapStatus = "backfilling"
	// GapStatusResolved 表示该区间数据已补齐并确认关闭。
	// GapStatusResolved indicates the gap has been filled and closed.
	GapStatusResolved GapStatus = "resolved"
	// GapStatusIgnored 表示运维人员已确认忽略该历史缺口。
	// GapStatusIgnored indicates an operator intentionally dismissed this gap.
	GapStatusIgnored GapStatus = "ignored"
)

// GapPolicySkipAndRecord 表示遇到所有节点均裁剪历史时，跳过该区间并写入 sync_gap 表告警。
// GapPolicySkipAndRecord records pruned ranges in sync_gap and advances past them instead of halting.
const GapPolicySkipAndRecord = "skip_and_record"

// GapPolicyHalt 表示遇到所有节点均裁剪历史时拒绝跳过，原地暂停并持续输出明确诊断日志（默认安全策略）。
// GapPolicyHalt pauses at the pruned range with explicit diagnostics instead of skipping blocks (default).
const GapPolicyHalt = "halt"

// SyncGap 描述因全部 RPC 节点裁剪历史（如 EIP-4444）而登记待补的区块区间缺口。
// SyncGap represents a contiguous block range skipped or blocked due to pruned RPC history.
type SyncGap struct {
	// 自增主键 ID。
	// Primary key ID.
	ID int64 `json:"id"`
	// 所属链网络 ID（chain_network.id）。
	// Owning chain network ID.
	ChainNetworkID uint64 `json:"chainNetworkId"`
	// 缺口起始区块高度（含）。
	// Inclusive gap start block height.
	FromHeight uint64 `json:"fromHeight"`
	// 缺口结束区块高度（含）。
	// Inclusive gap end block height.
	ToHeight uint64 `json:"toHeight"`
	// 缺口产生原因摘要（不含密钥或敏感 URL）。
	// Human-readable reason summary (never contains secrets or raw URLs).
	Reason string `json:"reason"`
	// 当前缺口状态（open / backfilling / resolved / ignored）。
	// Current gap status.
	Status GapStatus `json:"status"`
	// 可选关联的回填任务 ID（backfill_job.id）。
	// Optional linked backfill job ID.
	BackfillJobID *int64 `json:"backfillJobId,omitempty"`
	// 缺口首次登记时间（UTC）。
	// Timestamp when the gap was first recorded (UTC).
	CreatedAt time.Time `json:"createdAt"`
	// 缺口最近更新时间（UTC）。
	// Last update timestamp (UTC).
	UpdatedAt time.Time `json:"updatedAt"`
}
