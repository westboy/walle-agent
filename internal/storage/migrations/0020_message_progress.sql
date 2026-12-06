-- Ordered assistant progress. Previous messages have no manifest and remain version zero.
CREATE TABLE message_progress (
  message_id TEXT PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL UNIQUE REFERENCES runs(id) ON DELETE CASCADE,
  version INTEGER NOT NULL CHECK (version = 1),
  revision INTEGER NOT NULL DEFAULT 0 CHECK (revision >= 0),
  finalized INTEGER NOT NULL DEFAULT 0 CHECK (finalized IN (0,1))
);

CREATE INDEX idx_message_progress_conversation ON message_progress(conversation_id, message_id);

CREATE TABLE message_progress_parts (
  id TEXT PRIMARY KEY,
  message_id TEXT NOT NULL REFERENCES message_progress(message_id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('text','tool_batch')),
  ordinal INTEGER NOT NULL CHECK (ordinal >= 1),
  revision INTEGER NOT NULL,
  committed_length INTEGER NOT NULL DEFAULT 0 CHECK (committed_length >= 0),
  sealed INTEGER NOT NULL DEFAULT 0 CHECK (sealed IN (0,1)),
  break_before INTEGER NOT NULL DEFAULT 0 CHECK (break_before IN (0,1)),
  action_boundary INTEGER NOT NULL DEFAULT 0 CHECK (action_boundary IN (0,1)),
  UNIQUE (message_id, ordinal)
);

ALTER TABLE message_parts ADD COLUMN progress_part_id TEXT REFERENCES message_progress_parts(id) ON DELETE SET NULL;
CREATE INDEX idx_message_parts_progress ON message_parts(progress_part_id, seq) WHERE progress_part_id IS NOT NULL;

CREATE TABLE message_progress_calls (
  id TEXT PRIMARY KEY,
  batch_id TEXT NOT NULL REFERENCES message_progress_parts(id) ON DELETE CASCADE,
  ordinal INTEGER NOT NULL CHECK (ordinal >= 1),
  upstream_id TEXT NOT NULL DEFAULT '',
  tool_name TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('queued','waiting_approval','running','succeeded','failed','not_executed','stopped','unknown')),
  reason TEXT NOT NULL DEFAULT '' CHECK (reason IN ('','denied','blocked','invalid_request','cancelled_before_start','interrupted','failed','unknown','unavailable')),
  started INTEGER NOT NULL DEFAULT 0 CHECK (started IN (0,1)),
  revision INTEGER NOT NULL,
  operation_id TEXT REFERENCES conversation_task_operations(id) ON DELETE SET NULL,
  duration_ms INTEGER CHECK (duration_ms IS NULL OR duration_ms >= 0),
  UNIQUE (batch_id, ordinal)
);
