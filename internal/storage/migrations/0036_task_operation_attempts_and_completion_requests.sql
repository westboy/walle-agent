-- 保留每次操作尝试的来源，并为显式完成请求提供幂等身份。
-- 契约状态：追加迁移，应用后冻结；禁止修改已应用迁移。
ALTER TABLE conversation_task_operations
  ADD COLUMN attempt_id TEXT NOT NULL DEFAULT '';

ALTER TABLE conversation_task_operation_resolutions
  ADD COLUMN run_id TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation_task_operation_resolutions
  ADD COLUMN attempt_id TEXT NOT NULL DEFAULT '';

ALTER TABLE conversation_task_completions
  ADD COLUMN request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation_task_completions
  ADD COLUMN request_digest TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_task_operation_attempt_history
  ON conversation_task_operation_resolutions(operation_id, run_id, attempt_id, task_revision);
CREATE INDEX idx_task_completion_request
  ON conversation_task_completions(task_id, run_id, request_id);
