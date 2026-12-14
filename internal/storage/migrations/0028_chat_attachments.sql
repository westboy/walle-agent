-- 草稿仅在当前进程有效。消息认领与 Run 准备共用事务，正文查询不读取原件。
CREATE TABLE chat_attachments (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  message_id TEXT REFERENCES messages(id) ON DELETE CASCADE,
  ordinal INTEGER,
  name TEXT NOT NULL,
  media_type TEXT NOT NULL,
  byte_size INTEGER NOT NULL,
  width INTEGER NOT NULL,
  height INTEGER NOT NULL,
  data BLOB NOT NULL,
  UNIQUE (message_id, ordinal)
);
CREATE INDEX idx_chat_attachments_owner ON chat_attachments(conversation_id, message_id, ordinal);
