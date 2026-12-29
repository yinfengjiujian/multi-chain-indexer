package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/migrations"
)

// 编译期断言，确保 IngestPostgresStore 完整实现 ports.IngestStore 与 ports.QueryStore 接口。
// Compile-time checks ensuring IngestPostgresStore implements ports.IngestStore and ports.QueryStore.
var (
	_ ports.IngestStore = (*IngestPostgresStore)(nil)
	_ ports.QueryStore  = (*IngestPostgresStore)(nil)
)

// IngestPostgresStore 基于 V2 多链核心表实现原子批量写入、防混库校验与 ON DELETE CASCADE 分叉回滚。
// IngestPostgresStore implements runner.IngestStore against the V2 multi-chain core schema.
type IngestPostgresStore struct {
	// pgx 连接池句柄（底层管理并发数据库连接复用）。
	// Underlying pgxpool connection pool.
	pool *pgxpool.Pool
}

// NewIngestPostgresStore 建立连接池并自动执行 V2 幂等建表脚本 migrations.CoreV2SQL。
// NewIngestPostgresStore opens a pool and applies the idempotent V2 core schema migration.
func NewIngestPostgresStore(ctx context.Context, dsn string) (*IngestPostgresStore, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	if _, err := migrations.ApplyAll(ctx, pgMigrationExecutor{pool: pool}); err != nil {
		pool.Close()
		return nil, fmt.Errorf("apply versioned migrations: %w", err)
	}
	return &IngestPostgresStore{pool: pool}, nil
}

// pgMigrationExecutor 将 pgxpool.Pool 适配为 migrations.Executor（基于 schema_migrations 版本表）。
// pgMigrationExecutor adapts pgxpool.Pool to migrations.Executor backed by schema_migrations.
type pgMigrationExecutor struct {
	pool *pgxpool.Pool
}

// Exec 执行单条迁移 DDL SQL。
// Exec runs a migration SQL statement against PostgreSQL.
func (e pgMigrationExecutor) Exec(ctx context.Context, sql string) error {
	_, err := e.pool.Exec(ctx, sql)
	return err
}

// AppliedVersions 查询已执行完成的迁移脚本文件名集合。
// AppliedVersions returns the set of already-applied migration filenames.
func (e pgMigrationExecutor) AppliedVersions(ctx context.Context) (map[string]bool, error) {
	rows, err := e.pool.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out[v] = true
	}
	return out, rows.Err()
}

// MarkApplied 幂等登记已执行完成的迁移版本。
// MarkApplied records an applied migration version idempotently.
func (e pgMigrationExecutor) MarkApplied(ctx context.Context, version string) error {
	_, err := e.pool.Exec(ctx,
		`INSERT INTO schema_migrations (version) VALUES ($1) ON CONFLICT (version) DO NOTHING`,
		version,
	)
	return err
}

// EnsureNetwork 注册或校验 chain_network 记录；若已存在但 chain_id 或 genesis_hash 冲突则报错阻断启动。
// EnsureNetwork registers or verifies a chain_network row, returning ErrNetworkMismatch on identity conflict.
func (p *IngestPostgresStore) EnsureNetwork(ctx context.Context, ident model.NetworkIdentity) (uint64, error) {
	var id int64
	var storedChainID, storedGenesis string
	err := p.pool.QueryRow(ctx,
		`INSERT INTO chain_network (chain_type, network, native_chain_id, genesis_hash)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (network) DO UPDATE SET network = EXCLUDED.network
		 RETURNING id, native_chain_id, genesis_hash`,
		string(ident.ChainType), ident.Network, ident.NativeChainID, strings.ToLower(ident.GenesisHash),
	).Scan(&id, &storedChainID, &storedGenesis)
	if err != nil {
		return 0, fmt.Errorf("ensure network %q: %w", ident.Network, err)
	}
	if storedChainID != ident.NativeChainID {
		return 0, fmt.Errorf("%w: network %q chain_id mismatch (db=%s rpc=%s)",
			coreerrors.ErrNetworkMismatch, ident.Network, storedChainID, ident.NativeChainID)
	}
	if storedGenesis != "" && ident.GenesisHash != "" && !strings.EqualFold(storedGenesis, ident.GenesisHash) {
		return 0, fmt.Errorf("%w: network %q genesis_hash mismatch (db=%s rpc=%s)",
			coreerrors.ErrNetworkMismatch, ident.Network, storedGenesis, ident.GenesisHash)
	}
	return uint64(id), nil
}

// SyncTasks 将配置文件中的任务声明幂等同步写入 indexer_task 表，便于在数据库直接查看每条链的任务配置。
// SyncTasks idempotently upserts task declarations from config into indexer_task for visibility and tracking.
func (p *IngestPostgresStore) SyncTasks(ctx context.Context, chainNetworkID uint64, tasks []model.TaskSpec) error {
	for _, t := range tasks {
		// 将 ScopeParams 序列化为 JSONB 字符串；空参数使用 "{}"。
		// Marshal ScopeParams into JSONB bytes, defaulting empty params to "{}".
		rawParams := []byte("{}")
		if len(t.ScopeParams) > 0 {
			encoded, err := json.Marshal(t.ScopeParams)
			if err != nil {
				return fmt.Errorf("marshal scope_params for task %q: %w", t.TaskKey, err)
			}
			rawParams = encoded
		}
		if _, err := p.pool.Exec(ctx,
			`INSERT INTO indexer_task
			 (chain_network_id, task_key, decoder_name, decoder_version, scope_name, scope_params, start_height, is_enabled, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, NOW())
			 ON CONFLICT (chain_network_id, task_key) DO UPDATE
			 SET decoder_name = EXCLUDED.decoder_name,
			     decoder_version = EXCLUDED.decoder_version,
			     scope_name = EXCLUDED.scope_name,
			     scope_params = EXCLUDED.scope_params,
			     start_height = EXCLUDED.start_height,
			     is_enabled = EXCLUDED.is_enabled,
			     updated_at = NOW()`,
			int64(chainNetworkID), t.TaskKey, t.DecoderName, t.DecoderVersion,
			t.ScopeName, string(rawParams), int64(t.StartHeight), t.Enabled,
		); err != nil {
			return fmt.Errorf("upsert indexer_task %q: %w", t.TaskKey, err)
		}
	}
	return nil
}

// AdvisoryLock 持有专属 PostgreSQL 连接以保持会话级建议锁有效，调用 Release 解锁并归还连接。
// AdvisoryLock holds a dedicated PostgreSQL connection to keep a session advisory lock active until Release is called.
type AdvisoryLock struct {
	// 单独从连接池借出并长期持有的专属连接（断连后 PG 会自动释放锁）。
	// Dedicated pool connection held for the lifetime of the advisory lock.
	conn *pgxpool.Conn
	// 由 networkLockKey 计算出的 63 位确定性锁 ID。
	// Deterministic 63-bit lock key derived via networkLockKey.
	key int64
}

// Release 释放会话级建议锁并将专属连接归还连接池。
// Release unlocks the session advisory lock and returns the dedicated connection to the pool.
func (l *AdvisoryLock) Release(ctx context.Context) error {
	if l == nil || l.conn == nil {
		return nil
	}
	conn := l.conn
	l.conn = nil
	_, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, l.key)
	conn.Release()
	return err
}

// AcquireAdvisoryLock 占用独立连接获取会话级建议锁，避免还回连接池后锁语义错乱。
// AcquireAdvisoryLock acquires a session advisory lock on a dedicated connection to prevent duplicate writers.
func (p *IngestPostgresStore) AcquireAdvisoryLock(ctx context.Context, lockKey int64) (*AdvisoryLock, error) {
	// 从连接池单独借出一条连接并长期持有，直到 Release 调用。
	// Borrow a dedicated connection from the pool and hold it until Release is called.
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var acquired bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&acquired); err != nil {
		conn.Release()
		return nil, err
	}
	if !acquired {
		conn.Release()
		return nil, coreerrors.ErrLockHeld
	}
	return &AdvisoryLock{conn: conn, key: lockKey}, nil
}

// GetNetworkCursor 读取指定链网络当前已提交的最小共同游标进度。
// GetNetworkCursor loads the committed tip height and hash for the given chain network.
func (p *IngestPostgresStore) GetNetworkCursor(ctx context.Context, chainNetworkID uint64) (uint64, string, bool, error) {
	return p.getCursor(ctx, chainNetworkID, nil)
}

// GetMountedCursor 仅在指定网络的挂载任务中选择最低已有游标。
// GetMountedCursor selects the lowest existing cursor among the mounted tasks on the network.
func (p *IngestPostgresStore) GetMountedCursor(ctx context.Context, chainNetworkID uint64, taskKeys []string) (uint64, string, bool, error) {
	if len(taskKeys) == 0 {
		return 0, "", false, nil
	}
	return p.getCursor(ctx, chainNetworkID, taskKeys)
}

// getCursor 按任务集合读取最低游标，nil 表示网络级查询不限制任务。
// getCursor loads the lowest cursor, using nil for an unfiltered network-level query.
func (p *IngestPostgresStore) getCursor(ctx context.Context, chainNetworkID uint64, taskKeys []string) (uint64, string, bool, error) {
	var h int64
	var hash string
	err := p.pool.QueryRow(ctx,
		`SELECT last_scanned_height, last_block_hash
		 FROM indexer_cursor
		 WHERE chain_network_id = $1 AND ($2::text[] IS NULL OR task_key = ANY($2))
		 ORDER BY last_scanned_height ASC, task_key ASC
		 LIMIT 1`,
		int64(chainNetworkID), taskKeys,
	).Scan(&h, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	return uint64(h), hash, true, nil
}

// GetRawBlock 读取指定链网络与高度的规范区块摘要；未找到时返回 (nil, nil)。
// GetRawBlock loads the canonical block summary at (chainNetworkID, height), returning (nil, nil) if absent.
func (p *IngestPostgresStore) GetRawBlock(ctx context.Context, chainNetworkID uint64, height uint64) (*model.RawBlock, error) {
	var rb model.RawBlock
	var h, ts int64
	var finality string
	err := p.pool.QueryRow(ctx,
		`SELECT block_number, block_hash, parent_hash, block_time, finality_status
		 FROM chain_block
		 WHERE chain_network_id = $1 AND block_number = $2 AND is_canonical = TRUE
		 LIMIT 1`,
		int64(chainNetworkID), int64(height),
	).Scan(&h, &rb.Hash, &rb.ParentHash, &ts, &finality)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rb.ChainNetworkID = chainNetworkID
	rb.Height = uint64(h)
	rb.Timestamp = uint64(ts)
	rb.Finality = model.FinalityStatus(finality)
	return &rb, nil
}

// SaveIngestBatch 在单个 PostgreSQL 事务内幂等写入区块、最小交易/代币记录、转账记录与任务游标。
// SaveIngestBatch atomically and idempotently persists blocks, tx/token rows, decoded transfers, and task cursors.
func (p *IngestPostgresStore) SaveIngestBatch(ctx context.Context, chainNetworkID uint64, blocks []model.RawBlock, commits []model.TaskCommit) error {
	_, err := p.saveBatch(ctx, chainNetworkID, blocks, commits, true)
	return err
}

// SaveBackfillBatch 在单事务内幂等写入历史回填记录并返回真实新增条数，绝不推进主游标 indexer_cursor。
// SaveBackfillBatch atomically persists backfill rows and returns inserted row count without modifying indexer_cursor.
func (p *IngestPostgresStore) SaveBackfillBatch(ctx context.Context, chainNetworkID uint64, blocks []model.RawBlock, commits []model.TaskCommit) (uint64, error) {
	return p.saveBatch(ctx, chainNetworkID, blocks, commits, false)
}

// saveBatch 共用原子幂等落库逻辑，由 updateCursor 控制是否更新 indexer_cursor，返回真实新增转账条数。
// saveBatch shares atomic idempotent persistence logic, updating indexer_cursor only when updateCursor is true and returning inserted row count.
func (p *IngestPostgresStore) saveBatch(ctx context.Context, chainNetworkID uint64, blocks []model.RawBlock, commits []model.TaskCommit, updateCursor bool) (uint64, error) {
	// 开启数据库事务（类似 Java @Transactional）。
	// Begin a database transaction (analogous to Spring @Transactional).
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	// defer 兜底回滚：中途任何一步报错返回都会自动 ROLLBACK；若 Commit 已成功则是空操作。
	// Always roll back on early return; Rollback is a no-op after a successful Commit.
	defer func() { _ = tx.Rollback(ctx) }()

	// 1) 读取本链家族类型（用于准确区分 ERC20 / TRC20 / SPL 等 token_type 标签）。
	// 1) Load chain family type once per batch to classify token_type accurately (ERC20 / TRC20 / SPL).
	var chainTypeStr string
	if err := tx.QueryRow(ctx, `SELECT chain_type FROM chain_network WHERE id = $1`, int64(chainNetworkID)).Scan(&chainTypeStr); err != nil {
		return 0, fmt.Errorf("load chain_type for network %d: %w", chainNetworkID, err)
	}
	chainType := model.ChainType(chainTypeStr)

	// 2) 写入规范区块并缓存 “高度 -> block_id” 映射，供下方交易/转账关联外键。
	// 2) Upsert canonical blocks and cache height -> block_id for foreign keys below.
	blockIDByHeight := make(map[uint64]int64, len(blocks))
	for _, b := range blocks {
		var blockID int64
		if err := tx.QueryRow(ctx,
			`INSERT INTO chain_block (chain_network_id, block_number, block_hash, parent_hash, block_time, is_canonical, finality_status)
			 VALUES ($1, $2, $3, $4, $5, TRUE, $6)
			 ON CONFLICT (chain_network_id, block_hash) DO UPDATE
			 SET is_canonical = TRUE, finality_status = EXCLUDED.finality_status
			 RETURNING id`,
			int64(chainNetworkID), int64(b.Height), b.Hash, b.ParentHash, int64(b.Timestamp), string(b.Finality),
		).Scan(&blockID); err != nil {
			return 0, fmt.Errorf("upsert chain_block %d: %w", b.Height, err)
		}
		blockIDByHeight[b.Height] = blockID
	}

	// 2) 遍历所有任务提交包，幂等写入交易、代币、转账记录与各自独立游标。
	// 2) Persist transactions, tokens, transfers, and independent cursors for each task commit.
	var insertedCount uint64
	var watchHookLoaded bool
	var watchedSet map[string]struct{}
	var transferEndpoints []int64
	source := "live"
	if !updateCursor {
		source = "backfill"
	}

	for _, c := range commits {
		for _, rec := range c.Records {
			tr := rec.Transfer
			if tr == nil {
				continue
			}
			// 优先从本批内存映射取 block_id；若未命中则回表查询规范块 ID。
			// Prefer the in-memory height -> block_id map; fall back to querying chain_block.
			blockID, ok := blockIDByHeight[tr.BlockHeight]
			if !ok {
				if err := tx.QueryRow(ctx,
					`SELECT id FROM chain_block WHERE chain_network_id = $1 AND block_number = $2 AND is_canonical = TRUE LIMIT 1`,
					int64(chainNetworkID), int64(tr.BlockHeight),
				).Scan(&blockID); err != nil {
					return 0, fmt.Errorf("resolve block_id for height %d: %w", tr.BlockHeight, err)
				}
			}

			// 幂等写入/获取 chain_transaction.id（相同网络+区块+tx_hash 不重复建行）。
			// Idempotently upsert chain_transaction and retrieve its ID.
			var txID int64
			if err := tx.QueryRow(ctx,
				`INSERT INTO chain_transaction (chain_network_id, block_id, block_number, tx_hash, transaction_index, status)
				 VALUES ($1, $2, $3, $4, $5, 'success')
				 ON CONFLICT (chain_network_id, block_id, tx_hash) DO UPDATE SET tx_hash = EXCLUDED.tx_hash
				 RETURNING id`,
				int64(chainNetworkID), blockID, int64(tr.BlockHeight), tr.TxHash, int32(tr.TxIndex),
			).Scan(&txID); err != nil {
				return 0, fmt.Errorf("upsert chain_transaction %s: %w", tr.TxHash, err)
			}

			// 幂等写入/获取 chain_token.id（相同网络+合约地址唯一；按链家族准确标记 ERC20 / TRC20 / SPL）。
			// Idempotently upsert chain_token and classify token_type by chain family.
			var tokenID int64
			if err := tx.QueryRow(ctx,
				`INSERT INTO chain_token (chain_network_id, contract_address, token_type)
				 VALUES ($1, $2, $3)
				 ON CONFLICT (chain_network_id, contract_address) DO UPDATE
				 SET token_type = EXCLUDED.token_type, updated_at = NOW()
				 RETURNING id`,
				int64(chainNetworkID), tr.TokenAddress, tokenTypeFromTransfer(chainType, tr.TransferType),
			).Scan(&tokenID); err != nil {
				return 0, fmt.Errorf("upsert chain_token %s: %w", tr.TokenAddress, err)
			}

			// 使用十进制整数字符串写入 PostgreSQL NUMERIC(78,0)，避免 uint256 精度丢失。
			// Persist exact uint256 amount as a decimal string into PostgreSQL NUMERIC(78,0).
			amountStr := "0"
			if tr.Amount != nil {
				amountStr = tr.Amount.String()
			}

			// EVM 只按事件位置去重；其他链暂时保留旧提供商定位符的内容匹配。
			// EVM uses only event identity; other chains retain legacy tuple matching for provider locators.
			if chainType != model.ChainTypeEVM {
				var existingID int64
				err := tx.QueryRow(ctx,
					`SELECT id FROM chain_transfer
					     WHERE chain_network_id = $1
					       AND transaction_id = $2
					       AND (
					           event_index = $3
					           OR (
					               ($9 OR event_index LIKE 'alc:%')
					               AND token_id = $4
					               AND from_address = $5
					               AND to_address = $6
					               AND amount = $7
					               AND transfer_type = $8
					           )
					       )
					     ORDER BY (event_index = $3) DESC, id LIMIT 1`,
					int64(chainNetworkID), txID, tr.EventIndex,
					tokenID, tr.FromAddress, tr.ToAddress, amountStr, string(tr.TransferType), strings.HasPrefix(tr.EventIndex, "alc:"),
				).Scan(&existingID)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return 0, fmt.Errorf("check global event dup %s#%s: %w", tr.TxHash, tr.EventIndex, err)
				}
				if err == nil {
					if err := linkTransferTask(ctx, tx, existingID, c.TaskKey); err != nil {
						return 0, err
					}
					continue
				}
			}

			// 依赖数据库唯一索引（含 uidx_chain_transfer_canonical_event）+ ON CONFLICT DO NOTHING 兜底并发竞态。
			// Rely on DB unique indexes (including uidx_chain_transfer_canonical_event) and ON CONFLICT DO NOTHING for race safety.
			var transferID int64
			err := tx.QueryRow(ctx,
				`INSERT INTO chain_transfer
				 (chain_network_id, block_id, block_number, transaction_id, tx_hash, token_id, task_key,
				  from_address, to_address, amount, transfer_type, event_index, decoder_name, decoder_version)
				 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
				 ON CONFLICT DO NOTHING RETURNING id`,
				int64(chainNetworkID), blockID, int64(tr.BlockHeight), txID, tr.TxHash, tokenID, c.TaskKey,
				tr.FromAddress, tr.ToAddress, amountStr, string(tr.TransferType), tr.EventIndex,
				tr.DecoderName, tr.DecoderVersion,
			).Scan(&transferID)
			inserted := err == nil
			if errors.Is(err, pgx.ErrNoRows) {
				err = tx.QueryRow(ctx, `SELECT id FROM chain_transfer
					WHERE chain_network_id = $1 AND transaction_id = $2 AND event_index = $3`,
					int64(chainNetworkID), txID, tr.EventIndex).Scan(&transferID)
			}
			if err != nil {
				return 0, fmt.Errorf("insert chain_transfer %s#%s: %w", tr.TxHash, tr.EventIndex, err)
			}
			if err := linkTransferTask(ctx, tx, transferID, c.TaskKey); err != nil {
				return 0, err
			}
			if !inserted {
				continue
			}
			insertedCount++

			// 仅对本次真正新入库的转账按需加载监听地址与 Webhook 端点，并在同一事务内自动入队。
			// Lazily load enabled watched addresses and webhook endpoints, enqueueing deliveries atomically for new transfers.
			if !watchHookLoaded {
				watchHookLoaded = true
				watchedSet, transferEndpoints, err = loadWatchedWebhookTargets(ctx, tx, chainNetworkID)
				if err != nil {
					return 0, err
				}
			}
			if len(watchedSet) > 0 && len(transferEndpoints) > 0 {
				matchedAddr := matchWatchedAddress(watchedSet, tr.FromAddress, tr.ToAddress)
				if matchedAddr != "" {
					if err := enqueueTransferWebhooks(ctx, tx, chainNetworkID, c.TaskKey, source, matchedAddr, amountStr, tr, transferID, transferEndpoints); err != nil {
						return 0, err
					}
				}
			}
		}

		// 3) 仅实时采集模式（updateCursor=true）推进任务主游标；历史回填绝不触碰 indexer_cursor。
		// 3) Advance indexer_cursor only for live ingest; historical backfills leave the live cursor untouched.
		if updateCursor {
			if _, err := tx.Exec(ctx,
				`INSERT INTO indexer_cursor (chain_network_id, task_key, last_scanned_height, last_block_hash, updated_at)
				 VALUES ($1, $2, $3, $4, NOW())
				 ON CONFLICT (chain_network_id, task_key) DO UPDATE
				 SET last_scanned_height = EXCLUDED.last_scanned_height,
				     last_block_hash = EXCLUDED.last_block_hash,
				     updated_at = NOW()`,
				int64(chainNetworkID), c.TaskKey, int64(c.LastBlock), c.LastHash,
			); err != nil {
				return 0, fmt.Errorf("update indexer_cursor %q: %w", c.TaskKey, err)
			}
		}
	}

	// 4) 提交事务，使区块、交易、代币、转账、Webhook 投递任务和游标对外部查询同时生效。
	// 4) Commit atomically so all rows, webhook deliveries, and cursor updates become visible together.
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return insertedCount, nil
}

// linkTransferTask 在当前写入事务内幂等记录一次任务命中。
// linkTransferTask idempotently records a task match in the current write transaction.
func linkTransferTask(ctx context.Context, tx pgx.Tx, transferID int64, taskKey string) error {
	_, err := tx.Exec(ctx, `INSERT INTO chain_transfer_task (transfer_id, task_key)
		VALUES ($1, $2) ON CONFLICT DO NOTHING`, transferID, taskKey)
	return err
}

// loadWatchedWebhookTargets 在事务内查询当前网络已启用的监听地址与订阅 transfer 的 Webhook 端点 ID。
// loadWatchedWebhookTargets loads enabled watched addresses and transfer-subscribed webhook endpoint IDs within tx.
func loadWatchedWebhookTargets(ctx context.Context, tx pgx.Tx, chainNetworkID uint64) (map[string]struct{}, []int64, error) {
	addrRows, err := tx.Query(ctx,
		`SELECT address FROM watched_address WHERE chain_network_id = $1 AND is_enabled = TRUE`,
		int64(chainNetworkID),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("load watched_address: %w", err)
	}
	watched := make(map[string]struct{})
	for addrRows.Next() {
		var addr string
		if err := addrRows.Scan(&addr); err != nil {
			addrRows.Close()
			return nil, nil, fmt.Errorf("scan watched_address: %w", err)
		}
		if norm := normalizeAdminAddr(addr); norm != "" {
			watched[norm] = struct{}{}
		}
	}
	addrRows.Close()
	if err := addrRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate watched_address: %w", err)
	}
	if len(watched) == 0 {
		return watched, nil, nil
	}

	// events 为空数组表示订阅全部事件，或包含 'transfer' 表示订阅转账事件。
	// Empty events array subscribes to all events; otherwise require 'transfer'.
	epRows, err := tx.Query(ctx,
		`SELECT id FROM webhook_endpoint
		 WHERE chain_network_id = $1
		   AND is_enabled = TRUE
		   AND (cardinality(events) = 0 OR 'transfer' = ANY(events))`,
		int64(chainNetworkID),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("load webhook_endpoint: %w", err)
	}
	var endpoints []int64
	for epRows.Next() {
		var id int64
		if err := epRows.Scan(&id); err != nil {
			epRows.Close()
			return nil, nil, fmt.Errorf("scan webhook_endpoint: %w", err)
		}
		endpoints = append(endpoints, id)
	}
	epRows.Close()
	if err := epRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate webhook_endpoint: %w", err)
	}
	return watched, endpoints, nil
}

// matchWatchedAddress 判断转账的发送方或接收方是否命中启用中的监听地址集合。
// matchWatchedAddress returns the first normalized address matching the watched set, or empty string.
func matchWatchedAddress(watched map[string]struct{}, fromAddr, toAddr string) string {
	if norm := normalizeAdminAddr(fromAddr); norm != "" {
		if _, ok := watched[norm]; ok {
			return norm
		}
	}
	if norm := normalizeAdminAddr(toAddr); norm != "" {
		if _, ok := watched[norm]; ok {
			return norm
		}
	}
	return ""
}

// enqueueTransferWebhooks 在同一数据库事务内为命中的转账幂等插入 pending 状态的 webhook_delivery 记录。
// enqueueTransferWebhooks idempotently inserts pending webhook_delivery rows for a matched transfer within tx.
func enqueueTransferWebhooks(
	ctx context.Context,
	tx pgx.Tx,
	chainNetworkID uint64,
	taskKey string,
	source string,
	matchedAddr string,
	amountStr string,
	tr *model.DecodedTransfer,
	transferID int64,
	endpointIDs []int64,
) error {
	eventID := fmt.Sprintf("%d:%s:%s:%d", chainNetworkID, tr.TxHash, tr.EventIndex, transferID)
	payloadBytes, err := json.Marshal(map[string]any{
		"eventType":      "transfer",
		"eventId":        eventID,
		"source":         source,
		"chainNetworkId": chainNetworkID,
		"taskKey":        taskKey,
		"blockHeight":    tr.BlockHeight,
		"txHash":         tr.TxHash,
		"eventIndex":     tr.EventIndex,
		"transferType":   string(tr.TransferType),
		"tokenAddress":   tr.TokenAddress,
		"fromAddress":    tr.FromAddress,
		"toAddress":      tr.ToAddress,
		"amount":         amountStr,
		"matchedAddress": matchedAddr,
		"decoderName":    tr.DecoderName,
		"decoderVersion": tr.DecoderVersion,
	})
	if err != nil {
		return fmt.Errorf("marshal webhook payload %s: %w", eventID, err)
	}
	for _, epID := range endpointIDs {
		if _, err := tx.Exec(ctx,
			`INSERT INTO webhook_delivery (endpoint_id, chain_network_id, task_key, event_id, payload, transfer_id)
			 VALUES ($1, $2, $3, $4, $5::jsonb, $6)`,
			epID, int64(chainNetworkID), taskKey, eventID, string(payloadBytes), transferID,
		); err != nil {
			return fmt.Errorf("enqueue webhook_delivery ep=%d event=%s: %w", epID, eventID, err)
		}
	}
	return nil
}

// RollbackNetworkFrom 删除指定链网络高度 >= fromHeight 的区块（级联清理交易与转账）并回退游标。
// RollbackNetworkFrom deletes blocks >= fromHeight (cascading tx/transfer cleanup) and rewinds cursors.
func (p *IngestPostgresStore) RollbackNetworkFrom(ctx context.Context, chainNetworkID uint64, fromHeight uint64) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`DELETE FROM chain_block WHERE chain_network_id = $1 AND block_number >= $2`,
		int64(chainNetworkID), int64(fromHeight),
	); err != nil {
		return fmt.Errorf("delete chain_block >= %d: %w", fromHeight, err)
	}

	if fromHeight == 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM indexer_cursor WHERE chain_network_id = $1`, int64(chainNetworkID)); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}

	var prevHash string
	err = tx.QueryRow(ctx,
		`SELECT block_hash FROM chain_block WHERE chain_network_id = $1 AND block_number = $2 AND is_canonical = TRUE LIMIT 1`,
		int64(chainNetworkID), int64(fromHeight-1),
	).Scan(&prevHash)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, delErr := tx.Exec(ctx, `DELETE FROM indexer_cursor WHERE chain_network_id = $1 AND last_scanned_height >= $2`, int64(chainNetworkID), int64(fromHeight)); delErr != nil {
			return delErr
		}
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx,
		`UPDATE indexer_cursor
		 SET last_scanned_height = $2, last_block_hash = $3, reorg_events = reorg_events + 1, updated_at = NOW()
		 WHERE chain_network_id = $1 AND last_scanned_height > $2`,
		int64(chainNetworkID), int64(fromHeight-1), prevHash,
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListDecodedTransfers 按 (block_number DESC, id DESC) 执行 Keyset 游标分页查询。
// ListDecodedTransfers runs keyset-paginated queries against chain_transfer ordered by (block_number DESC, id DESC).
func (p *IngestPostgresStore) ListDecodedTransfers(ctx context.Context, filter model.DecodedTransferFilter) ([]model.StoredTransfer, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	conds := []string{"ct.chain_network_id = $1"}
	args := []any{int64(filter.ChainNetworkID)}
	if filter.TaskKey != "" {
		args = append(args, filter.TaskKey)
		conds = append(conds, fmt.Sprintf("EXISTS (SELECT 1 FROM chain_transfer_task m WHERE m.transfer_id = ct.id AND m.task_key = $%d)", len(args)))
	}
	if filter.TokenAddress != "" {
		args = append(args, filter.TokenAddress)
		conds = append(conds, fmt.Sprintf("tk.contract_address = $%d", len(args)))
	}
	if filter.Address != "" {
		args = append(args, filter.Address)
		idx := len(args)
		conds = append(conds, fmt.Sprintf("(ct.from_address = $%d OR ct.to_address = $%d)", idx, idx))
	}
	if filter.HasCursor {
		args = append(args, int64(filter.CursorBlock), filter.CursorID)
		conds = append(conds, fmt.Sprintf("(ct.block_number, ct.id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	args = append(args, limit)
	query := fmt.Sprintf(
		`SELECT ct.id, ct.task_key, ct.block_number, ct.tx_hash, tk.contract_address, tk.symbol, tk.decimals,
		        ct.from_address, ct.to_address, ct.amount::text, ct.transfer_type, ct.event_index,
		        ct.decoder_name, ct.decoder_version,
		        ARRAY(SELECT m.task_key FROM chain_transfer_task m WHERE m.transfer_id = ct.id ORDER BY m.task_key COLLATE "C")
		 FROM chain_transfer ct
		 JOIN chain_token tk ON tk.id = ct.token_id
		 WHERE %s
		 ORDER BY ct.block_number DESC, ct.id DESC
		 LIMIT $%d`,
		strings.Join(conds, " AND "), len(args),
	)

	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.StoredTransfer
	for rows.Next() {
		var rowID, blockNum int64
		var taskKey, amountRaw, transferType string
		var taskKeys []string
		tr := model.DecodedTransfer{ChainNetworkID: filter.ChainNetworkID}
		if err := rows.Scan(&rowID, &taskKey, &blockNum, &tr.TxHash, &tr.TokenAddress, &tr.TokenSymbol, &tr.TokenDecimals,
			&tr.FromAddress, &tr.ToAddress, &amountRaw, &transferType, &tr.EventIndex, &tr.DecoderName, &tr.DecoderVersion, &taskKeys); err != nil {
			return nil, err
		}
		tr.BlockHeight = uint64(blockNum)
		tr.TransferType = model.TransferType(transferType)
		if v, ok := new(big.Int).SetString(amountRaw, 10); ok {
			tr.Amount = v
		}
		out = append(out, model.StoredTransfer{ID: rowID, TaskKey: taskKey, TaskKeys: taskKeys, Transfer: tr})
	}
	return out, rows.Err()
}

// ListTaskOverviews 联表查询指定链网络的 indexer_task 与 indexer_cursor，返回任务状态及 Reorg 统计。
// ListTaskOverviews LEFT JOINs indexer_task and indexer_cursor for the network to return task status and reorg counts.
func (p *IngestPostgresStore) ListTaskOverviews(ctx context.Context, chainNetworkID uint64) ([]model.TaskOverview, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT t.task_key, t.decoder_name, t.decoder_version, t.scope_name, t.is_enabled,
		        COALESCE(c.last_scanned_height, 0), COALESCE(c.last_block_hash, ''), COALESCE(c.reorg_events, 0)
		 FROM indexer_task t
		 LEFT JOIN indexer_cursor c
		   ON c.chain_network_id = t.chain_network_id AND c.task_key = t.task_key
		 WHERE t.chain_network_id = $1
		 ORDER BY t.id ASC`,
		int64(chainNetworkID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.TaskOverview
	for rows.Next() {
		var item model.TaskOverview
		var height, reorgs int64
		if err := rows.Scan(&item.TaskKey, &item.DecoderName, &item.DecoderVersion, &item.ScopeName,
			&item.Enabled, &height, &item.LastBlockHash, &reorgs); err != nil {
			return nil, err
		}
		item.LastScannedHeight = uint64(height)
		item.ReorgEvents = uint64(reorgs)
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListNetworks 返回 chain_network 表中登记的全部链网络，便于管理后台跨链查看历史数据。
// ListNetworks returns all networks registered in chain_network ordered by ID.
func (p *IngestPostgresStore) ListNetworks(ctx context.Context) ([]model.ChainNetworkInfo, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, chain_type, network, native_chain_id, genesis_hash
		 FROM chain_network
		 ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.ChainNetworkInfo
	for rows.Next() {
		var item model.ChainNetworkInfo
		var id int64
		var ct string
		if err := rows.Scan(&id, &ct, &item.Network, &item.NativeChainID, &item.GenesisHash); err != nil {
			return nil, err
		}
		item.ID = uint64(id)
		item.ChainType = model.ChainType(ct)
		out = append(out, item)
	}
	return out, rows.Err()
}

// UpdateTokenMeta 幂等更新 chain_token 表中的 symbol、name 与 decimals 元数据。
// UpdateTokenMeta idempotently updates symbol, name, and decimals in chain_token.
func (p *IngestPostgresStore) UpdateTokenMeta(ctx context.Context, chainNetworkID uint64, meta model.TokenMeta) error {
	addr := strings.TrimSpace(meta.ContractAddress)
	if addr == "" {
		return fmt.Errorf("empty token contract address")
	}
	tokenType := meta.TokenType
	if tokenType == "" {
		tokenType = "ERC20"
	}
	_, err := p.pool.Exec(ctx,
		`INSERT INTO chain_token (chain_network_id, contract_address, symbol, name, decimals, token_type, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, NOW())
		 ON CONFLICT (chain_network_id, contract_address) DO UPDATE
		 SET symbol = EXCLUDED.symbol,
		     name = EXCLUDED.name,
		     decimals = EXCLUDED.decimals,
		     updated_at = NOW()`,
		int64(chainNetworkID), addr, meta.Symbol, meta.Name, meta.Decimals, tokenType,
	)
	return err
}

// ListPendingTokens 返回尚未补全 symbol 与 decimals 的 ERC-20 代币合约地址列表。
// ListPendingTokens returns ERC-20 token addresses missing both symbol and decimals metadata.
func (p *IngestPostgresStore) ListPendingTokens(ctx context.Context, chainNetworkID uint64, limit int) ([]string, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx,
		`SELECT contract_address
		 FROM chain_token
		 WHERE chain_network_id = $1
		   AND token_type IN ('ERC20', 'TRC20')
		   AND symbol = ''
		   AND decimals = 0
		 ORDER BY id ASC
		 LIMIT $2`,
		int64(chainNetworkID), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var addr string
		if err := rows.Scan(&addr); err != nil {
			return nil, err
		}
		out = append(out, addr)
	}
	return out, rows.Err()
}

// Close 关闭底层 PostgreSQL 连接池。
// Close closes the underlying PostgreSQL connection pool.
func (p *IngestPostgresStore) Close() error {
	p.pool.Close()
	return nil
}

// tokenTypeFromTransfer 按链家族与统一转账类型映射为 chain_token.token_type 标识（区分 ERC20 / TRC20 / SPL）。
// tokenTypeFromTransfer maps (chainType, TransferType) to chain_token.token_type (ERC20 / TRC20 / SPL).
func tokenTypeFromTransfer(chainType model.ChainType, t model.TransferType) string {
	switch t {
	case model.TransferTypeNative:
		return "NATIVE"
	case model.TransferTypeNFT:
		if chainType == model.ChainTypeTRON {
			return "TRC721"
		}
		return "ERC721"
	default:
		switch chainType {
		case model.ChainTypeTRON:
			return "TRC20"
		case model.ChainTypeSolana:
			return "SPL"
		default:
			return "ERC20"
		}
	}
}
