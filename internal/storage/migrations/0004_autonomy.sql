-- M3：轨迹 / 用量 / Goal / 任务
CREATE TABLE run_events (
  id           TEXT PRIMARY KEY,
  run_id       TEXT NOT NULL,
  seq          INTEGER NOT NULL,
  type         TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  created_at   DATETIME NOT NULL
);
CREATE INDEX idx_run_events_run ON run_events(run_id, seq);

CREATE TABLE usage_records (
  id            TEXT PRIMARY KEY,
  run_id        TEXT NOT NULL,
  provider_id   TEXT NOT NULL,
  model         TEXT NOT NULL,
  input_tokens  INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0,
  cost_estimate REAL NOT NULL DEFAULT 0,
  created_at    DATETIME NOT NULL
);
CREATE INDEX idx_usage_run ON usage_records(run_id);

CREATE TABLE goals (
  id              TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  objective       TEXT NOT NULL,
  criterion       TEXT NOT NULL DEFAULT '',
  budget_json     TEXT NOT NULL DEFAULT '{}',
  status          TEXT NOT NULL DEFAULT 'active',
  progress_json   TEXT NOT NULL DEFAULT '{}',
  created_at      DATETIME NOT NULL,
  updated_at      DATETIME NOT NULL
);

CREATE TABLE tasks (
  id             TEXT PRIMARY KEY,
  type           TEXT NOT NULL,
  status         TEXT NOT NULL,
  run_id         TEXT,
  preset_id      TEXT NOT NULL DEFAULT 'standard',
  prompt         TEXT NOT NULL,
  schedule_cron  TEXT NOT NULL DEFAULT '',
  idle_only      INTEGER NOT NULL DEFAULT 0,
  result_summary TEXT NOT NULL DEFAULT '',
  next_run_at    DATETIME,
  created_at     DATETIME NOT NULL,
  finished_at    DATETIME
);
