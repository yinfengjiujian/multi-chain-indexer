-- 同一条规范流水可被多个任务命中，分叉回滚时随流水删除关联。
-- A canonical transfer may match multiple tasks; rollback removes its memberships.
CREATE TABLE IF NOT EXISTS chain_transfer_task (
    transfer_id BIGINT NOT NULL REFERENCES chain_transfer(id) ON DELETE CASCADE,
    task_key TEXT NOT NULL,
    PRIMARY KEY (transfer_id, task_key)
);

CREATE INDEX IF NOT EXISTS idx_chain_transfer_task_lookup
    ON chain_transfer_task (task_key, transfer_id);

-- 旧数据只记录首次写入任务；其他命中需在重扫时补充。
-- Historical rows only identify the first writer; replay can add other matches.
INSERT INTO chain_transfer_task (transfer_id, task_key)
SELECT id, task_key FROM chain_transfer
ON CONFLICT DO NOTHING;
