-- M2：预设（运行模式）+ 会话关联工作区与预设
CREATE TABLE presets (
  id              TEXT PRIMARY KEY,
  name            TEXT NOT NULL,
  icon            TEXT NOT NULL DEFAULT '',
  system_prompt  TEXT NOT NULL DEFAULT '',
  model_id       TEXT NOT NULL DEFAULT '',
  tools_json     TEXT NOT NULL DEFAULT '[]',
  permission_mode TEXT NOT NULL DEFAULT 'balanced',
  skills_json    TEXT NOT NULL DEFAULT '[]',
  max_iterations INTEGER NOT NULL DEFAULT 25,
  builtin        INTEGER NOT NULL DEFAULT 0,
  created_at     DATETIME NOT NULL
);

ALTER TABLE conversations ADD COLUMN workspace_path TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN preset_id TEXT NOT NULL DEFAULT 'standard';
