-- M2：跨会话记忆
CREATE TABLE memories (
  id         TEXT PRIMARY KEY,
  category   TEXT NOT NULL DEFAULT 'fact',
  content    TEXT NOT NULL,
  summary    TEXT NOT NULL DEFAULT '',
  source     TEXT NOT NULL DEFAULT '',
  enabled    INTEGER NOT NULL DEFAULT 1,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL
);
