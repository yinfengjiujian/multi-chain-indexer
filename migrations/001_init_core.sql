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

COMMENT ON TABLE chain_network IS '链网络注册表，记录网络身份用于启动防混库强校验';
COMMENT ON COLUMN chain_network.id IS '网络自增主键';
COMMENT ON COLUMN chain_network.chain_type IS '区块链家族类型（evm / tron / solana）';
COMMENT ON COLUMN chain_network.network IS '全局唯一网络标识（如 ethereum-sepolia）';
COMMENT ON COLUMN chain_network.native_chain_id IS '链原生 ID（EVM 如 11155111 / 1）';
COMMENT ON COLUMN chain_network.genesis_hash IS '创世区块哈希，防止同 chain_id 私有分叉混淆';
COMMENT ON COLUMN chain_network.is_enabled IS '是否启用该网络';
COMMENT ON COLUMN chain_network.created_at IS '记录创建时间（UTC）';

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

COMMENT ON TABLE chain_block IS '统一规范链区块/Slot 表，删除区块将级联清理交易与转账';
COMMENT ON COLUMN chain_block.id IS '区块记录自增主键';
COMMENT ON COLUMN chain_block.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN chain_block.block_number IS '区块高度（Solana 为 Slot）';
COMMENT ON COLUMN chain_block.block_hash IS '区块哈希（EVM 统一小写 0x...）';
COMMENT ON COLUMN chain_block.parent_hash IS '父区块哈希，用于连续性校验与 Reorg 检测';
COMMENT ON COLUMN chain_block.block_time IS '链上出块时间（Unix 秒）';
COMMENT ON COLUMN chain_block.is_canonical IS '是否属于当前规范主链';
COMMENT ON COLUMN chain_block.finality_status IS '最终性状态（pending / confirmed / finalized / orphaned）';
COMMENT ON COLUMN chain_block.created_at IS '记录入库时间（UTC）';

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

COMMENT ON TABLE chain_transaction IS '跨链统一交易表（随区块 Reorg 级联删除）';
COMMENT ON COLUMN chain_transaction.id IS '交易记录自增主键';
COMMENT ON COLUMN chain_transaction.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN chain_transaction.block_id IS '所属区块 ID（关联 chain_block.id，级联删除）';
COMMENT ON COLUMN chain_transaction.block_number IS '冗余区块高度，便于按高度快速查询';
COMMENT ON COLUMN chain_transaction.tx_hash IS '交易哈希（Solana 为签名 signature）';
COMMENT ON COLUMN chain_transaction.transaction_index IS '交易在区块内的序号';
COMMENT ON COLUMN chain_transaction.from_address IS '交易外层发起地址';
COMMENT ON COLUMN chain_transaction.to_address IS '交易外层接收地址或被调合约地址';
COMMENT ON COLUMN chain_transaction.native_value IS '原生币转账金额（最小单位整数，可为空）';
COMMENT ON COLUMN chain_transaction.status IS '交易执行状态（success / failed）';
COMMENT ON COLUMN chain_transaction.tx_type IS '交易类型标识';
COMMENT ON COLUMN chain_transaction.created_at IS '记录入库时间（UTC）';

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

COMMENT ON TABLE chain_token IS '代币/原生币元信息表，按 (chain_network_id, contract_address) 唯一';
COMMENT ON COLUMN chain_token.id IS '代币记录自增主键';
COMMENT ON COLUMN chain_token.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN chain_token.contract_address IS '代币合约/Mint 地址；原生币固定填 NATIVE';
COMMENT ON COLUMN chain_token.symbol IS '代币符号（如 USDC / ETH，不作为唯一键）';
COMMENT ON COLUMN chain_token.name IS '代币全称';
COMMENT ON COLUMN chain_token.decimals IS '代币小数位数';
COMMENT ON COLUMN chain_token.token_type IS '资产标准（NATIVE / ERC20 / ERC721 / ERC1155 / TRC20 / SPL）';
COMMENT ON COLUMN chain_token.created_at IS '首次发现时间（UTC）';
COMMENT ON COLUMN chain_token.updated_at IS '最近更新时间（UTC）';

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

COMMENT ON TABLE chain_transfer IS '跨链统一转账记录表，支持 Keyset 分页与幂等防重';
COMMENT ON COLUMN chain_transfer.id IS '转账记录自增主键，同时作为 Keyset 分页游标第二键';
COMMENT ON COLUMN chain_transfer.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN chain_transfer.block_id IS '所属区块 ID（关联 chain_block.id，级联删除）';
COMMENT ON COLUMN chain_transfer.block_number IS '冗余区块高度，作为 Keyset 分页主键排序字段';
COMMENT ON COLUMN chain_transfer.transaction_id IS '所属交易 ID（关联 chain_transaction.id，级联删除）';
COMMENT ON COLUMN chain_transfer.tx_hash IS '冗余交易哈希，便于直接返回前端';
COMMENT ON COLUMN chain_transfer.token_id IS '代币 ID（关联 chain_token.id）';
COMMENT ON COLUMN chain_transfer.task_key IS '产出本条记录的索引任务标识';
COMMENT ON COLUMN chain_transfer.from_address IS '转出方地址（EVM 小写；Solana 区分大小写）';
COMMENT ON COLUMN chain_transfer.to_address IS '接收方地址（EVM 小写；Solana 区分大小写）';
COMMENT ON COLUMN chain_transfer.amount IS '转账数量（最小单位整数，NUMERIC(78,0) 无精度损失）';
COMMENT ON COLUMN chain_transfer.transfer_type IS '转账资产类别（NATIVE / TOKEN / NFT）';
COMMENT ON COLUMN chain_transfer.event_index IS '事件定位字符串（EVM 为 logIndex；Solana 为 instr:inner）';
COMMENT ON COLUMN chain_transfer.decoder_name IS '解析该记录的解码器名称';
COMMENT ON COLUMN chain_transfer.decoder_version IS '解码器版本号，用于历史重放溯源';
COMMENT ON COLUMN chain_transfer.created_at IS '记录入库时间（UTC）';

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

COMMENT ON TABLE indexer_task IS '索引任务配置注册表，记录任务绑定的 Scope 与固定版本 Decoder';
COMMENT ON COLUMN indexer_task.id IS '任务记录自增主键';
COMMENT ON COLUMN indexer_task.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN indexer_task.task_key IS '网络内唯一任务标识';
COMMENT ON COLUMN indexer_task.decoder_name IS '绑定的解码器名称';
COMMENT ON COLUMN indexer_task.decoder_version IS '绑定的解码器版本';
COMMENT ON COLUMN indexer_task.scope_name IS '过滤规则名称（full / contract / address / composite）';
COMMENT ON COLUMN indexer_task.scope_params IS '过滤规则 JSON 参数';
COMMENT ON COLUMN indexer_task.start_height IS '首次启动起始高度（0 表示从安全头开始）';
COMMENT ON COLUMN indexer_task.is_enabled IS '任务是否启用';
COMMENT ON COLUMN indexer_task.created_at IS '创建时间（UTC）';
COMMENT ON COLUMN indexer_task.updated_at IS '最近更新时间（UTC）';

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

COMMENT ON TABLE indexer_cursor IS '按链网络与任务维度独立维护的断点续扫游标表';
COMMENT ON COLUMN indexer_cursor.id IS '游标记录自增主键';
COMMENT ON COLUMN indexer_cursor.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN indexer_cursor.task_key IS '对应的索引任务标识';
COMMENT ON COLUMN indexer_cursor.last_scanned_height IS '最新已原子提交的区块高度（重启从此 +1 续扫）';
COMMENT ON COLUMN indexer_cursor.last_finalized_height IS '已确认最终敲定的区块高度';
COMMENT ON COLUMN indexer_cursor.last_block_hash IS '最新已提交区块哈希，用于续扫前校验 Reorg';
COMMENT ON COLUMN indexer_cursor.reorg_events IS '累计检测并执行的分叉回滚次数';
COMMENT ON COLUMN indexer_cursor.updated_at IS '游标最近推进时间（UTC）';
