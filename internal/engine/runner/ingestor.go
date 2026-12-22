package runner

import (
	"context"
	"fmt"
	"log/slog"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// TaskBinding 表示挂载在单条链网络上的单个已装配任务（独立游标、过滤 Scope 与固定版本 Decoder）。
// TaskBinding represents a single assembled task attached to a chain network with its own cursor, Scope, and Decoder.
type TaskBinding struct {
	TaskKey    string
	StartBlock uint64
	Scope      ports.Scope
	Decoder    ports.Decoder
}

// ReorgGuard 抽象可选的最大回滚深度安全阀检查（由链 FinalityPolicy 按需实现）。
// ReorgGuard abstracts optional max-reorg-depth validation implemented by a chain finality policy.
type ReorgGuard interface {
	CheckReorgDepth(localTip, forkBlock uint64) error
}

// IngestorOptions 配置单链 Ingestor 的网络 ID、批大小与起始高度。
// IngestorOptions configures network identity, batch size, and start height for a single-chain Ingestor.
type IngestorOptions struct {
	ChainNetworkID uint64
	BatchSize      uint64
	StartBlock     uint64
	Logger         *slog.Logger
}

// Ingestor 按「链网络」单实例运行：合并多任务 QueryPlan、每块仅拉一次 RPC，并在内存扇出给所有任务后原子提交。
// Ingestor runs once per chain network: it merges task QueryPlans, fetches each block once, fans out in memory, and commits atomically.
type Ingestor struct {
	adapter  ports.ChainAdapter
	blocks   ports.BlockScanner
	events   ports.EventScanner
	planner  ports.QueryPlanner
	merger   ports.PlanMerger
	finality ports.FinalityPolicy
	store    ports.IngestStore
	tasks    []TaskBinding
	opts     IngestorOptions
	log      *slog.Logger
}

// NewIngestor 创建单链多任务扇出 Ingestor 实例。
// NewIngestor constructs a single-chain, multi-task fan-out Ingestor instance.
func NewIngestor(
	adapter ports.ChainAdapter,
	blocks ports.BlockScanner,
	events ports.EventScanner,
	planner ports.QueryPlanner,
	merger ports.PlanMerger,
	finality ports.FinalityPolicy,
	store ports.IngestStore,
	tasks []TaskBinding,
	opts IngestorOptions,
) (*Ingestor, error) {
	if adapter == nil || blocks == nil || events == nil || planner == nil || merger == nil || finality == nil || store == nil {
		return nil, fmt.Errorf("ingestor dependencies must not be nil")
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("ingestor requires at least one task binding")
	}
	if opts.BatchSize == 0 {
		opts.BatchSize = 50
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	copied := make([]TaskBinding, len(tasks))
	copy(copied, tasks)
	return &Ingestor{
		adapter:  adapter,
		blocks:   blocks,
		events:   events,
		planner:  planner,
		merger:   merger,
		finality: finality,
		store:    store,
		tasks:    copied,
		opts:     opts,
		log:      logger,
	}, nil
}

// SyncOnce 执行单轮采集、连续性与 Reorg 校验、内存扇出解码以及原子落库，返回新提交区块数。
// SyncOnce performs one ingest cycle with continuity/reorg checks, in-memory fan-out, and atomic commit.
func (ing *Ingestor) SyncOnce(ctx context.Context) (uint64, error) {
	safeHead, err := ing.finality.SafeHead(ctx, ing.adapter)
	if err != nil {
		return 0, fmt.Errorf("compute safe head: %w", err)
	}

	tipHeight, tipHash, hasCursor, err := ing.store.GetNetworkCursor(ctx, ing.opts.ChainNetworkID)
	if err != nil {
		return 0, fmt.Errorf("get network cursor: %w", err)
	}

	var fromHeight uint64
	if hasCursor {
		if rolledBack, err := ing.checkAndRollbackReorg(ctx, tipHeight); err != nil {
			return 0, err
		} else if rolledBack {
			// 回滚后重新读取最新游标并立即在本轮重扫规范分支。
			// Re-read the rewound cursor and re-index the canonical branch immediately.
			tipHeight, tipHash, hasCursor, err = ing.store.GetNetworkCursor(ctx, ing.opts.ChainNetworkID)
			if err != nil {
				return 0, err
			}
		}
		if hasCursor {
			fromHeight = tipHeight + 1
		} else {
			fromHeight = ing.opts.StartBlock
		}
	} else {
		if ing.opts.StartBlock > 0 {
			fromHeight = ing.opts.StartBlock
		} else {
			fromHeight = safeHead
		}
	}

	if fromHeight > safeHead {
		return 0, nil
	}
	toHeight := fromHeight + ing.opts.BatchSize - 1
	if toHeight > safeHead {
		toHeight = safeHead
	}

	// 步骤 1：批量拉取区块头并校验批次内及与本地游标之间的连续性。
	// Step 1: Batch-fetch headers and verify continuity across the batch and against the local tip.
	fetchedBlocks, err := ing.blocks.FetchBlocks(ctx, fromHeight, toHeight)
	if err != nil {
		return 0, fmt.Errorf("fetch blocks [%d,%d]: %w", fromHeight, toHeight, err)
	}
	if len(fetchedBlocks) == 0 {
		return 0, nil
	}
	if hasCursor {
		prev := &model.RawBlock{Height: tipHeight, Hash: tipHash}
		if !ing.finality.VerifyContinuity(prev, &fetchedBlocks[0]) {
			if err := ing.checkReorgDepth(tipHeight, tipHeight); err != nil {
				return 0, err
			}
			if err := ing.store.RollbackNetworkFrom(ctx, ing.opts.ChainNetworkID, tipHeight); err != nil {
				return 0, fmt.Errorf("rollback tip %d: %w", tipHeight, err)
			}
			return 0, nil
		}
	}
	for i := 1; i < len(fetchedBlocks); i++ {
		if !ing.finality.VerifyContinuity(&fetchedBlocks[i-1], &fetchedBlocks[i]) {
			return 0, fmt.Errorf("chain moved mid-batch between %d and %d; retrying",
				fetchedBlocks[i-1].Height, fetchedBlocks[i].Height)
		}
	}

	// 步骤 2：合并所有任务的 QueryPlan，确保每个区间只发 1 次 EventScanner RPC。
	// Step 2: Merge all task QueryPlans so EventScanner issues a single union RPC query per batch.
	plans := make([]model.QueryPlan, 0, len(ing.tasks))
	for _, task := range ing.tasks {
		pl, err := ing.planner.BuildPlan(ctx, task.Scope, fromHeight, toHeight)
		if err != nil {
			return 0, fmt.Errorf("build plan for task %q: %w", task.TaskKey, err)
		}
		if len(pl.TopicsOrTypes) == 0 && task.Decoder != nil {
			pl.TopicsOrTypes = task.Decoder.SupportedTypes()
		}
		plans = append(plans, pl)
	}
	mergedPlan, err := ing.merger.Merge(plans)
	if err != nil {
		return 0, fmt.Errorf("merge query plans: %w", err)
	}

	rawEvents, err := ing.events.FetchEvents(ctx, mergedPlan)
	if err != nil {
		return 0, fmt.Errorf("fetch events [%d,%d]: %w", fromHeight, toHeight, err)
	}

	// 步骤 3：在内存中把同一批 RawEvent 扇出给所有任务（0 额外 RPC）。
	// Step 3: Fan out the same raw event slice in memory across all tasks (zero extra RPC calls).
	lastBlock := fetchedBlocks[len(fetchedBlocks)-1]
	commits := make([]model.TaskCommit, 0, len(ing.tasks))
	for _, task := range ing.tasks {
		var records []model.DecodedRecord
		for i := range rawEvents {
			ev := &rawEvents[i]
			matched, err := task.Scope.Match(ctx, ev)
			if err != nil {
				return 0, fmt.Errorf("task %q scope match: %w", task.TaskKey, err)
			}
			if !matched {
				continue
			}
			decoded, err := task.Decoder.Decode(ctx, ev)
			if err != nil {
				return 0, fmt.Errorf("task %q decode event %s#%s: %w", task.TaskKey, ev.TxHash, ev.EventIndex, err)
			}
			records = append(records, decoded...)
		}
		commits = append(commits, model.TaskCommit{
			TaskKey:   task.TaskKey,
			Records:   records,
			LastBlock: lastBlock.Height,
			LastHash:  lastBlock.Hash,
		})
	}

	// 步骤 4：原子写入本批区块与所有任务解码记录及各自游标。
	// Step 4: Atomically persist blocks, decoded records, and per-task cursors.
	if err := ing.store.SaveIngestBatch(ctx, ing.opts.ChainNetworkID, fetchedBlocks, commits); err != nil {
		return 0, fmt.Errorf("save ingest batch [%d,%d]: %w", fromHeight, toHeight, err)
	}

	ing.log.Info("ingested batch",
		"networkID", ing.opts.ChainNetworkID,
		"from", fromHeight,
		"to", toHeight,
		"blocks", len(fetchedBlocks),
		"rawEvents", len(rawEvents),
		"tasks", len(commits),
	)
	return uint64(len(fetchedBlocks)), nil
}

// checkAndRollbackReorg 检测本地游标块是否被分叉替换；超深分叉直接返回 ErrReorgTooDeep 拒绝删库。
// checkAndRollbackReorg detects canonical tip forks and refuses rollback with ErrReorgTooDeep if depth exceeds limit.
func (ing *Ingestor) checkAndRollbackReorg(ctx context.Context, tipHeight uint64) (bool, error) {
	local, err := ing.store.GetRawBlock(ctx, ing.opts.ChainNetworkID, tipHeight)
	if err != nil || local == nil {
		return false, err
	}
	remoteSlice, err := ing.blocks.FetchBlocks(ctx, tipHeight, tipHeight)
	if err != nil {
		return false, fmt.Errorf("verify tip block %d: %w", tipHeight, err)
	}
	if len(remoteSlice) == 0 || remoteSlice[0].Hash == local.Hash {
		return false, nil
	}

	forkBlock := tipHeight
	for forkBlock > 0 {
		prevHeight := forkBlock - 1
		prevLocal, err := ing.store.GetRawBlock(ctx, ing.opts.ChainNetworkID, prevHeight)
		if err != nil {
			return false, err
		}
		if prevLocal == nil {
			break
		}
		prevRemote, err := ing.blocks.FetchBlocks(ctx, prevHeight, prevHeight)
		if err != nil {
			return false, err
		}
		if len(prevRemote) == 0 || prevRemote[0].Hash == prevLocal.Hash {
			break
		}
		forkBlock = prevHeight
	}

	if err := ing.checkReorgDepth(tipHeight, forkBlock); err != nil {
		return false, err
	}

	ing.log.Warn("reorg detected; rolling back forked suffix",
		"networkID", ing.opts.ChainNetworkID,
		"fromHeight", forkBlock,
		"oldTip", tipHeight,
	)
	if err := ing.store.RollbackNetworkFrom(ctx, ing.opts.ChainNetworkID, forkBlock); err != nil {
		return false, err
	}
	return true, nil
}

// checkReorgDepth 若 FinalityPolicy 实现了 ReorgGuard，则校验回滚深度是否超限。
// checkReorgDepth validates rollback depth when the configured FinalityPolicy implements ReorgGuard.
func (ing *Ingestor) checkReorgDepth(localTip, forkBlock uint64) error {
	if guard, ok := ing.finality.(ReorgGuard); ok {
		if err := guard.CheckReorgDepth(localTip, forkBlock); err != nil {
			return fmt.Errorf("%w: %v", coreerrors.ErrReorgTooDeep, err)
		}
	}
	return nil
}
