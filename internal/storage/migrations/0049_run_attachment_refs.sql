-- 附件跨轮次引用契约：附件永不过期，Run 记录实际发送的新附件、显式引用与自动继承。
-- endpoint_hash 仅保存发送端点的 SHA-256；旧数据为空时不允许自动继承。
-- 已应用迁移冻结。
ALTER TABLE chat_attachments ADD COLUMN endpoint_hash TEXT NOT NULL DEFAULT '';

CREATE TABLE run_attachment_refs (
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  attachment_id TEXT NOT NULL REFERENCES chat_attachments(id) ON DELETE CASCADE,
  source TEXT NOT NULL CHECK (source IN ('new', 'explicit', 'inherited')),
  ordinal INTEGER NOT NULL,
  endpoint_hash TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (run_id, attachment_id)
);

CREATE INDEX idx_run_attachment_refs_attachment
  ON run_attachment_refs(attachment_id, run_id);
CREATE INDEX idx_run_attachment_refs_run
  ON run_attachment_refs(run_id, ordinal);
