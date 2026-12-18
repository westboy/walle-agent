-- 0042_task_operation_attempt_identity.sql
-- 契约冻结：只追加迁移（工程契约 §5.1）。
-- 模型驱动的已结算操作新尝试共享 operation_key；仅 pending 由事务串行去重。
-- 修复旧库残留的 (task_id, operation_key) 唯一索引，避免新尝试在登记阶段被误判为存储失败。
DROP INDEX IF EXISTS idx_task_original_operation;
CREATE INDEX idx_task_original_operation
  ON conversation_task_operations(task_id, operation_key)
  WHERE retry_of IS NULL;
