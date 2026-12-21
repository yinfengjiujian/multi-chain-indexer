package ports

import (
	"context"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
)

// ChainAdapter 定义每条链适配器必须具备的基础连接、身份校验与高度读取能力。
// ChainAdapter defines base connectivity, identity verification, and head height queries for a chain adapter.
type ChainAdapter interface {
	ChainType() model.ChainType
	Network() string
	NetworkIdentity(ctx context.Context) (model.NetworkIdentity, error)
	LatestHeight(ctx context.Context) (uint64, error)
	Close() error
}

// FinalizedHeightProvider 是支持原生 Finalized 高度标签链的可选能力接口。
// FinalizedHeightProvider is an optional capability interface for chains exposing a finalized height tag.
type FinalizedHeightProvider interface {
	FinalizedHeight(ctx context.Context) (uint64, error)
}

// BlockScanner 定义按高度闭区间批量拉取原始区块摘要的能力。
// BlockScanner defines batch fetching of raw block summaries over an inclusive height range.
type BlockScanner interface {
	FetchBlocks(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error)
}

// EventScanner 定义按合并查询计划抓取原始事件的能力。
// EventScanner defines fetching raw events according to a merged query plan.
type EventScanner interface {
	FetchEvents(ctx context.Context, plan model.QueryPlan) ([]model.RawEvent, error)
}

// Scope 定义某个索引任务对原始事件的过滤判定契约（复杂 AND/OR 规则使用 Go 实现）。
// Scope defines the filtering contract for an indexing task against raw events (complex AND/OR rules live in Go).
type Scope interface {
	Name() string
	Params() map[string]any
	Match(ctx context.Context, event *model.RawEvent) (bool, error)
}

// QueryPlanner 将声明式 Scope 翻译为具体链的原生 RPC 查询优化计划。
// QueryPlanner translates a Scope into a chain-native RPC query optimization plan.
type QueryPlanner interface {
	ChainType() model.ChainType
	BuildPlan(ctx context.Context, scope Scope, fromHeight, toHeight uint64) (model.QueryPlan, error)
}

// PlanMerger 将同一条链上所有启用任务的 QueryPlan 合并为一个最小请求并集，确保每个区块只拉 1 次 RPC。
// PlanMerger merges QueryPlans from all enabled tasks on the same network into a union plan so each block is fetched once.
type PlanMerger interface {
	ChainType() model.ChainType
	Merge(plans []model.QueryPlan) (model.QueryPlan, error)
}

// Decoder 将命中 Scope 的原始事件解析为标准化领域记录与链扩展记录。
// Decoder parses matched raw events into normalized domain records and chain-specific extensions.
type Decoder interface {
	Name() string
	Version() string
	ChainType() model.ChainType
	SupportedTypes() []string
	Decode(ctx context.Context, event *model.RawEvent) ([]model.DecodedRecord, error)
}

// FinalityPolicy 定义每条链独立的确认、最终性与连续性分叉校验策略。
// FinalityPolicy defines chain-specific confirmation, finality, and continuity/fork checks.
type FinalityPolicy interface {
	ChainType() model.ChainType
	SafeHead(ctx context.Context, adapter ChainAdapter) (uint64, error)
	VerifyContinuity(localPrev *model.RawBlock, next *model.RawBlock) bool
}
