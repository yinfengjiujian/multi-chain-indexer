package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// FailedEventStore 抽象可选的死信队列写入接口（解码单条异常时隔离写入 failed_events，不阻塞整链）。
// FailedEventStore abstracts optional DLQ persistence for poison-pill decoding failures.
type FailedEventStore interface {
	EnqueueFailedEvent(ctx context.Context, ev model.FailedEvent) error
}

// TaskBinding 表示挂载在单条链网络上的单个已装配任务（独立游标、过滤 Scope 与固定版本 Decoder）。
// TaskBinding represents a single assembled task attached to a chain network with its own cursor, Scope, and Decoder.
type TaskBinding struct {
	// 任务唯一标识（对应 indexer_cursor.task_key）。
	// Unique task key identifier.
	TaskKey string
	// 任务首次启动起始高度。
	// Initial start block height for the task.
	StartBlock uint64
	// 过滤规则实现（full / contract / address / composite）。
	// Task event scope matcher.
	Scope ports.Scope
	// 固定版本的事件解码器。
	// Pinned-version event decoder.
	Decoder ports.Decoder
}

// ReorgGuard 抽象可选的最大回滚深度安全阀检查（由链 FinalityPolicy 按需实现）。
// ReorgGuard abstracts optional max-reorg-depth validation implemented by a chain finality policy.
type ReorgGuard interface {
	CheckReorgDepth(localTip, forkBlock uint64) error
}

// IngestorOptions 配置单链 Ingestor 的网络 ID、批大小与起始高度。
// IngestorOptions configures network identity, batch size, and start height for a single-chain Ingestor.
type IngestorOptions struct {
	// 所属链网络 ID（chain_network.id）。
	// Owning chain network ID.
	ChainNetworkID uint64
	// 单轮最多采集处理的区块数量。
	// Maximum blocks processed per sync cycle.
	BatchSize uint64
	// 无游标时的默认起始区块高度（0 表示从安全头开始）。
	// Default start height when no cursor exists (0 starts at safe head).
	StartBlock uint64
	// 结构化日志记录器。
	// Structured logger instance.
	Logger *slog.Logger
	// 可选缺口登记存储（遇 4444 历史裁剪时写入 sync_gap）。
	// Optional gap store for recording pruned block ranges.
	GapStore ports.GapStore
	// 全部节点均裁剪历史时的缺口处理策略（halt 默认停机告警 / skip_and_record 登记并跳过）。
	// Policy when all endpoints report pruned history (halt or skip_and_record).
	GapPolicy string
	// 登记缺口后的指标回调函数（可选）。
	// Optional callback invoked whenever a sync gap is recorded.
	OnGapRecorded func(fromHeight, toHeight uint64, err error)
	// 可选死信队列存储（设置后，单条解码失败会被隔离写入 failed_events 而不阻塞整链）。
	// Optional DLQ store isolating single-event decode failures without halting the chain.
	FailedEventStore FailedEventStore
	// 单条解码失败写入死信队列后的指标回调函数（可选）。
	// Optional metrics callback invoked when a decode error is isolated to DLQ.
	OnDecodeError func(taskKey string, err error)
}

// Ingestor 按「链网络」单实例运行：合并多任务 QueryPlan、每块仅拉一次 RPC，并在内存扇出给所有任务后原子提交。
// Ingestor runs once per chain network: it merges task QueryPlans, fetches each block once, fans out in memory, and commits atomically.
type Ingestor struct {
	// 链适配器（获取最新高度、验证身份等）。
	// Chain adapter for head height and connectivity.
	adapter ports.ChainAdapter
	// 区块头批量采集器。
	// Batch block header scanner.
	blocks ports.BlockScanner
	// 原始事件采集器（日志二分拆批 / 按需原生扫块）。
	// Raw event scanner supporting logs and on-demand native transfers.
	events ports.EventScanner
	// 单任务查询计划生成器。
	// Per-task query planner.
	planner ports.QueryPlanner
	// 多任务查询计划合并器（取最小并集）。
	// Multi-task query plan merger.
	merger ports.PlanMerger
	// 最终性与 Reorg 安全策略。
	// Finality and reorg policy.
	finality ports.FinalityPolicy
	// 原子事务存储契约（PG 或内存）。
	// Atomic ingest persistence store.
	store ports.IngestStore
	// 挂载在当前链下的所有启用任务绑定列表。
	// Enabled task bindings sharing this chain fetch loop.
	tasks []TaskBinding
	// 运行参数配置。
	// Ingestor options.
	opts IngestorOptions
	// 结构化日志器。
	// Structured logger.
	log *slog.Logger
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
	// 1) 向链最终性策略询问“当前可以安全索引到哪一块”（如 latest - confirmations）。
	// 1) Ask the finality policy for the highest safe block height (e.g. latest - confirmations).
	safeHead, err := ing.finality.SafeHead(ctx, ing.adapter)
	if err != nil {
		return 0, fmt.Errorf("compute safe head: %w", err)
	}

	// 2) 只取本轮挂载任务的最低游标，避免停用或移除的任务阻塞续扫。
	// 2) Resume from the lowest mounted task cursor so disabled or removed tasks cannot stall the scan.
	taskKeys := make([]string, len(ing.tasks))
	for i, task := range ing.tasks {
		taskKeys[i] = task.TaskKey
	}
	tipHeight, tipHash, hasCursor, err := ing.store.GetMountedCursor(ctx, ing.opts.ChainNetworkID, taskKeys)
	if err != nil {
		return 0, fmt.Errorf("get network cursor: %w", err)
	}

	// 3) 计算本轮起始区块 height（fromHeight）：有游标先查 Reorg，无游标则按 StartBlock 或 safeHead 起步。
	// 3) Determine fromHeight: check reorgs if a cursor exists, otherwise use StartBlock or safeHead.
	var fromHeight uint64
	if hasCursor {
		// 先比对本地游标区块哈希与链上当前规范哈希；若分叉则在安全深度内自动回滚。
		// Compare the stored tip hash against the chain; roll back automatically if within MaxReorgDepth.
		if rolledBack, err := ing.checkAndRollbackReorg(ctx, tipHeight); err != nil {
			return 0, err
		} else if rolledBack {
			// 回滚后重新读取最新游标并立即在本轮重扫规范分支。
			// Re-read the rewound cursor and re-index the canonical branch immediately.
			tipHeight, tipHash, hasCursor, err = ing.store.GetMountedCursor(ctx, ing.opts.ChainNetworkID, taskKeys)
			if err != nil {
				return 0, err
			}
		}
		if hasCursor {
			// 正常续扫：从上次提交高度 + 1 开始，避免重复拉取已落库区块。
			// Normal resume: advance by 1 past the last committed height.
			fromHeight = tipHeight + 1
		} else {
			// 如果回滚到了创世块之前导致游标被清空，则从 StartBlock 重新开始。
			// If rollback cleared the cursor entirely, restart from StartBlock.
			fromHeight = ing.opts.StartBlock
		}
	} else {
		if ing.opts.StartBlock > 0 {
			fromHeight = ing.opts.StartBlock
		} else {
			// StartBlock=0 表示不回填历史，直接从最新安全头开始追块。
			// StartBlock=0 skips historical backfill and starts right at the safe head.
			fromHeight = safeHead
		}
	}

	// 已经追平安全头，本轮无需发任何 RPC 拉块，直接返回 (0, nil)。
	// Already caught up to safeHead; return (0, nil) without issuing fetch RPCs.
	if fromHeight > safeHead {
		return 0, nil
	}
	// 计算本轮结束高度（闭区间 [fromHeight, toHeight]），不超过 BatchSize 和 safeHead。
	// Compute inclusive toHeight bounded by BatchSize and safeHead.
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
		// 检查本批第一块的 parentHash 是否接得上本地游标块 hash；接不上说明恰好在批次边界发生分叉。
		// Verify the first fetched block links to the local cursor hash; otherwise a fork occurred at the boundary.
		prev := &model.RawBlock{Height: tipHeight, Hash: tipHash}
		if !ing.finality.VerifyContinuity(prev, &fetchedBlocks[0]) {
			// 先经过深度安全阀检查（超过 max_reorg_depth 会拒绝删库）。
			// Check the max-reorg-depth safety valve before deleting any local rows.
			if err := ing.checkReorgDepth(tipHeight, tipHeight); err != nil {
				return 0, err
			}
			// 回滚上一块并返回 0，下轮会自动重扫对齐。
			// Roll back the tip block and return 0 so the next pass re-scans cleanly.
			if err := ing.store.RollbackNetworkFrom(ctx, ing.opts.ChainNetworkID, tipHeight); err != nil {
				return 0, fmt.Errorf("rollback tip %d: %w", tipHeight, err)
			}
			return 0, nil
		}
	}
	// 逐块检查本批区块内部的 parentHash 是否首尾相接，防止拉取途中节点切换分叉。
	// Verify parentHash continuity inside the fetched batch in case the node reorganized mid-fetch.
	for i := 1; i < len(fetchedBlocks); i++ {
		if !ing.finality.VerifyContinuity(&fetchedBlocks[i-1], &fetchedBlocks[i]) {
			return 0, fmt.Errorf("chain moved mid-batch between %d and %d; retrying",
				fetchedBlocks[i-1].Height, fetchedBlocks[i].Height)
		}
	}

	// 步骤 2：合并所有任务的 QueryPlan，确保每个区间只发 1 次 EventScanner RPC。
	// Step 2: Merge all task QueryPlans so EventScanner issues a single union RPC query per batch.
	// make([]T, 0, cap) 预先分配容量，类似 Java 的 new ArrayList<>(tasks.size())。
	// make([]T, 0, cap) pre-allocates capacity like Java's new ArrayList<>(tasks.size()).
	plans := make([]model.QueryPlan, 0, len(ing.tasks))
	for _, task := range ing.tasks {
		// 先把每个任务的 Scope 翻译成单任务查询计划。
		// Translate each task's Scope into an individual QueryPlan.
		pl, err := ing.planner.BuildPlan(ctx, task.Scope, fromHeight, toHeight)
		if err != nil {
			return 0, fmt.Errorf("build plan for task %q: %w", task.TaskKey, err)
		}
		// 若计划未限定 Topic，则自动填入解码器声明的 SupportedTypes（如 ERC-20 Transfer Topic[0]）以省 RPC 流量。
		// Populate TopicsOrTypes from the decoder's SupportedTypes when unset to reduce RPC payload size.
		if len(pl.TopicsOrTypes) == 0 && task.Decoder != nil {
			pl.TopicsOrTypes = task.Decoder.SupportedTypes()
		}
		plans = append(plans, pl)
	}
	// 把所有任务计划取并集合并成一个最小查询计划。
	// Merge all task plans into a single union plan.
	mergedPlan, err := ing.merger.Merge(plans)
	if err != nil {
		return 0, fmt.Errorf("merge query plans: %w", err)
	}

	// 向链上发唯一 1 次批量事件查询（遇超限会自动二分拆批）。
	// Issue a single logical FetchEvents call (automatically bisected on ErrRangeTooLarge).
	rawEvents, err := ing.events.FetchEvents(ctx, mergedPlan)
	if err != nil {
		// 单独识别 EIP-4444 / 节点历史裁剪错误：记录 sync_gap 并按 gap_policy 决定停机诊断或推进跳过。
		// Handle pruned-history errors explicitly: record sync_gap and either halt clearly or advance when configured.
		if errors.Is(err, coreerrors.ErrHistoryPruned) {
			return ing.handlePrunedHistory(ctx, fromHeight, toHeight, fetchedBlocks, err)
		}
		return 0, fmt.Errorf("fetch events [%d,%d]: %w", fromHeight, toHeight, err)
	}

	// 步骤 3：在内存中把同一批 RawEvent 扇出给所有任务（0 额外 RPC）。
	// Step 3: Fan out the same raw event slice in memory across all tasks (zero extra RPC calls).
	lastBlock := fetchedBlocks[len(fetchedBlocks)-1]
	commits := make([]model.TaskCommit, 0, len(ing.tasks))
	for _, task := range ing.tasks {
		var records []model.DecodedRecord
		for i := range rawEvents {
			// 用索引取地址 &rawEvents[i]，避免大结构体拷贝。
			// Take &rawEvents[i] by index to avoid copying the RawEvent struct.
			ev := &rawEvents[i]
			// 先执行任务级精确二次过滤（Scope.Match）。
			// Run exact per-task filtering via Scope.Match.
			matched, err := task.Scope.Match(ctx, ev)
			if err != nil {
				return 0, fmt.Errorf("task %q scope match: %w", task.TaskKey, err)
			}
			if !matched {
				continue
			}
			// 命中后再交给任务绑定的固定版本 Decoder 解码成统一领域记录。
			// Pass matched events to the task's pinned-version Decoder.
			decoded, err := task.Decoder.Decode(ctx, ev)
			if err != nil {
				// 若启用了死信队列（FailedEventStore），将毒丸事件隔离写入 failed_events 并继续处理剩余事件。
				// When DLQ isolation is enabled, persist the poison-pill event and continue processing the batch.
				if ing.opts.FailedEventStore != nil {
					rawSnap, _ := json.Marshal(ev)
					if dlqErr := ing.opts.FailedEventStore.EnqueueFailedEvent(ctx, model.FailedEvent{
						ChainNetworkID: ing.opts.ChainNetworkID,
						TaskKey:        task.TaskKey,
						BlockNumber:    ev.BlockHeight,
						TxHash:         ev.TxHash,
						EventIndex:     ev.EventIndex,
						DecoderName:    task.Decoder.Name(),
						DecoderVersion: task.Decoder.Version(),
						ErrorMessage:   err.Error(),
						RawPayload:     string(rawSnap),
						Status:         "open",
					}); dlqErr != nil {
						return 0, fmt.Errorf("enqueue dlq for task %q event %s#%s: %w", task.TaskKey, ev.TxHash, ev.EventIndex, dlqErr)
					}
					if ing.opts.OnDecodeError != nil {
						ing.opts.OnDecodeError(task.TaskKey, err)
					}
					ing.log.Warn("isolated failed decode event to DLQ",
						"networkID", ing.opts.ChainNetworkID,
						"taskKey", task.TaskKey,
						"txHash", ev.TxHash,
						"eventIndex", ev.EventIndex,
						"err", err,
					)
					continue
				}
				return 0, fmt.Errorf("task %q decode event %s#%s: %w", task.TaskKey, ev.TxHash, ev.EventIndex, err)
			}
			// Go 的 append(a, b...) 类似 Java 的 list.addAll(decoded)。
			// Go's variadic append(a, b...) works like Java's list.addAll(decoded).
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

// handlePrunedHistory 处理节点裁剪历史错误（如 EIP-4444）：登记 sync_gap，并按 gap_policy 决定停机告警或保存区块头并跳过。
// handlePrunedHistory records pruned ranges in sync_gap and either halts with diagnostics or skips ahead with header continuity.
func (ing *Ingestor) handlePrunedHistory(
	ctx context.Context,
	fromHeight, toHeight uint64,
	fetchedBlocks []model.RawBlock,
	cause error,
) (uint64, error) {
	if ing.opts.GapStore != nil {
		if _, recErr := ing.opts.GapStore.RecordSyncGap(ctx, model.SyncGap{
			ChainNetworkID: ing.opts.ChainNetworkID,
			FromHeight:     fromHeight,
			ToHeight:       toHeight,
			Reason:         cause.Error(),
			Status:         model.GapStatusOpen,
		}); recErr != nil {
			ing.log.Warn("failed to record sync gap", "networkID", ing.opts.ChainNetworkID, "from", fromHeight, "to", toHeight, "err", recErr)
		}
	}
	if ing.opts.OnGapRecorded != nil {
		ing.opts.OnGapRecorded(fromHeight, toHeight, cause)
	}

	if ing.opts.GapPolicy != model.GapPolicySkipAndRecord {
		ing.log.Error("historical logs pruned by RPC node; pausing sync (switch to an archive RPC, configure rpc_urls failover, or set gap_policy=skip_and_record)",
			"networkID", ing.opts.ChainNetworkID,
			"from", fromHeight,
			"to", toHeight,
			"err", cause,
		)
		return 0, fmt.Errorf("history pruned at [%d,%d]: switch to an archive RPC, add rpc_urls failover, or set gap_policy=%s: %w",
			fromHeight, toHeight, model.GapPolicySkipAndRecord, cause)
	}

	// skip_and_record 模式：保留区块头并提交空任务记录，确保 parentHash 连续性不断裂，待日后归档节点或回填任务补齐。
	// skip_and_record mode: persist headers with empty task commits to keep parentHash continuous pending backfill.
	lastBlock := fetchedBlocks[len(fetchedBlocks)-1]
	emptyCommits := make([]model.TaskCommit, 0, len(ing.tasks))
	for _, task := range ing.tasks {
		emptyCommits = append(emptyCommits, model.TaskCommit{
			TaskKey:   task.TaskKey,
			LastBlock: lastBlock.Height,
			LastHash:  lastBlock.Hash,
		})
	}
	if err := ing.store.SaveIngestBatch(ctx, ing.opts.ChainNetworkID, fetchedBlocks, emptyCommits); err != nil {
		return 0, fmt.Errorf("advance cursor past pruned gap [%d,%d]: %w", fromHeight, toHeight, err)
	}
	ing.log.Error("skipped pruned block range and recorded sync_gap; backfill once archive RPC is available",
		"networkID", ing.opts.ChainNetworkID,
		"from", fromHeight,
		"to", toHeight,
		"blocks", len(fetchedBlocks),
		"err", cause,
	)
	return uint64(len(fetchedBlocks)), nil
}

// checkAndRollbackReorg 检测本地游标块是否被分叉替换；超深分叉直接返回 ErrReorgTooDeep 拒绝删库。
// checkAndRollbackReorg detects canonical tip forks and refuses rollback with ErrReorgTooDeep if depth exceeds limit.
func (ing *Ingestor) checkAndRollbackReorg(ctx context.Context, tipHeight uint64) (bool, error) {
	// 读取本地数据库记录的游标最新块哈希。
	// Read the locally persisted block summary at tipHeight.
	local, err := ing.store.GetRawBlock(ctx, ing.opts.ChainNetworkID, tipHeight)
	if err != nil || local == nil {
		return false, err
	}
	// 向链节点查询同一高度当前的规范区块哈希。
	// Fetch the canonical block at tipHeight from the RPC node.
	remoteSlice, err := ing.blocks.FetchBlocks(ctx, tipHeight, tipHeight)
	if err != nil {
		return false, fmt.Errorf("verify tip block %d: %w", tipHeight, err)
	}
	// 哈希一致说明没有分叉重组，直接返回 false 正常续扫。
	// If hashes match, no reorg occurred; return false to resume normally.
	if len(remoteSlice) == 0 || remoteSlice[0].Hash == local.Hash {
		return false, nil
	}

	// 从 tipHeight 逐块向历史回溯，寻找与规范链哈希重新对齐的共同祖先。
	// Walk backward block by block to find the common ancestor matching the canonical chain.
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
		// 找到哈希一致的祖先块即停止回溯，从其下一块 forkBlock 开始回滚。
		// Stop once hashes match; forkBlock is the first orphaned height to delete.
		if len(prevRemote) == 0 || prevRemote[0].Hash == prevLocal.Hash {
			break
		}
		forkBlock = prevHeight
	}

	// 执行回滚深度安全阀校验（超过 max_reorg_depth 会立刻停止并告警）。
	// Enforce the reorg depth safety valve before modifying any stored data.
	if err := ing.checkReorgDepth(tipHeight, forkBlock); err != nil {
		return false, err
	}

	ing.log.Warn("reorg detected; rolling back forked suffix",
		"networkID", ing.opts.ChainNetworkID,
		"fromHeight", forkBlock,
		"oldTip", tipHeight,
	)
	// 单事务原子删除 forkBlock 及之后的所有区块/交易/转账并回退游标。
	// Atomically delete forked suffix >= forkBlock and rewind cursors.
	if err := ing.store.RollbackNetworkFrom(ctx, ing.opts.ChainNetworkID, forkBlock); err != nil {
		return false, err
	}
	return true, nil
}

// checkReorgDepth 若 FinalityPolicy 实现了 ReorgGuard，则校验回滚深度是否超限。
// checkReorgDepth validates rollback depth when the configured FinalityPolicy implements ReorgGuard.
func (ing *Ingestor) checkReorgDepth(localTip, forkBlock uint64) error {
	// 类型断言，类比 Java 的 if (finality instanceof ReorgGuard guard)。
	// Type assertion analogous to Java's if (finality instanceof ReorgGuard guard).
	if guard, ok := ing.finality.(ReorgGuard); ok {
		if err := guard.CheckReorgDepth(localTip, forkBlock); err != nil {
			return fmt.Errorf("%w: %v", coreerrors.ErrReorgTooDeep, err)
		}
	}
	return nil
}
