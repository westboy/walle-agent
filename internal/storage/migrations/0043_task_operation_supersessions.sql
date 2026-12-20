-- 0043_task_operation_supersessions.sql
-- 契约冻结：只记录有严格结果修订顺序的自动同路径替代关系。
CREATE TABLE conversation_task_operation_supersessions (
  rejected_operation_id TEXT NOT NULL,
  rejected_result_revision INTEGER NOT NULL,
  replacement_operation_id TEXT NOT NULL,
  replacement_result_revision INTEGER NOT NULL,
  task_revision INTEGER NOT NULL,
  reason_code TEXT NOT NULL,
  PRIMARY KEY (rejected_operation_id, rejected_result_revision),
  UNIQUE (replacement_operation_id, replacement_result_revision),
  FOREIGN KEY (rejected_operation_id, rejected_result_revision)
    REFERENCES conversation_task_operation_resolutions(operation_id, task_revision) ON DELETE CASCADE,
  FOREIGN KEY (replacement_operation_id, replacement_result_revision)
    REFERENCES conversation_task_operation_resolutions(operation_id, task_revision) ON DELETE CASCADE,
  FOREIGN KEY (rejected_operation_id, task_revision)
    REFERENCES conversation_task_operation_resolutions(operation_id, task_revision) ON DELETE CASCADE,
  CHECK (rejected_result_revision < replacement_result_revision),
  CHECK (replacement_result_revision < task_revision)
);

CREATE INDEX idx_task_supersessions_replacement
  ON conversation_task_operation_supersessions(replacement_operation_id, replacement_result_revision);

-- 同一操作行可在同键重试时复用；尝试结果元数据必须留在 attempt 上，
-- 否则历史失败会被当前行的 pending/succeeded 状态覆盖，无法准确熔断。
ALTER TABLE conversation_task_attempts ADD COLUMN not_started INTEGER NOT NULL DEFAULT 0 CHECK (not_started IN (0,1));
ALTER TABLE conversation_task_attempts ADD COLUMN conflict_version TEXT NOT NULL DEFAULT '';
