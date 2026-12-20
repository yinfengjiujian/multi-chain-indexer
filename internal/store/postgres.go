package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yinfengjiujian/eth-event-indexer/internal/domain"
)

//go:embed migrations/001_init.sql
var initMigrationSQL string

// PostgresStore 基于 pgx/v5 实现事务原子写入、幂等去重与 ON DELETE CASCADE 分叉回滚。
// PostgresStore uses pgx/v5 for atomic transactional writes, idempotent deduplication, and ON DELETE CASCADE reorg rollbacks.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore 建立连接池并自动执行幂等建表迁移。
// NewPostgresStore opens a connection pool and automatically applies the idempotent schema migration.
func NewPostgresStore(ctx context.Context, dsn string) (*PostgresStore, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	if _, err := pool.Exec(ctx, initMigrationSQL); err != nil {
		pool.Close()
		return nil, fmt.Errorf("apply init migration: %w", err)
	}
	return &PostgresStore{pool: pool}, nil
}

// GetCursor 从 sync_cursors 表读取指定名称的游标；未找到时返回 (nil, nil)。
// GetCursor loads the cursor for the given name from sync_cursors, returning (nil, nil) if not found.
func (p *PostgresStore) GetCursor(ctx context.Context, name string) (*domain.SyncCursor, error) {
	var c domain.SyncCursor
	var lastBlock, reorgs int64
	err := p.pool.QueryRow(ctx,
		`SELECT name, last_block, last_hash, reorg_events FROM sync_cursors WHERE name = $1`,
		name,
	).Scan(&c.Name, &lastBlock, &c.LastHash, &reorgs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.LastBlock = uint64(lastBlock)
	c.ReorgEvents = uint64(reorgs)
	return &c, nil
}

// GetBlock 从 blocks 表读取指定高度的区块摘要；未找到时返回 (nil, nil)。
// GetBlock loads the block summary at the given height from blocks, returning (nil, nil) if not found.
func (p *PostgresStore) GetBlock(ctx context.Context, number uint64) (*domain.Block, error) {
	var b domain.Block
	var num, ts int64
	err := p.pool.QueryRow(ctx,
		`SELECT number, hash, parent_hash, timestamp FROM blocks WHERE number = $1`,
		int64(number),
	).Scan(&num, &b.Hash, &b.ParentHash, &ts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b.Number = uint64(num)
	b.Timestamp = uint64(ts)
	return &b, nil
}

// SaveBatch 在单个事务内 upsert 区块、幂等插入转账事件并更新同步游标。
// SaveBatch upserts blocks, idempotently inserts transfer events, and updates the sync cursor in a single transaction.
func (p *PostgresStore) SaveBatch(ctx context.Context, cursorName string, blocks []domain.Block, events []domain.TransferEvent, reorgDelta uint64) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, b := range blocks {
		if _, err := tx.Exec(ctx,
			`INSERT INTO blocks (number, hash, parent_hash, timestamp)
			 VALUES ($1, $2, $3, $4)
			 ON CONFLICT (number) DO UPDATE
			 SET hash = EXCLUDED.hash, parent_hash = EXCLUDED.parent_hash, timestamp = EXCLUDED.timestamp`,
			int64(b.Number), b.Hash, b.ParentHash, int64(b.Timestamp),
		); err != nil {
			return fmt.Errorf("upsert block %d: %w", b.Number, err)
		}
	}

	for _, ev := range events {
		amountStr := ev.AmountRaw
		if ev.Amount != nil {
			amountStr = ev.Amount.String()
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO erc20_transfers
			 (block_number, block_hash, tx_hash, tx_index, log_index, token, from_addr, to_addr, amount_raw)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			 ON CONFLICT (block_number, log_index) DO NOTHING`,
			int64(ev.BlockNumber), ev.BlockHash, ev.TxHash, int32(ev.TxIndex), int32(ev.LogIndex),
			strings.ToLower(ev.Token), strings.ToLower(ev.From), strings.ToLower(ev.To), amountStr,
		); err != nil {
			return fmt.Errorf("insert transfer block=%d log=%d: %w", ev.BlockNumber, ev.LogIndex, err)
		}
	}

	if len(blocks) > 0 {
		last := blocks[len(blocks)-1]
		if _, err := tx.Exec(ctx,
			`INSERT INTO sync_cursors (name, last_block, last_hash, reorg_events, updated_at)
			 VALUES ($1, $2, $3, $4, NOW())
			 ON CONFLICT (name) DO UPDATE
			 SET last_block = EXCLUDED.last_block,
			     last_hash = EXCLUDED.last_hash,
			     reorg_events = sync_cursors.reorg_events + EXCLUDED.reorg_events,
			     updated_at = NOW()`,
			cursorName, int64(last.Number), last.Hash, int64(reorgDelta),
		); err != nil {
			return fmt.Errorf("update cursor %s: %w", cursorName, err)
		}
	}

	return tx.Commit(ctx)
}

// RollbackFrom 在单个事务内删除高度 >= fromBlock 的区块（级联清理事件）并回退游标。
// RollbackFrom deletes blocks >= fromBlock (cascading event deletions) and rewinds the cursor in a single transaction.
func (p *PostgresStore) RollbackFrom(ctx context.Context, cursorName string, fromBlock uint64) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// ON DELETE CASCADE 会自动清理 erc20_transfers 中对应分叉块的全部事件记录
	// ON DELETE CASCADE automatically removes all erc20_transfers rows belonging to the rolled-back blocks.
	if _, err := tx.Exec(ctx, `DELETE FROM blocks WHERE number >= $1`, int64(fromBlock)); err != nil {
		return fmt.Errorf("delete blocks >= %d: %w", fromBlock, err)
	}

	if fromBlock == 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM sync_cursors WHERE name = $1`, cursorName); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}

	prevNum := int64(fromBlock - 1)
	var prevHash string
	err = tx.QueryRow(ctx, `SELECT hash FROM blocks WHERE number = $1`, prevNum).Scan(&prevHash)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, delErr := tx.Exec(ctx, `DELETE FROM sync_cursors WHERE name = $1`, cursorName); delErr != nil {
			return delErr
		}
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx,
		`UPDATE sync_cursors
		 SET last_block = $2, last_hash = $3, reorg_events = reorg_events + 1, updated_at = NOW()
		 WHERE name = $1`,
		cursorName, prevNum, prevHash,
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListTransfers 从 erc20_transfers 表按条件筛选，并按区块高度与日志序号倒序分页查询。
// ListTransfers queries erc20_transfers with optional filters, ordered by block number and log index descending with pagination.
func (p *PostgresStore) ListTransfers(ctx context.Context, filter domain.TransferFilter) ([]domain.TransferEvent, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	var conds []string
	var args []any
	if token := strings.ToLower(strings.TrimSpace(filter.Token)); token != "" {
		args = append(args, token)
		conds = append(conds, fmt.Sprintf("token = $%d", len(args)))
	}
	if addr := strings.ToLower(strings.TrimSpace(filter.Address)); addr != "" {
		args = append(args, addr)
		idx := len(args)
		conds = append(conds, fmt.Sprintf("(from_addr = $%d OR to_addr = $%d)", idx, idx))
	}

	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit, offset)
	query := fmt.Sprintf(
		`SELECT block_number, block_hash, tx_hash, tx_index, log_index, token, from_addr, to_addr, amount_raw::text
		 FROM erc20_transfers %s
		 ORDER BY block_number DESC, log_index DESC
		 LIMIT $%d OFFSET $%d`,
		where, len(args)-1, len(args),
	)

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.TransferEvent, 0)
	for rows.Next() {
		var ev domain.TransferEvent
		var blockNum int64
		var txIdx, logIdx int32
		if err := rows.Scan(&blockNum, &ev.BlockHash, &ev.TxHash, &txIdx, &logIdx, &ev.Token, &ev.From, &ev.To, &ev.AmountRaw); err != nil {
			return nil, err
		}
		ev.BlockNumber = uint64(blockNum)
		ev.TxIndex = uint(txIdx)
		ev.LogIndex = uint(logIdx)
		if v, ok := new(big.Int).SetString(ev.AmountRaw, 10); ok {
			ev.Amount = v
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// Stats 统计 blocks 表与 erc20_transfers 表中的总记录数。
// Stats returns total row counts from blocks and erc20_transfers.
func (p *PostgresStore) Stats(ctx context.Context) (int64, int64, error) {
	var blocks, transfers int64
	if err := p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM blocks`).Scan(&blocks); err != nil {
		return 0, 0, err
	}
	if err := p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM erc20_transfers`).Scan(&transfers); err != nil {
		return 0, 0, err
	}
	return blocks, transfers, nil
}

// Close 关闭底层的 PostgreSQL 连接池。
// Close closes the underlying PostgreSQL connection pool.
func (p *PostgresStore) Close() error {
	p.pool.Close()
	return nil
}
