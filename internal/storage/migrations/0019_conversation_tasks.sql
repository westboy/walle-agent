-- M7 durable task state. Existing Run-scoped work_items are retained verbatim.
CREATE TABLE conversation_tasks (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  project_id TEXT,
  workspace_path TEXT NOT NULL DEFAULT '',
  workspace_mode TEXT NOT NULL DEFAULT '',
  workspace_identity TEXT NOT NULL DEFAULT '',
  original_message_id TEXT NOT NULL,
  original_run_id TEXT NOT NULL,
  title TEXT NOT NULL,
  objective TEXT NOT NULL,
  completion_criteria TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL CHECK (source IN ('chat', 'legacy', 'plan', 'goal')),
  source_id TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('pending', 'running', 'waiting_approval', 'awaiting_plan', 'ready', 'needs_review', 'awaiting_acceptance', 'completed', 'ended')),
  stop_reason TEXT NOT NULL DEFAULT '',
  active_run_id TEXT,
  latest_run_id TEXT NOT NULL DEFAULT '',
  checkpoint_id TEXT NOT NULL DEFAULT '',
  revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  UNIQUE (conversation_id, source, source_id)
);

CREATE INDEX idx_conversation_tasks_conversation ON conversation_tasks(conversation_id, updated_at, id);
CREATE UNIQUE INDEX idx_conversation_tasks_active ON conversation_tasks(conversation_id) WHERE active_run_id IS NOT NULL;

ALTER TABLE runs ADD COLUMN conversation_task_id TEXT REFERENCES conversation_tasks(id) ON DELETE SET NULL;
ALTER TABLE runs ADD COLUMN continuation_of_run_id TEXT;
ALTER TABLE runs ADD COLUMN checkpoint_id TEXT;
ALTER TABLE runs ADD COLUMN task_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN stop_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN workspace_identity TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN goal_id TEXT;
ALTER TABLE runs ADD COLUMN schedule_task_id TEXT;
ALTER TABLE runs ADD COLUMN user_message_id TEXT;
ALTER TABLE runs ADD COLUMN assistant_message_id TEXT;

CREATE INDEX idx_runs_conversation_task ON runs(conversation_task_id, created_at, id);
CREATE INDEX idx_runs_goal ON runs(goal_id) WHERE goal_id IS NOT NULL;
CREATE INDEX idx_runs_schedule_task ON runs(schedule_task_id) WHERE schedule_task_id IS NOT NULL;

CREATE TABLE conversation_task_resume_requests (
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  request_id TEXT NOT NULL,
  request_digest TEXT NOT NULL,
  task_id TEXT NOT NULL REFERENCES conversation_tasks(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL UNIQUE REFERENCES runs(id) ON DELETE CASCADE,
  PRIMARY KEY (conversation_id, request_id)
);

CREATE TABLE conversation_task_items (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES conversation_tasks(id) ON DELETE CASCADE,
  legacy_item_id TEXT,
  created_by_run_id TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  UNIQUE (task_id, legacy_item_id)
);

CREATE TABLE conversation_task_item_revisions (
  item_id TEXT NOT NULL REFERENCES conversation_task_items(id) ON DELETE CASCADE,
  revision INTEGER NOT NULL,
  run_id TEXT NOT NULL,
  subject TEXT NOT NULL,
  description TEXT NOT NULL,
  active_form TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending', 'in_progress', 'completed')),
  deleted INTEGER NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1)),
  needs_review INTEGER NOT NULL DEFAULT 0 CHECK (needs_review IN (0, 1)),
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (item_id, revision)
);

CREATE TABLE conversation_task_operations (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES conversation_tasks(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL,
  operation_key TEXT NOT NULL,
  tool_name TEXT NOT NULL,
  tool_identity TEXT NOT NULL,
  tool_version TEXT NOT NULL DEFAULT '',
  scope TEXT NOT NULL DEFAULT '',
  work_item_id TEXT REFERENCES conversation_task_items(id) ON DELETE SET NULL,
  retry_of TEXT REFERENCES conversation_task_operations(id) ON DELETE SET NULL,
  status TEXT NOT NULL CHECK (status IN ('pending', 'succeeded', 'failed', 'unknown', 'verified_applied', 'verified_not_applied', 'retry_authorized')),
  evidence TEXT NOT NULL DEFAULT '',
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL
);

CREATE UNIQUE INDEX idx_task_original_operation ON conversation_task_operations(task_id, operation_key) WHERE retry_of IS NULL;
CREATE UNIQUE INDEX idx_task_operation_retry ON conversation_task_operations(retry_of) WHERE retry_of IS NOT NULL;
CREATE INDEX idx_task_operations_task ON conversation_task_operations(task_id, created_at, id);

CREATE TABLE conversation_task_operation_resolutions (
  operation_id TEXT NOT NULL REFERENCES conversation_task_operations(id) ON DELETE CASCADE,
  task_revision INTEGER NOT NULL,
  decision TEXT NOT NULL,
  evidence TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (operation_id, task_revision)
);

CREATE TABLE conversation_task_checkpoints (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES conversation_tasks(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL,
  sequence INTEGER NOT NULL,
  task_revision INTEGER NOT NULL,
  step TEXT NOT NULL,
  summary TEXT NOT NULL,
  baseline_digest TEXT NOT NULL DEFAULT '',
  operation_ids_json TEXT NOT NULL DEFAULT '[]',
  created_at DATETIME NOT NULL,
  UNIQUE (task_id, sequence)
);
