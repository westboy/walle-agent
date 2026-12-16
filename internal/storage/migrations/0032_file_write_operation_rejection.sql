ALTER TABLE conversation_task_operations
  ADD COLUMN not_started INTEGER NOT NULL DEFAULT 0 CHECK (not_started IN (0,1));

ALTER TABLE conversation_task_operations
  ADD COLUMN target_path TEXT NOT NULL DEFAULT '';

ALTER TABLE conversation_task_operations
  ADD COLUMN key_version INTEGER NOT NULL DEFAULT 0;

CREATE INDEX idx_task_operation_rejection_target
  ON conversation_task_operations(task_id, tool_name, status, target_path);
