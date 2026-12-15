-- 保存可比较的任务基线，并记录工作区外部变化的原子恢复结果。
-- 契约状态：追加迁移，应用后冻结；禁止修改已应用迁移。
ALTER TABLE conversation_task_checkpoints ADD COLUMN baseline_json TEXT NOT NULL DEFAULT '';

ALTER TABLE conversation_task_operations
  ADD COLUMN evidence_stale INTEGER NOT NULL DEFAULT 0 CHECK (evidence_stale IN (0,1));

CREATE TABLE conversation_task_workspace_reconciliations (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES conversation_tasks(id) ON DELETE CASCADE,
  source_run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  previous_checkpoint_id TEXT NOT NULL DEFAULT '',
  checkpoint_id TEXT NOT NULL REFERENCES conversation_task_checkpoints(id) ON DELETE CASCADE,
  task_revision INTEGER NOT NULL,
  changes_json TEXT NOT NULL,
  created_at DATETIME NOT NULL
);

CREATE INDEX idx_task_workspace_reconciliations_task
  ON conversation_task_workspace_reconciliations(task_id, created_at, id);
