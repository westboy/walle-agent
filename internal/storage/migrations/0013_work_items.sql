-- Agent 内部任务清单：按 Run 隔离，conversation_id 仅保留父级归属。
CREATE TABLE work_items (
  id              TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  run_id          TEXT NOT NULL,
  subject         TEXT NOT NULL,
  description     TEXT NOT NULL DEFAULT '',
  active_form     TEXT NOT NULL DEFAULT '',
  status          TEXT NOT NULL DEFAULT 'pending',
  created_at      DATETIME NOT NULL,
  updated_at      DATETIME NOT NULL
);

CREATE INDEX idx_work_items_run ON work_items(run_id, created_at);
CREATE INDEX idx_work_items_conversation ON work_items(conversation_id, created_at);
