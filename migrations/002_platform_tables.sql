-- V2 平台业务扩展表（地址监听、Webhook 推送与死信队列）。
-- V2 platform extension tables (watched addresses, webhooks, and dead-letter queue).

-- 1. 监听地址管理表（供 AddressScope 按 id 游标增量热加载）
-- 1. Watched address registry (supports incremental hot reload into AddressScope by id cursor).
CREATE TABLE IF NOT EXISTS watched_address (
    id               BIGSERIAL PRIMARY KEY,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    address          TEXT NOT NULL,
    label            TEXT NOT NULL DEFAULT '',
    is_enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, address)
);

CREATE INDEX IF NOT EXISTS idx_watched_addr_net_enabled
    ON watched_address (chain_network_id, id)
    WHERE is_enabled = TRUE;

COMMENT ON TABLE watched_address IS '业务监听地址管理表，支持按主键 ID 游标增量热加载到内存 Scope';
COMMENT ON COLUMN watched_address.id IS '监听地址自增主键（增量热加载游标）';
COMMENT ON COLUMN watched_address.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN watched_address.address IS '监听地址（EVM 小写；Solana/TRON 区分大小写）';
COMMENT ON COLUMN watched_address.label IS '业务备注标签（如商户充币地址）';
COMMENT ON COLUMN watched_address.is_enabled IS '是否启用监听（置 false 时从内存集合移除）';
COMMENT ON COLUMN watched_address.created_at IS '创建时间（UTC）';
COMMENT ON COLUMN watched_address.updated_at IS '最近更新时间（UTC）';

-- 2. Webhook 推送端点配置表（密钥仅保存环境变量引用名，严禁明文入库）
-- 2. Webhook endpoint configuration (stores secret env-var name only, never plaintext secrets).
CREATE TABLE IF NOT EXISTS webhook_endpoint (
    id               BIGSERIAL PRIMARY KEY,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    name             TEXT NOT NULL,
    url              TEXT NOT NULL,
    secret_env_key   TEXT NOT NULL DEFAULT '',
    events           TEXT[] NOT NULL DEFAULT '{}'::text[],
    is_enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, name)
);

COMMENT ON TABLE webhook_endpoint IS 'Webhook 回调端点配置表，仅存签名密钥的环境变量引用名';
COMMENT ON COLUMN webhook_endpoint.id IS '端点自增主键';
COMMENT ON COLUMN webhook_endpoint.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN webhook_endpoint.name IS '端点唯一名称';
COMMENT ON COLUMN webhook_endpoint.url IS '回调接收地址（HTTPS/HTTP）';
COMMENT ON COLUMN webhook_endpoint.secret_env_key IS 'HMAC 签名密钥所在的环境变量名（禁止存明文）';
COMMENT ON COLUMN webhook_endpoint.events IS '订阅的事件类型数组（如 transfer / reorg）';
COMMENT ON COLUMN webhook_endpoint.is_enabled IS '端点是否启用';
COMMENT ON COLUMN webhook_endpoint.created_at IS '创建时间（UTC）';
COMMENT ON COLUMN webhook_endpoint.updated_at IS '最近更新时间（UTC）';

-- 3. Webhook 投递审计与重试队列
-- 3. Webhook delivery audit log and retry queue.
CREATE TABLE IF NOT EXISTS webhook_delivery (
    id               BIGSERIAL PRIMARY KEY,
    endpoint_id      BIGINT NOT NULL REFERENCES webhook_endpoint(id) ON DELETE CASCADE,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    task_key         TEXT NOT NULL DEFAULT '',
    event_id         TEXT NOT NULL,
    payload          JSONB NOT NULL,
    status           TEXT NOT NULL DEFAULT 'pending',
    attempt_count    INTEGER NOT NULL DEFAULT 0,
    last_http_status INTEGER NOT NULL DEFAULT 0,
    last_error       TEXT NOT NULL DEFAULT '',
    next_retry_at    TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_webhook_delivery_pending
    ON webhook_delivery (status, next_retry_at)
    WHERE status IN ('pending', 'retrying');

COMMENT ON TABLE webhook_delivery IS 'Webhook 投递审计与退避重试表';
COMMENT ON COLUMN webhook_delivery.id IS '投递记录自增主键';
COMMENT ON COLUMN webhook_delivery.endpoint_id IS '所属回调端点 ID（关联 webhook_endpoint.id，级联删除）';
COMMENT ON COLUMN webhook_delivery.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN webhook_delivery.task_key IS '产生该事件的索引任务标识';
COMMENT ON COLUMN webhook_delivery.event_id IS '幂等事件唯一标识（供下游去重）';
COMMENT ON COLUMN webhook_delivery.payload IS '待推送的 JSON 事件载荷';
COMMENT ON COLUMN webhook_delivery.status IS '投递状态（pending / retrying / delivered / failed）';
COMMENT ON COLUMN webhook_delivery.attempt_count IS '已尝试投递次数';
COMMENT ON COLUMN webhook_delivery.last_http_status IS '最近一次 HTTP 响应状态码';
COMMENT ON COLUMN webhook_delivery.last_error IS '最近一次投递失败原因摘要';
COMMENT ON COLUMN webhook_delivery.next_retry_at IS '下次退避重试时间（UTC）';
COMMENT ON COLUMN webhook_delivery.created_at IS '创建时间（UTC）';
COMMENT ON COLUMN webhook_delivery.updated_at IS '最近更新时间（UTC）';

-- 4. 解码失败死信队列表（DLQ）
-- 4. Failed event dead-letter queue table (DLQ).
CREATE TABLE IF NOT EXISTS failed_events (
    id               BIGSERIAL PRIMARY KEY,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    task_key         TEXT NOT NULL,
    block_number     BIGINT NOT NULL,
    tx_hash          TEXT NOT NULL,
    event_index      TEXT NOT NULL,
    decoder_name     TEXT NOT NULL,
    decoder_version  TEXT NOT NULL,
    error_message    TEXT NOT NULL,
    raw_payload      JSONB NOT NULL DEFAULT '{}'::jsonb,
    status           TEXT NOT NULL DEFAULT 'open',
    retry_count      INTEGER NOT NULL DEFAULT 0,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, task_key, tx_hash, event_index)
);

CREATE INDEX IF NOT EXISTS idx_failed_events_open
    ON failed_events (chain_network_id, status, block_number DESC);

COMMENT ON TABLE failed_events IS '解码失败死信队列（DLQ），隔离异常事件避免阻塞主采集流程';
COMMENT ON COLUMN failed_events.id IS '死信记录自增主键';
COMMENT ON COLUMN failed_events.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN failed_events.task_key IS '失败发生的索引任务标识';
COMMENT ON COLUMN failed_events.block_number IS '失败事件所在区块高度';
COMMENT ON COLUMN failed_events.tx_hash IS '失败事件所在交易哈希';
COMMENT ON COLUMN failed_events.event_index IS '失败事件定位标识';
COMMENT ON COLUMN failed_events.decoder_name IS '触发失败的解码器名称';
COMMENT ON COLUMN failed_events.decoder_version IS '触发失败的解码器版本号';
COMMENT ON COLUMN failed_events.error_message IS '错误原因摘要';
COMMENT ON COLUMN failed_events.raw_payload IS '供人工排查与重放的原始事件 JSON 快照';
COMMENT ON COLUMN failed_events.status IS '处理状态（open / replayed / ignored）';
COMMENT ON COLUMN failed_events.retry_count IS '已重放次数';
COMMENT ON COLUMN failed_events.created_at IS '首次写入时间（UTC）';
COMMENT ON COLUMN failed_events.updated_at IS '最近更新时间（UTC）';
