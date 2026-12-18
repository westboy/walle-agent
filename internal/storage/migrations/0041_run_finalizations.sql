-- 契约冻结：只追加迁移（工程契约 §5.1）。
-- Run 终态与任务状态必须原子提交；提交失败时保留可重试的同步意图，禁止重放模型或工具。
CREATE TABLE run_finalizations (
  run_id          TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  input_json      TEXT NOT NULL,
  failure_code    TEXT NOT NULL DEFAULT '',
  attempts        INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  created_at      DATETIME NOT NULL,
  updated_at      DATETIME NOT NULL
);

CREATE INDEX idx_run_finalizations_conversation
  ON run_finalizations(conversation_id, updated_at, run_id);
