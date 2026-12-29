-- 尝试事实按操作读取，避免恢复和结算时全表扫描。
-- 契约状态：追加迁移，应用后冻结；禁止修改已应用迁移。
CREATE INDEX idx_task_attempts_operation_created
ON conversation_task_attempts(operation_id, created_at, id);
