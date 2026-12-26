-- V2 历史回填任务表（独立于主实时游标 indexer_cursor，支持 RPC 区间与 Alchemy 双模式）。
-- V2 historical backfill job table (independent from indexer_cursor; supports RPC range and Alchemy modes).

CREATE TABLE IF NOT EXISTS backfill_job (
    id              BIGSERIAL PRIMARY KEY,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    mode            TEXT NOT NULL,
    task_key        TEXT NOT NULL DEFAULT 'backfill',
    addresses       TEXT[] NOT NULL DEFAULT '{}'::text[],
    categories      TEXT[] NOT NULL DEFAULT '{}'::text[],
    from_height     BIGINT NOT NULL DEFAULT 0,
    to_height       BIGINT NOT NULL DEFAULT 0,
    from_time       TIMESTAMPTZ,
    to_time         TIMESTAMPTZ,
    current_height  BIGINT NOT NULL DEFAULT 0,
    page_key        TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'pending',
    scanned_count   BIGINT NOT NULL DEFAULT 0,
    inserted_count  BIGINT NOT NULL DEFAULT 0,
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_backfill_job_net_status
    ON backfill_job (chain_network_id, status, id ASC);

COMMENT ON TABLE backfill_job IS '历史数据补齐任务表（独立于实时主游标，支持断点续补与取消）';
COMMENT ON COLUMN backfill_job.id IS '回填任务自增主键';
COMMENT ON COLUMN backfill_job.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN backfill_job.mode IS '回填模式（rpc_range：按区块或时间区间；alchemy：Alchemy 精准全历史）';
COMMENT ON COLUMN backfill_job.task_key IS '写入 chain_transfer 时使用的任务标识（默认 backfill）';
COMMENT ON COLUMN backfill_job.addresses IS '需要补齐历史数据的目标地址列表';
COMMENT ON COLUMN backfill_job.categories IS '资产类别集合（如 external / internal / erc20 / erc721 / native）';
COMMENT ON COLUMN backfill_job.from_height IS '起始区块高度（含）';
COMMENT ON COLUMN backfill_job.to_height IS '结束区块高度（含；0 表示追至提交时最新安全头）';
COMMENT ON COLUMN backfill_job.from_time IS '可选起始时间（UTC，供 rpc_range 自动换算区块高度）';
COMMENT ON COLUMN backfill_job.to_time IS '可选终止时间（UTC，供 rpc_range 自动换算区块高度）';
COMMENT ON COLUMN backfill_job.current_height IS '断点续补当前已完成高度（rpc_range 模式使用）';
COMMENT ON COLUMN backfill_job.page_key IS 'Alchemy 翻页游标（alchemy 模式断点续补使用）';
COMMENT ON COLUMN backfill_job.status IS '任务状态（pending / running / completed / failed / cancelled）';
COMMENT ON COLUMN backfill_job.scanned_count IS '已扫描区块数或已拉取分页数';
COMMENT ON COLUMN backfill_job.inserted_count IS '本次回填累计写入的转账记录数（含幂等去重前处理数）';
COMMENT ON COLUMN backfill_job.last_error IS '最近一次失败原因摘要';
COMMENT ON COLUMN backfill_job.created_at IS '任务创建时间（UTC）';
COMMENT ON COLUMN backfill_job.updated_at IS '任务最近更新时间（UTC）';
