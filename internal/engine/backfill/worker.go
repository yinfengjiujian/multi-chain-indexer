package backfill

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// RPCHistoryScanner 抽象按地址集合与区块/时间区间执行标准 RPC 补扫的能力（EVM / TRON / Solana 通用）。
// RPCHistoryScanner abstracts standard RPC range scanning across chain families.
type RPCHistoryScanner interface {
	// LatestHeight 返回当前链最新区块高度或 Slot。
	// LatestHeight returns the current head height or slot.
	LatestHeight(ctx context.Context) (uint64, error)
	// ResolveTimeRange 将起止时间戳（Unix 秒）换算为区块高度或 Slot 区间。
	// ResolveTimeRange converts Unix timestamps to an inclusive height/slot range.
	ResolveTimeRange(ctx context.Context, head uint64, fromUnix, toUnix int64) (uint64, uint64, error)
	// FetchBlocks 批量获取指定区间的真实规范区块头（用于外键与防虚假 Reorg）。
	// FetchBlocks fetches canonical block headers over [fromHeight, toHeight].
	FetchBlocks(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error)
	// ScanRange 扫描 [fromHeight, toHeight] 并返回命中 addresses 且属于 categories 的解码记录。
	// ScanRange scans [fromHeight, toHeight] and returns decoded records matching addresses and categories.
	ScanRange(ctx context.Context, fromHeight, toHeight uint64, addresses, categories []string) ([]model.DecodedRecord, error)
}

// TokenMetaUpdater 抽象可选的代币元数据顺手回填能力。
// TokenMetaUpdater optionally persists token metadata discovered from history API providers.
type TokenMetaUpdater interface {
	UpdateTokenMeta(ctx context.Context, chainNetworkID uint64, meta model.TokenMeta) error
}

// WorkerOptions 配置多链历史回填 Worker 的轮询间隔与分片大小。
// WorkerOptions configures polling cadence and chunk sizing for backfill.Worker.
type WorkerOptions struct {
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64
	// 空闲时检查新任务的轮询间隔（默认 5s）。
	// Polling interval when no jobs are active.
	Interval time.Duration
	// RPC 区间模式单轮处理区块/Slot 数（默认 25）。
	// Blocks/slots processed per rpc_range chunk.
	ChunkSize uint64
	// 结构化日志记录器。
	// Structured logger.
	Logger *slog.Logger
}

// Worker 调度 rpc_range 与任意已注册 HistoryProvider（alchemy / trongrid / helius 等）的历史回填任务。
// Worker executes rpc_range and pluggable HistoryProvider backfill jobs without touching indexer_cursor.
type Worker struct {
	// 回填任务与自动去重落库存储。
	// Backfill store backend.
	store ports.BackfillStore
	// 标准 RPC 区间补扫器（EVM / TRON / Solana 各自实现）。
	// Standard RPC range scanner.
	rpcScanner RPCHistoryScanner
	// 可插拔的历史 API 提供方注册表（如 alchemy / trongrid / helius）。
	// Registry of external HistoryProvider plugins keyed by mode.
	providers *HistoryProviderRegistry
	// 可选代币元数据回填接口。
	// Optional token metadata updater.
	tokenUpdater TokenMetaUpdater
	// 运行参数配置。
	// Worker options.
	opts WorkerOptions
}

// NewWorker 创建多链双模式历史回填后台 Worker。
// NewWorker constructs a chain-agnostic historical backfill worker.
func NewWorker(
	store ports.BackfillStore,
	rpcScanner RPCHistoryScanner,
	providers *HistoryProviderRegistry,
	tokenUpdater TokenMetaUpdater,
	opts WorkerOptions,
) *Worker {
	if opts.Interval <= 0 {
		opts.Interval = 5 * time.Second
	}
	if opts.ChunkSize == 0 {
		opts.ChunkSize = 25
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Worker{
		store:        store,
		rpcScanner:   rpcScanner,
		providers:    providers,
		tokenUpdater: tokenUpdater,
		opts:         opts,
	}
}

// Run 持续轮询并推进 pending/running 回填任务，直到 ctx 取消后优雅退出。
// Run loops RunOnce until ctx is canceled.
func (w *Worker) Run(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		worked, err := w.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			w.opts.Logger.Warn("backfill worker cycle failed", "networkID", w.opts.ChainNetworkID, "err", err)
		}
		wait := w.opts.Interval
		if worked && err == nil {
			wait = 200 * time.Millisecond
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// RunOnce 认领并推进一条回填任务（单个分片或单个分页），返回是否实际执行了工作。
// RunOnce claims and advances one backfill step (chunk or page), returning whether work occurred.
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	if w.store == nil {
		return false, nil
	}
	job, err := w.store.ClaimNextBackfillJob(ctx, w.opts.ChainNetworkID)
	if err != nil || job == nil {
		return false, err
	}

	if job.Mode == model.BackfillModeRPCRange {
		return true, w.stepRPCRange(ctx, job)
	}
	if provider, ok := w.providers.Get(string(job.Mode)); ok {
		return true, w.stepProvider(ctx, job, provider)
	}
	return true, w.failJob(ctx, job, fmt.Errorf("history provider %q is not configured for this network", job.Mode))
}

// stepRPCRange 执行标准 RPC 区间回填的单个区块/Slot 分片（支持按时间自动换算起止高度）。
// stepRPCRange advances an rpc_range job by one block or slot chunk.
func (w *Worker) stepRPCRange(ctx context.Context, job *model.BackfillJob) error {
	if w.rpcScanner == nil {
		return w.failJob(ctx, job, fmt.Errorf("rpc history scanner not configured"))
	}
	if len(job.Addresses) == 0 {
		return w.failJob(ctx, job, fmt.Errorf("backfill addresses must not be empty"))
	}

	// 首次运行时解析可选起止时间或 0->latest 边界，并固化到数据库便于断点续补。
	// Resolve optional timestamps or open-ended toHeight once on the first step.
	fromH, toH := job.FromHeight, job.ToHeight
	if job.CurrentHeight == 0 && (toH == 0 || job.FromTime != nil || job.ToTime != nil) {
		head, err := w.rpcScanner.LatestHeight(ctx)
		if err != nil {
			return w.failJob(ctx, job, fmt.Errorf("query head height: %w", err))
		}
		if job.FromTime != nil || job.ToTime != nil {
			var fromUnix, toUnix int64
			if job.FromTime != nil {
				fromUnix = job.FromTime.Unix()
			}
			if job.ToTime != nil {
				toUnix = job.ToTime.Unix()
			}
			rf, rt, err := w.rpcScanner.ResolveTimeRange(ctx, head, fromUnix, toUnix)
			if err != nil {
				return w.failJob(ctx, job, fmt.Errorf("resolve time range: %w", err))
			}
			fromH, toH = rf, rt
		}
		if toH == 0 {
			toH = head
		}
		job.FromHeight, job.ToHeight = fromH, toH
	}
	if fromH > toH {
		return w.failJob(ctx, job, fmt.Errorf("invalid block range: %d > %d", fromH, toH))
	}

	nextStart := fromH
	if job.CurrentHeight >= fromH {
		nextStart = job.CurrentHeight + 1
	}
	if nextStart > toH {
		return w.store.UpdateBackfillProgress(ctx, job.ID, model.BackfillProgress{
			Status:        model.BackfillStatusCompleted,
			FromHeight:    fromH,
			ToHeight:      toH,
			CurrentHeight: toH,
		})
	}

	chunkEnd := nextStart + w.opts.ChunkSize - 1
	if chunkEnd > toH {
		chunkEnd = toH
	}

	blocks, err := w.rpcScanner.FetchBlocks(ctx, nextStart, chunkEnd)
	if err != nil {
		return w.failJob(ctx, job, fmt.Errorf("fetch blocks [%d,%d]: %w", nextStart, chunkEnd, err))
	}
	records, err := w.rpcScanner.ScanRange(ctx, nextStart, chunkEnd, job.Addresses, job.Categories)
	if err != nil {
		return w.failJob(ctx, job, fmt.Errorf("scan range [%d,%d]: %w", nextStart, chunkEnd, err))
	}

	// 若任务在采集期间已被取消，则直接退出不再落库。
	// Abort before writing if the operator cancelled the job mid-chunk.
	if latest, err := w.store.GetBackfillJob(ctx, job.ChainNetworkID, job.ID); err == nil && latest.Status == model.BackfillStatusCancelled {
		return nil
	}

	taskKey := job.TaskKey
	if taskKey == "" {
		taskKey = "backfill_rpc"
	}
	var commits []model.TaskCommit
	if len(records) > 0 {
		commits = []model.TaskCommit{{TaskKey: taskKey, Records: records}}
	}
	inserted, err := w.store.SaveBackfillBatch(ctx, job.ChainNetworkID, blocks, commits)
	if err != nil {
		return w.failJob(ctx, job, fmt.Errorf("save backfill batch: %w", err))
	}

	nextStatus := model.BackfillStatusRunning
	if chunkEnd >= toH {
		nextStatus = model.BackfillStatusCompleted
	}
	return w.store.UpdateBackfillProgress(ctx, job.ID, model.BackfillProgress{
		Status:        nextStatus,
		FromHeight:    fromH,
		ToHeight:      toH,
		CurrentHeight: chunkEnd,
		ScannedDelta:  chunkEnd - nextStart + 1,
		// 仅累计数据库真实新增的转账行数（跳过的重复记录不计入）。
		// Only count rows actually inserted into storage (duplicates skipped are excluded).
		InsertedDelta: inserted,
	})
}

// stepProvider 执行任意已注册 HistoryProvider（alchemy / trongrid / helius 等）的单个分页请求。
// stepProvider advances a pluggable HistoryProvider job by one paginated API call.
func (w *Worker) stepProvider(ctx context.Context, job *model.BackfillJob, provider HistoryProvider) error {
	if len(job.Addresses) == 0 {
		return w.failJob(ctx, job, fmt.Errorf("backfill addresses must not be empty"))
	}

	addrIdx, dir, rawPageKey := decodeProviderCursor(job.PageKey)
	if addrIdx >= len(job.Addresses) {
		return w.store.UpdateBackfillProgress(ctx, job.ID, model.BackfillProgress{
			Status:     model.BackfillStatusCompleted,
			FromHeight: job.FromHeight,
			ToHeight:   job.ToHeight,
		})
	}
	addr := job.Addresses[addrIdx]
	fromAddr, toAddr := "", ""
	if dir == "from" {
		fromAddr = addr
	} else {
		toAddr = addr
	}

	page, err := provider.FetchTransfers(ctx, HistoryQuery{
		FromBlock:  job.FromHeight,
		ToBlock:    job.ToHeight,
		FromAddr:   fromAddr,
		ToAddr:     toAddr,
		Categories: job.Categories,
		PageKey:    rawPageKey,
	})
	if err != nil {
		return w.failJob(ctx, job, fmt.Errorf("%s query (%s %s): %w", provider.Name(), dir, addr, err))
	}

	if latest, err := w.store.GetBackfillJob(ctx, job.ChainNetworkID, job.ID); err == nil && latest.Status == model.BackfillStatusCancelled {
		return nil
	}

	// 为该页涉及的去重高度补拉真实规范区块头，确保外键有效且绝不污染 Reorg 检测。
	// Fetch canonical headers for unique heights in this page to preserve chain_block integrity.
	heightSet := make(map[uint64]struct{}, len(page.Transfers))
	for _, tr := range page.Transfers {
		heightSet[tr.BlockHeight] = struct{}{}
	}
	blocks := make([]model.RawBlock, 0, len(heightSet))
	blockHashByHeight := make(map[uint64]string, len(heightSet))
	for h := range heightSet {
		if w.rpcScanner != nil {
			hdrs, err := w.rpcScanner.FetchBlocks(ctx, h, h)
			if err != nil {
				return w.failJob(ctx, job, fmt.Errorf("fetch canonical block %d: %w", h, err))
			}
			if len(hdrs) > 0 {
				blocks = append(blocks, hdrs[0])
				blockHashByHeight[h] = hdrs[0].Hash
			}
		} else {
			hash := fmt.Sprintf("%s:%d", provider.Name(), h)
			blocks = append(blocks, model.RawBlock{
				ChainNetworkID: job.ChainNetworkID,
				ChainType:      provider.ChainType(),
				Height:         h,
				Hash:           hash,
				Finality:       model.FinalityFinalized,
			})
			blockHashByHeight[h] = hash
		}
	}

	records := make([]model.DecodedRecord, 0, len(page.Transfers))
	for _, tr := range page.Transfers {
		amt, ok := parseDecimalBigInt(tr.AmountRaw)
		if !ok {
			continue
		}
		transferType, tokenType := classifyCategory(provider.ChainType(), tr.Category)
		decName := provider.Name() + "_" + strings.ToLower(strings.TrimSpace(tr.Category))
		records = append(records, model.DecodedRecord{
			Kind:       decName,
			DecoderKey: string(provider.ChainType()) + "/" + decName + "@v1",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: job.ChainNetworkID,
				BlockHeight:    tr.BlockHeight,
				BlockHash:      blockHashByHeight[tr.BlockHeight],
				TxHash:         tr.TxHash,
				EventIndex:     tr.EventIndex,
				TokenAddress:   tr.TokenAddress,
				FromAddress:    tr.From,
				ToAddress:      tr.To,
				Amount:         amt,
				TransferType:   transferType,
				DecoderName:    decName,
				DecoderVersion: "v1",
			},
		})
		if w.tokenUpdater != nil && tr.Symbol != "" {
			_ = w.tokenUpdater.UpdateTokenMeta(ctx, job.ChainNetworkID, model.TokenMeta{
				ContractAddress: tr.TokenAddress,
				Symbol:          tr.Symbol,
				Name:            tr.Symbol,
				Decimals:        tr.Decimals,
				TokenType:       tokenType,
			})
		}
	}

	taskKey := job.TaskKey
	if taskKey == "" {
		taskKey = "backfill_" + provider.Name()
	}
	var commits []model.TaskCommit
	if len(records) > 0 {
		commits = []model.TaskCommit{{TaskKey: taskKey, Records: records}}
	}
	inserted, err := w.store.SaveBackfillBatch(ctx, job.ChainNetworkID, blocks, commits)
	if err != nil {
		return w.failJob(ctx, job, fmt.Errorf("save %s batch: %w", provider.Name(), err))
	}

	// 计算下一游标：有 pageKey 继续本方向；否则 from -> to -> 下一个地址 -> completed。
	// Compute next cursor across pageKey -> direction -> address -> completed.
	nextStatus := model.BackfillStatusRunning
	nextCursor := ""
	switch {
	case page.PageKey != "":
		nextCursor = encodeProviderCursor(addrIdx, dir, page.PageKey)
	case dir == "from":
		nextCursor = encodeProviderCursor(addrIdx, "to", "")
	case addrIdx+1 < len(job.Addresses):
		nextCursor = encodeProviderCursor(addrIdx+1, "from", "")
	default:
		nextStatus = model.BackfillStatusCompleted
	}
	return w.store.UpdateBackfillProgress(ctx, job.ID, model.BackfillProgress{
		Status:       nextStatus,
		FromHeight:   job.FromHeight,
		ToHeight:     job.ToHeight,
		PageKey:      nextCursor,
		ScannedDelta: 1,
		// 仅累计数据库真实新增的转账行数（跳过的重复记录不计入）。
		// Only count rows actually inserted into storage (duplicates skipped are excluded).
		InsertedDelta: inserted,
	})
}

// classifyCategory 将各链资产类别统一映射为平台 TransferType 与 chain_token.token_type。
// classifyCategory maps chain-specific category labels into unified transfer and token types.
func classifyCategory(chainType model.ChainType, category string) (model.TransferType, string) {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "external", "internal", "native", "trx", "sol":
		return model.TransferTypeNative, "NATIVE"
	case "erc721", "nft":
		return model.TransferTypeNFT, "ERC721"
	case "trc20":
		return model.TransferTypeToken, "TRC20"
	case "spl":
		return model.TransferTypeToken, "SPL"
	default:
		if chainType == model.ChainTypeTRON {
			return model.TransferTypeToken, "TRC20"
		}
		if chainType == model.ChainTypeSolana {
			return model.TransferTypeToken, "SPL"
		}
		return model.TransferTypeToken, "ERC20"
	}
}

// failJob 将任务状态标记为 failed 并记录脱敏错误摘要。
// failJob marks the job failed and stores the error summary.
func (w *Worker) failJob(ctx context.Context, job *model.BackfillJob, err error) error {
	_ = w.store.UpdateBackfillProgress(ctx, job.ID, model.BackfillProgress{
		Status:        model.BackfillStatusFailed,
		FromHeight:    job.FromHeight,
		ToHeight:      job.ToHeight,
		CurrentHeight: job.CurrentHeight,
		PageKey:       job.PageKey,
		LastError:     err.Error(),
	})
	return err
}

// encodeProviderCursor 编码 (地址序号, from/to, 原始游标)。
// encodeProviderCursor packs address index, direction, and raw pagination cursor.
func encodeProviderCursor(addrIdx int, dir, pageKey string) string {
	return fmt.Sprintf("%d:%s:%s", addrIdx, dir, pageKey)
}

// decodeProviderCursor 解析断点续补游标；空串默认从第 0 个地址的 from 方向开始。
// decodeProviderCursor parses the packed cursor, defaulting to 0:from:.
func decodeProviderCursor(cursor string) (int, string, string) {
	if cursor == "" {
		return 0, "from", ""
	}
	parts := strings.SplitN(cursor, ":", 3)
	if len(parts) < 2 {
		return 0, "from", ""
	}
	idx, err := strconv.Atoi(parts[0])
	if err != nil || idx < 0 {
		idx = 0
	}
	dir := parts[1]
	if dir != "from" && dir != "to" {
		dir = "from"
	}
	pageKey := ""
	if len(parts) == 3 {
		pageKey = parts[2]
	}
	return idx, dir, pageKey
}
