-- Typed attempt failures and explicit task completion evidence.
ALTER TABLE runs ADD COLUMN failure_code TEXT NOT NULL DEFAULT '';

ALTER TABLE conversation_task_operations
  ADD COLUMN accepted_failure INTEGER NOT NULL DEFAULT 0 CHECK (accepted_failure IN (0,1));
ALTER TABLE conversation_task_operations
  ADD COLUMN superseded INTEGER NOT NULL DEFAULT 0 CHECK (superseded IN (0,1));

CREATE TABLE conversation_task_completions (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES conversation_tasks(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  summary TEXT NOT NULL,
  evidence TEXT NOT NULL DEFAULT '',
  created_at DATETIME NOT NULL,
  UNIQUE (task_id, run_id)
);

CREATE INDEX idx_task_completions_task ON conversation_task_completions(task_id, created_at);

UPDATE conversation_tasks
SET completion_criteria = '所有工作项完成，无未决操作，并提交明确完成证据。'
WHERE source IN ('chat', 'legacy') AND completion_criteria = '';
