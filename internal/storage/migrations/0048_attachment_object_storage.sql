-- 附件对象存储契约：SQLite 只保留归属与对象元数据，二进制迁移到独立存储。
-- 旧行以 sqlite provider 保留 BLOB，由应用启动时逐行迁移；已应用迁移冻结。
CREATE TABLE chat_attachments_new (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  message_id TEXT REFERENCES messages(id) ON DELETE CASCADE,
  ordinal INTEGER,
  name TEXT NOT NULL,
  media_type TEXT NOT NULL,
  byte_size INTEGER NOT NULL,
  width INTEGER NOT NULL,
  height INTEGER NOT NULL,
  data BLOB,
  storage_provider TEXT NOT NULL DEFAULT 'sqlite',
  storage_root TEXT NOT NULL DEFAULT '',
  storage_key TEXT NOT NULL DEFAULT '',
  sha256 TEXT NOT NULL DEFAULT '',
  UNIQUE (message_id, ordinal)
);

INSERT INTO chat_attachments_new (
  id, conversation_id, message_id, ordinal, name, media_type, byte_size,
  width, height, data, storage_provider, storage_root, storage_key, sha256
)
SELECT
  id, conversation_id, message_id, ordinal, name, media_type, byte_size,
  width, height, data, 'sqlite', '', '', ''
FROM chat_attachments;

DROP TABLE chat_attachments;
ALTER TABLE chat_attachments_new RENAME TO chat_attachments;

CREATE INDEX idx_chat_attachments_owner
  ON chat_attachments(conversation_id, message_id, ordinal);
CREATE INDEX idx_chat_attachments_object
  ON chat_attachments(storage_provider, storage_root, storage_key);
