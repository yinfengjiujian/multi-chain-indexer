-- V2 同步缺口（Sync Gap）登记表：记录因节点历史裁剪（如 EIP-4444）未能采集的区块区间，待归档节点或回填任务补齐。
-- V2 sync gap registry: tracks block ranges unrecoverable from pruned RPC nodes pending archive backfill.

CREATE TABLE IF NOT EXISTS sync_gap (
    id               BIGSERIAL PRIMARY KEY,
    chain_network_id BIGINT NOT NULL REFERENCES chain_network(id),
    from_height      BIGINT NOT NULL,
    to_height        BIGINT NOT NULL,
    reason           TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'open',
    backfill_job_id  BIGINT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chain_network_id, from_height, to_height)
);

CREATE INDEX IF NOT EXISTS idx_sync_gap_net_status
    ON sync_gap (chain_network_id, status, from_height DESC);

COMMENT ON TABLE sync_gap IS '区块同步缺口登记表，记录因 RPC 裁剪历史而待补齐的连续高度区间';
COMMENT ON COLUMN sync_gap.id IS '缺口记录自增主键';
COMMENT ON COLUMN sync_gap.chain_network_id IS '所属链网络 ID（关联 chain_network.id）';
COMMENT ON COLUMN sync_gap.from_height IS '缺口起始区块高度（含）';
COMMENT ON COLUMN sync_gap.to_height IS '缺口结束区块高度（含）';
COMMENT ON COLUMN sync_gap.reason IS '触发缺口的原因摘要（不含敏感 URL 或密钥）';
COMMENT ON COLUMN sync_gap.status IS '缺口状态（open / backfilling / resolved / ignored）';
COMMENT ON COLUMN sync_gap.backfill_job_id IS '可选关联的历史回填任务 ID（backfill_job.id）';
COMMENT ON COLUMN sync_gap.created_at IS '缺口首次登记时间（UTC）';
COMMENT ON COLUMN sync_gap.updated_at IS '缺口最近更新时间（UTC）';
