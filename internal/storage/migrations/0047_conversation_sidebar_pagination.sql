-- 会话侧栏游标分页索引。
-- 契约：迁移应用后冻结，后续 schema 变更继续追加迁移。
CREATE INDEX idx_conversations_sidebar_dialogues
  ON conversations(pinned DESC, updated_at DESC, id DESC)
  WHERE archived = 0 AND project_id IS NULL;

CREATE INDEX idx_conversations_sidebar_project
  ON conversations(project_id, pinned DESC, updated_at DESC, id DESC)
  WHERE archived = 0;

CREATE INDEX idx_conversations_sidebar_recent
  ON conversations(pinned DESC, updated_at DESC, id DESC)
  WHERE archived = 0;
