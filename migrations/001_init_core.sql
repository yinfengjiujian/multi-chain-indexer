-- V2 多链公共核心表结构（保持幂等，所有业务表强制携带 chain_network_id）。
-- V2 multi-chain core schema (idempotent; every business table carries chain_network_id).

-- 1. 链网络注册表（启动防混库强校验核心）
-- 1. Chain network registry (core table for startup network identity validation).
CREATE TABLE IF NOT EXISTS chain_network (
    id              BIGSERIAL PRIMARY KEY,
    chain_type      TEXT NOT NULL,
    network         TEXT NOT NULL UNIQUE,
    native_chain_id TEXT NOT NULL,
    genesis_hash    TEXT NOT NULL DEFAULT '',
    is_enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_type, network)
);

-- 2. 统一规范链区块 / Slot 表（默认不落盘冗余原始 JSON）
-- 2. Unified canonical block / slot table (raw JSON archiving omitted by default).
CREATE TABLE IF NOT EXISTS chain_block (
    id               BIGSERIAL PRIMARY KEY,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    block_number     BIGINT NOT NULL,
    block_hash       TEXT NOT NULL,
    parent_hash      TEXT NOT NULL DEFAULT '',
    block_time       BIGINT NOT NULL,
    is_canonical     BOOLEAN NOT NULL DEFAULT TRUE,
    finality_status  TEXT NOT NULL DEFAULT 'confirmed',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, block_hash)
);

CREATE INDEX IF NOT EXISTS idx_chain_block_net_num
    ON chain_block (chain_network_id, block_number DESC)
    WHERE is_canonical = TRUE;

-- 3. 统一交易表
-- 3. Unified transaction table.
CREATE TABLE IF NOT EXISTS chain_transaction (
    id                BIGSERIAL PRIMARY KEY,
    chain_network_id  BIGINT NOT NULL REFERENCES chain_network(id),
    block_id          BIGINT NOT NULL REFERENCES chain_block(id) ON DELETE CASCADE,
    block_number      BIGINT NOT NULL,
    tx_hash           TEXT NOT NULL,
    transaction_index INTEGER NOT NULL DEFAULT 0,
    from_address      TEXT NOT NULL DEFAULT '',
    to_address        TEXT NOT NULL DEFAULT '',
    native_value      NUMERIC(78, 0),
    status            TEXT NOT NULL DEFAULT 'success',
    tx_type           TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, block_id, tx_hash)
);

CREATE INDEX IF NOT EXISTS idx_chain_tx_net_hash
    ON chain_transaction (chain_network_id, tx_hash);

-- 4. Token / Mint 元信息表（原生币使用哨兵值 'NATIVE'）
-- 4. Token / Mint metadata table (native coins use sentinel address 'NATIVE').
CREATE TABLE IF NOT EXISTS chain_token (
    id               BIGSERIAL PRIMARY KEY,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    contract_address TEXT NOT NULL,
    symbol           TEXT NOT NULL DEFAULT '',
    name             TEXT NOT NULL DEFAULT '',
    decimals         INTEGER NOT NULL DEFAULT 0,
    token_type       TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, contract_address)
);

-- 5. 统一转账记录表（NUMERIC(78,0) 保持 uint256 精度）
-- 5. Unified transfer record table (NUMERIC(78,0) preserves full uint256 precision).
CREATE TABLE IF NOT EXISTS chain_transfer (
    id               BIGSERIAL PRIMARY KEY,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    block_id         BIGINT NOT NULL REFERENCES chain_block(id) ON DELETE CASCADE,
    block_number     BIGINT NOT NULL,
    transaction_id   BIGINT NOT NULL REFERENCES chain_transaction(id) ON DELETE CASCADE,
    tx_hash          TEXT NOT NULL,
    token_id         BIGINT NOT NULL REFERENCES chain_token(id),
    task_key         TEXT NOT NULL,
    from_address     TEXT NOT NULL,
    to_address       TEXT NOT NULL,
    amount           NUMERIC(78, 0) NOT NULL,
    transfer_type    TEXT NOT NULL,
    event_index      TEXT NOT NULL,
    decoder_name     TEXT NOT NULL,
    decoder_version  TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, task_key, transaction_id, event_index)
);

CREATE INDEX IF NOT EXISTS idx_transfer_from_keyset
    ON chain_transfer (chain_network_id, from_address, block_number DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_transfer_to_keyset
    ON chain_transfer (chain_network_id, to_address, block_number DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_transfer_token_keyset
    ON chain_transfer (chain_network_id, token_id, block_number DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_transfer_task_keyset
    ON chain_transfer (chain_network_id, task_key, block_number DESC, id DESC);

-- 6. 索引任务注册表
-- 6. Indexing task declaration table.
CREATE TABLE IF NOT EXISTS indexer_task (
    id               BIGSERIAL PRIMARY KEY,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    task_key         TEXT NOT NULL,
    decoder_name     TEXT NOT NULL,
    decoder_version  TEXT NOT NULL,
    scope_name       TEXT NOT NULL,
    scope_params     JSONB NOT NULL DEFAULT '{}'::jsonb,
    start_height     BIGINT NOT NULL DEFAULT 0,
    is_enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, task_key)
);

-- 7. 独立游标表（每条链、每个任务独立维护）
-- 7. Independent sync cursor table per network and task.
CREATE TABLE IF NOT EXISTS indexer_cursor (
    id                    BIGSERIAL PRIMARY KEY,
    chain_network_id      BIGINT NOT NULL REFERENCES chain_network(id),
    task_key              TEXT NOT NULL,
    last_scanned_height   BIGINT NOT NULL DEFAULT 0,
    last_finalized_height BIGINT NOT NULL DEFAULT 0,
    last_block_hash       TEXT NOT NULL DEFAULT '',
    reorg_events          BIGINT NOT NULL DEFAULT 0,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, task_key)
);
