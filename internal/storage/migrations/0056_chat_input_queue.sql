-- 对话输入队列契约（工程契约 §5.12）：队列项是预 Run 输入，不是消息。
-- 迁移文件冻结：后续 schema 变更只能新增迁移文件，禁止修改本文件。
CREATE TABLE chat_input_queues (
  conversation_id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
  revision        INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
  paused          INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
  pause_reason    TEXT NOT NULL DEFAULT '',
  active_item_id  TEXT NOT NULL DEFAULT '',
  updated_at      DATETIME NOT NULL,
  CHECK ((paused = 0 AND pause_reason = '') OR (paused = 1 AND pause_reason <> ''))
);

CREATE TABLE chat_input_queue_items (
  id                      TEXT PRIMARY KEY,
  conversation_id         TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  request_id              TEXT NOT NULL,
  request_digest          TEXT NOT NULL,
  delivery                TEXT NOT NULL CHECK (delivery IN ('auto', 'steer')),
  steer_batch_id          TEXT NOT NULL DEFAULT '',
  state                   TEXT NOT NULL CHECK (state IN (
                            'queued', 'interrupting', 'starting', 'started', 'blocked', 'cancelled')),
  position                INTEGER NOT NULL CHECK (position >= 0),
  revision                INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
  content                 TEXT NOT NULL DEFAULT '',
  model_ref               TEXT NOT NULL DEFAULT '',
  preset_id               TEXT NOT NULL DEFAULT '',
  reasoning_effort        TEXT NOT NULL DEFAULT '',
  approval_mode           TEXT NOT NULL DEFAULT '',
  full_access_session_id  TEXT NOT NULL DEFAULT '',
  target_run_id           TEXT NOT NULL DEFAULT '',
  task_id                 TEXT NOT NULL DEFAULT '',
  task_action             TEXT NOT NULL DEFAULT '',
  expected_task_revision  INTEGER NOT NULL DEFAULT 0,
  lease_token             TEXT NOT NULL DEFAULT '',
  run_id                  TEXT REFERENCES runs(id) ON DELETE SET NULL,
  reason_code             TEXT NOT NULL DEFAULT '',
  created_at              DATETIME NOT NULL,
  updated_at              DATETIME NOT NULL,
  started_at              DATETIME,
  finished_at             DATETIME,
  UNIQUE (conversation_id, request_id),
  CHECK (run_id IS NULL OR run_id <> ''),
  CHECK (state <> 'started' OR run_id IS NOT NULL),
  CHECK (state NOT IN ('starting', 'interrupting') OR lease_token <> '')
);

CREATE UNIQUE INDEX idx_chat_queue_one_active
  ON chat_input_queue_items(conversation_id)
  WHERE state IN ('starting', 'interrupting');

CREATE INDEX idx_chat_queue_waiting_position
  ON chat_input_queue_items(conversation_id, position)
  WHERE state IN ('queued', 'interrupting', 'starting', 'blocked');

CREATE INDEX idx_chat_queue_order
  ON chat_input_queue_items(conversation_id, position, created_at, id);

CREATE INDEX idx_chat_queue_target_run
  ON chat_input_queue_items(target_run_id) WHERE target_run_id <> '';

CREATE INDEX idx_chat_queue_run
  ON chat_input_queue_items(run_id) WHERE run_id IS NOT NULL;

ALTER TABLE chat_attachments
  ADD COLUMN queue_item_id TEXT REFERENCES chat_input_queue_items(id) ON DELETE SET NULL;

CREATE INDEX idx_chat_attachments_queue
  ON chat_attachments(queue_item_id) WHERE queue_item_id IS NOT NULL;

CREATE TABLE chat_queue_attachment_refs (
  item_id       TEXT NOT NULL REFERENCES chat_input_queue_items(id) ON DELETE CASCADE,
  ordinal       INTEGER NOT NULL,
  attachment_id TEXT NOT NULL REFERENCES chat_attachments(id) ON DELETE CASCADE,
  source        TEXT NOT NULL CHECK (source IN ('new', 'explicit')),
  PRIMARY KEY (item_id, ordinal),
  UNIQUE (item_id, attachment_id)
);

CREATE INDEX idx_chat_queue_attachment_refs_attachment
  ON chat_queue_attachment_refs(attachment_id);
