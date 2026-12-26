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

// AlchemyTransfer 描述 Alchemy 历史转账单条记录（解耦 engine 与 chains/evm）。
// AlchemyTransfer is the engine-level view of a historical transfer returned by Alchemy.
type AlchemyTransfer struct {
	// 区块高度。
	// Block height.
	BlockHeight uint64
	// 交易哈希。
	// Transaction hash.
	TxHash string
	// 唯一事件定位键（保证幂等）。
	// Deterministic unique ID for idempotency.
	UniqueID string
	// 转出方地址。
	// Sender address.
	From string
	// 接收方地址。
	// Recipient address.
	To string
	// 类别（external / internal / erc20 / erc721）。
	// Transfer category.
	Category string
	// 代币合约地址（原生币为 "NATIVE"）。
	// Token address or "NATIVE".
	TokenAddress string
	// 代币符号（可选）。
	// Optional token symbol.
	Symbol string
	// 小数位（可选）。
	// Optional decimals.
	Decimals int
	// 精确大整数金额（最小单位）。
	// Exact base-unit amount.
	AmountRaw string
	// 出块时间戳（Unix 秒）。
	// Block timestamp in Unix seconds.
	Timestamp uint64
}

// AlchemyPage 封装单页 Alchemy 查询结果与下一页游标。
// AlchemyPage holds one page of Alchemy historical transfers.
type AlchemyPage struct {
	// 当前页转账记录。
	// Transfers in this page.
	Transfers []AlchemyTransfer
	// 下一页游标（空表示结束）。
	// Continuation page key.
	PageKey string
}

// AlchemyClient 抽象 Alchemy 历史查询能力，便于单测注入 Mock。
// AlchemyClient abstracts paginated Alchemy history queries.
type AlchemyClient interface {
	FetchAssetTransfers(ctx context.Context, fromBlock, toBlock uint64, fromAddr, toAddr string, categories []string, pageKey string) (AlchemyPage, error)
}

// RPCHistoryScanner 抽象按地址集合与区块/时间区间执行标准 RPC 补扫的能力。
// RPCHistoryScanner abstracts standard RPC range scanning for historical backfill.
type RPCHistoryScanner interface {
	// LatestHeight 返回当前链最新区块高度。
	// LatestHeight returns the current head height.
	LatestHeight(ctx context.Context) (uint64, error)
	// ResolveTimeRange 将起止时间戳（Unix 秒）换算为区块高度区间。
	// ResolveTimeRange converts Unix timestamps to an inclusive block height range.
	ResolveTimeRange(ctx context.Context, head uint64, fromUnix, toUnix int64) (uint64, uint64, error)
	// FetchBlocks 批量获取指定区间的真实规范区块头（用于外键与防虚假 Reorg）。
	// FetchBlocks fetches canonical block headers for [fromHeight, toHeight].
	FetchBlocks(ctx context.Context, fromHeight, toHeight uint64) ([]model.RawBlock, error)
	// ScanRange 扫描 [fromHeight, toHeight] 并返回命中 addresses 且属于 categories 的解码记录。
	// ScanRange scans [fromHeight, toHeight] and returns decoded records matching addresses and categories.
	ScanRange(ctx context.Context, fromHeight, toHeight uint64, addresses, categories []string) ([]model.DecodedRecord, error)
}

// TokenMetaUpdater 抽象可选的代币元数据顺手回填能力。
// TokenMetaUpdater optionally persists token metadata discovered from Alchemy responses.
type TokenMetaUpdater interface {
	UpdateTokenMeta(ctx context.Context, chainNetworkID uint64, meta model.TokenMeta) error
}

// WorkerOptions 配置双模式历史回填 Worker 的轮询间隔与分片大小。
// WorkerOptions configures polling cadence and chunk sizing for backfill.Worker.
type WorkerOptions struct {
	// 所属链网络 ID。
	// Owning chain network ID.
	ChainNetworkID uint64
	// 空闲时检查新任务的轮询间隔（默认 5s）。
	// Polling interval when no jobs are active.
	Interval time.Duration
	// RPC 区间模式单轮处理区块数（默认 25 块）。
	// Blocks processed per rpc_range chunk.
	ChunkSize uint64
	// 结构化日志记录器。
	// Structured logger.
	Logger *slog.Logger
}

// Worker 执行 rpc_range 与 alchemy 两类独立历史回填任务（不修改主游标 indexer_cursor）。
// Worker executes standalone rpc_range and alchemy backfill jobs without touching indexer_cursor.
type Worker struct {
	// 回填任务与无游标幂等落库存储。
	// Backfill store backend.
	store ports.BackfillStore
	// 标准 RPC 区间补扫器。
	// Standard RPC range scanner.
	rpcScanner RPCHistoryScanner
	// 可选 Alchemy 历史查询客户端（未配置密钥时为 nil）。
	// Optional Alchemy history API client.
	alchemy AlchemyClient
	// 可选代币元数据回填接口。
	// Optional token metadata updater.
	tokenUpdater TokenMetaUpdater
	// 运行参数配置。
	// Worker options.
	opts WorkerOptions
}

// NewWorker 创建双模式历史回填后台 Worker。
// NewWorker constructs a dual-mode historical backfill worker.
func NewWorker(
	store ports.BackfillStore,
	rpcScanner RPCHistoryScanner,
	alchemy AlchemyClient,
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
		alchemy:      alchemy,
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

	switch job.Mode {
	case model.BackfillModeRPCRange:
		return true, w.stepRPCRange(ctx, job)
	case model.BackfillModeAlchemy:
		return true, w.stepAlchemy(ctx, job)
	default:
		return true, w.failJob(ctx, job, fmt.Errorf("unsupported backfill mode %q", job.Mode))
	}
}

// stepRPCRange 执行标准 RPC 区间回填的单个区块分片（支持按时间自动换算起止高度）。
// stepRPCRange advances an rpc_range job by one block chunk.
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
		taskKey = "backfill"
	}
	var commits []model.TaskCommit
	if len(records) > 0 {
		commits = []model.TaskCommit{{TaskKey: taskKey, Records: records}}
	}
	if err := w.store.SaveBackfillBatch(ctx, job.ChainNetworkID, blocks, commits); err != nil {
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
		InsertedDelta: uint64(len(records)),
	})
}

// stepAlchemy 执行 Alchemy 精准全历史回填的单个分页请求（编码游标支持多地址 × from/to 断点续补）。
// stepAlchemy advances an alchemy job by one paginated API call across addresses and directions.
func (w *Worker) stepAlchemy(ctx context.Context, job *model.BackfillJob) error {
	if w.alchemy == nil {
		return w.failJob(ctx, job, fmt.Errorf("alchemy history API not configured (set ALCHEMY_*_RPC_URL env var)"))
	}
	if len(job.Addresses) == 0 {
		return w.failJob(ctx, job, fmt.Errorf("backfill addresses must not be empty"))
	}

	addrIdx, dir, rawPageKey := decodeAlchemyCursor(job.PageKey)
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

	page, err := w.alchemy.FetchAssetTransfers(ctx, job.FromHeight, job.ToHeight, fromAddr, toAddr, job.Categories, rawPageKey)
	if err != nil {
		return w.failJob(ctx, job, fmt.Errorf("alchemy query (%s %s): %w", dir, addr, err))
	}

	if latest, err := w.store.GetBackfillJob(ctx, job.ChainNetworkID, job.ID); err == nil && latest.Status == model.BackfillStatusCancelled {
		return nil
	}

	// 为该页涉及的每个去重高度补拉真实规范区块头，确保外键有效且绝不污染 Reorg 检测。
	// Fetch real canonical headers for unique heights in this page so chain_block never gets synthetic hashes.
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
			hash := fmt.Sprintf("alchemy:%d", h)
			blocks = append(blocks, model.RawBlock{
				ChainNetworkID: job.ChainNetworkID,
				ChainType:      model.ChainTypeEVM,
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
		transferType := model.TransferTypeToken
		decName := "alchemy_erc20"
		switch tr.Category {
		case "external", "internal":
			transferType = model.TransferTypeNative
			decName = "alchemy_" + tr.Category
		case "erc721":
			transferType = model.TransferTypeNFT
			decName = "alchemy_erc721"
		}
		records = append(records, model.DecodedRecord{
			Kind:       decName,
			DecoderKey: "evm/" + decName + "@v1",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: job.ChainNetworkID,
				BlockHeight:    tr.BlockHeight,
				BlockHash:      blockHashByHeight[tr.BlockHeight],
				TxHash:         tr.TxHash,
				EventIndex:     tr.UniqueID,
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
			tt := "ERC20"
			if transferType == model.TransferTypeNative {
				tt = "NATIVE"
			} else if transferType == model.TransferTypeNFT {
				tt = "ERC721"
			}
			_ = w.tokenUpdater.UpdateTokenMeta(ctx, job.ChainNetworkID, model.TokenMeta{
				ContractAddress: tr.TokenAddress,
				Symbol:          tr.Symbol,
				Name:            tr.Symbol,
				Decimals:        tr.Decimals,
				TokenType:       tt,
			})
		}
	}

	taskKey := job.TaskKey
	if taskKey == "" {
		taskKey = "backfill_alchemy"
	}
	var commits []model.TaskCommit
	if len(records) > 0 {
		commits = []model.TaskCommit{{TaskKey: taskKey, Records: records}}
	}
	if err := w.store.SaveBackfillBatch(ctx, job.ChainNetworkID, blocks, commits); err != nil {
		return w.failJob(ctx, job, fmt.Errorf("save alchemy batch: %w", err))
	}

	// 计算下一游标：有 pageKey 继续本方向；否则 from -> to -> 下一个地址 -> completed。
	// Compute next cursor across pageKey -> direction -> address -> completed.
	nextStatus := model.BackfillStatusRunning
	nextCursor := ""
	switch {
	case page.PageKey != "":
		nextCursor = encodeAlchemyCursor(addrIdx, dir, page.PageKey)
	case dir == "from":
		nextCursor = encodeAlchemyCursor(addrIdx, "to", "")
	case addrIdx+1 < len(job.Addresses):
		nextCursor = encodeAlchemyCursor(addrIdx+1, "from", "")
	default:
		nextStatus = model.BackfillStatusCompleted
	}
	return w.store.UpdateBackfillProgress(ctx, job.ID, model.BackfillProgress{
		Status:        nextStatus,
		FromHeight:    job.FromHeight,
		ToHeight:      job.ToHeight,
		PageKey:       nextCursor,
		ScannedDelta:  1,
		InsertedDelta: uint64(len(records)),
	})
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

// encodeAlchemyCursor 编码 (地址序号, from/to, 原始 pageKey)。
// encodeAlchemyCursor packs address index, direction, and raw Alchemy pageKey.
func encodeAlchemyCursor(addrIdx int, dir, pageKey string) string {
	return fmt.Sprintf("%d:%s:%s", addrIdx, dir, pageKey)
}

// decodeAlchemyCursor 解析断点续补游标；空串默认从第 0 个地址的 from 方向开始。
// decodeAlchemyCursor parses the packed Alchemy cursor, defaulting to 0:from:.
func decodeAlchemyCursor(cursor string) (int, string, string) {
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
