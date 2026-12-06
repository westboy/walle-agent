-- Phase 2：项目目录与会话工作区绑定。
-- 契约：迁移应用后冻结，后续 schema 变更继续追加迁移。
CREATE TABLE projects (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  path        TEXT NOT NULL,
  path_key    TEXT NOT NULL UNIQUE,
  closed      INTEGER NOT NULL DEFAULT 0 CHECK (closed IN (0, 1)),
  created_at  DATETIME NOT NULL,
  updated_at  DATETIME NOT NULL
);

ALTER TABLE conversations ADD COLUMN project_id TEXT REFERENCES projects(id);
ALTER TABLE conversations ADD COLUMN workspace_mode TEXT NOT NULL DEFAULT 'unbound'
  CHECK (workspace_mode IN ('unbound', 'bound', 'legacy'));

-- 旧库空路径保留应用默认根语义；旧库显式路径按已绑定处理。
UPDATE conversations
SET workspace_mode = CASE WHEN workspace_path <> '' THEN 'bound' ELSE 'legacy' END;

CREATE INDEX idx_conversations_project ON conversations(project_id, updated_at);
CREATE INDEX idx_conversations_workspace_mode ON conversations(workspace_mode);
