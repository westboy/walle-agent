-- 契约冻结：只追加迁移（工程契约 §5.1）。写前拒绝与未开始调用记为未执行，补全原因取值。
CREATE TABLE message_progress_calls_new (
  id TEXT PRIMARY KEY,
  batch_id TEXT NOT NULL REFERENCES message_progress_parts(id) ON DELETE CASCADE,
  ordinal INTEGER NOT NULL CHECK (ordinal >= 1),
  upstream_id TEXT NOT NULL DEFAULT '',
  tool_name TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('queued','waiting_approval','running','succeeded','failed','not_executed','stopped','unknown')),
  reason TEXT NOT NULL DEFAULT '' CHECK (reason IN ('','denied','blocked','invalid_request','cancelled_before_start','interrupted','failed','unknown','unavailable','run_failed','run_ended','not_started','rejected')),
  started INTEGER NOT NULL DEFAULT 0 CHECK (started IN (0,1)),
  revision INTEGER NOT NULL,
  operation_id TEXT REFERENCES conversation_task_operations(id) ON DELETE SET NULL,
  duration_ms INTEGER CHECK (duration_ms IS NULL OR duration_ms >= 0),
  UNIQUE (batch_id, ordinal)
);

INSERT INTO message_progress_calls_new (
  id, batch_id, ordinal, upstream_id, tool_name, state, reason, started, revision, operation_id, duration_ms
)
SELECT id, batch_id, ordinal, upstream_id, tool_name, state, reason, started, revision, operation_id, duration_ms
FROM message_progress_calls;

DROP TABLE message_progress_calls;
ALTER TABLE message_progress_calls_new RENAME TO message_progress_calls;
