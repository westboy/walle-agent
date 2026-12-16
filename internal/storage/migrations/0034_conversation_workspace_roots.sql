-- 会话级只读附加工作区；真实目录与身份由用户显式授权后登记。
CREATE TABLE conversation_workspace_roots (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  path TEXT NOT NULL,
  path_key TEXT NOT NULL,
  display_name TEXT NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('manual','symlink')),
  status TEXT NOT NULL CHECK (status IN ('active','revoked','invalid')) DEFAULT 'active',
  identity TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  revoked_at DATETIME
);

CREATE UNIQUE INDEX idx_workspace_roots_active_path
  ON conversation_workspace_roots(conversation_id, path_key) WHERE status = 'active';

CREATE INDEX idx_workspace_roots_conversation
  ON conversation_workspace_roots(conversation_id, status, created_at, id);
