package runner

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
)

// Options 配置 Indexer 同步行为。
// Options configures Indexer sync behavior.
type Options struct {
	CursorName    string
	Contracts     []string
	StartBlock    uint64
	Confirmations uint64
	BatchSize     uint64
	PollInterval  time.Duration
	Logger        *slog.Logger
}

// Indexer 负责按确认数安全追块、检测 parentHash 分叉重组（Reorg）并原子回滚重扫。
// Indexer safely follows the chain with a confirmation lag, detects parentHash reorgs, and atomically rolls back and re-scans.
type Indexer struct {
	chain ports.ChainClient
	store ports.Store
	opts  Options
	log   *slog.Logger
}

// New 创建 Indexer 实例。
// New creates a new Indexer instance.
func New(chain ports.ChainClient, store ports.Store, opts Options) *Indexer {
	if opts.BatchSize == 0 {
		opts.BatchSize = 100
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 5 * time.Second
	}
	if opts.CursorName == "" {
		opts.CursorName = "sepolia-erc20"
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Indexer{
		chain: chain,
		store: store,
		opts:  opts,
		log:   logger,
	}
}

// Run 持续执行同步循环，直到 ctx 被取消。
// Run executes the continuous sync loop until ctx is canceled.
func (idx *Indexer) Run(ctx context.Context) error {
	for {
		synced, err := idx.SyncOnce(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			idx.log.Error("sync iteration failed", "err", err)
		}
		wait := idx.opts.PollInterval
		if synced > 0 && err == nil {
			// 追赶历史块时立即进入下一批，不空等 PollInterval
			// Proceed to the next batch immediately while catching up instead of waiting for PollInterval.
			wait = 10 * time.Millisecond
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

// SyncOnce 执行单次追块与 Reorg 检测，返回本轮新提交的区块数量。
// SyncOnce performs a single sync pass with reorg detection and returns the number of newly committed blocks.
func (idx *Indexer) SyncOnce(ctx context.Context) (uint64, error) {
	latest, err := idx.chain.LatestBlockNumber(ctx)
	if err != nil {
		return 0, fmt.Errorf("fetch latest block: %w", err)
	}
	if latest < idx.opts.Confirmations {
		return 0, nil
	}
	safeHead := latest - idx.opts.Confirmations

	cursor, err := idx.store.GetCursor(ctx, idx.opts.CursorName)
	if err != nil {
		return 0, fmt.Errorf("get cursor: %w", err)
	}

	var fromBlock uint64
	if cursor != nil {
		// 核心步骤 1：每次续扫前先校验上次已提交区块的哈希是否仍在规范链上
		// Core step 1: Before resuming, verify that the last committed block hash is still on the canonical chain.
		if err := idx.checkAndRollbackReorg(ctx, cursor); err != nil {
			return 0, err
		}
		cursor, err = idx.store.GetCursor(ctx, idx.opts.CursorName)
		if err != nil {
			return 0, err
		}
		if cursor != nil {
			fromBlock = cursor.LastBlock + 1
		} else {
			fromBlock = idx.opts.StartBlock
		}
	} else {
		if idx.opts.StartBlock > 0 {
			fromBlock = idx.opts.StartBlock
		} else {
			fromBlock = safeHead
		}
	}

	if fromBlock > safeHead {
		return 0, nil
	}
	toBlock := fromBlock + idx.opts.BatchSize - 1
	if toBlock > safeHead {
		toBlock = safeHead
	}

	// 核心步骤 2：拉取批次区块头并逐块校验 parentHash 连续性
	// Core step 2: Fetch batch block headers and verify parentHash continuity block by block.
	blocks := make([]model.Block, 0, toBlock-fromBlock+1)
	for num := fromBlock; num <= toBlock; num++ {
		b, err := idx.chain.BlockByNumber(ctx, num)
		if err != nil {
			return 0, fmt.Errorf("fetch block %d: %w", num, err)
		}
		if len(blocks) > 0 {
			prev := blocks[len(blocks)-1]
			if b.ParentHash != prev.Hash {
				return 0, fmt.Errorf("chain moved mid-batch between %d (%s) and %d (parent %s); retrying",
					prev.Number, prev.Hash, b.Number, b.ParentHash)
			}
		} else if cursor != nil && b.ParentHash != cursor.LastHash {
			idx.log.Warn("parent hash mismatch at batch start, triggering rollback",
				"block", num, "expectedParent", cursor.LastHash, "actualParent", b.ParentHash)
			if err := idx.store.RollbackFrom(ctx, idx.opts.CursorName, cursor.LastBlock); err != nil {
				return 0, fmt.Errorf("rollback block %d: %w", cursor.LastBlock, err)
			}
			return 0, nil
		}
		blocks = append(blocks, *b)
	}

	// 核心步骤 3：批量拉取 ERC-20 Transfer 事件并原子落库
	// Core step 3: Fetch ERC-20 Transfer events for the batch and persist them atomically.
	events, err := idx.chain.FetchTransfers(ctx, fromBlock, toBlock, idx.opts.Contracts)
	if err != nil {
		return 0, fmt.Errorf("fetch transfers [%d,%d]: %w", fromBlock, toBlock, err)
	}

	if err := idx.store.SaveBatch(ctx, idx.opts.CursorName, blocks, events, 0); err != nil {
		return 0, fmt.Errorf("save batch [%d,%d]: %w", fromBlock, toBlock, err)
	}

	idx.log.Info("indexed batch", "from", fromBlock, "to", toBlock, "blocks", len(blocks), "transfers", len(events))
	return uint64(len(blocks)), nil
}

// checkAndRollbackReorg 从游标最新块向上回溯，找到与规范链重新对齐的公共祖先，并原子删除分叉尾部。
// checkAndRollbackReorg walks backward from the cursor tip to find the common ancestor on the canonical chain and atomically deletes the forked suffix.
func (idx *Indexer) checkAndRollbackReorg(ctx context.Context, cursor *model.SyncCursor) error {
	tip := cursor.LastBlock
	local, err := idx.store.GetBlock(ctx, tip)
	if err != nil || local == nil {
		return err
	}
	remote, err := idx.chain.BlockByNumber(ctx, tip)
	if err != nil {
		return fmt.Errorf("verify tip block %d: %w", tip, err)
	}
	if remote.Hash == local.Hash {
		return nil
	}

	// 向上查找共同祖先高度
	// Walk backward to locate the common ancestor height.
	forkBlock := tip
	for forkBlock > 0 {
		prevNum := forkBlock - 1
		prevLocal, err := idx.store.GetBlock(ctx, prevNum)
		if err != nil {
			return err
		}
		if prevLocal == nil {
			break
		}
		prevRemote, err := idx.chain.BlockByNumber(ctx, prevNum)
		if err != nil {
			return err
		}
		if prevRemote.Hash == prevLocal.Hash {
			break
		}
		forkBlock = prevNum
	}

	idx.log.Warn("reorg detected; rolling back forked suffix", "fromBlock", forkBlock, "oldTip", tip)
	return idx.store.RollbackFrom(ctx, idx.opts.CursorName, forkBlock)
}
