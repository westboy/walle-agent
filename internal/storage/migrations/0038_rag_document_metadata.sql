-- 0038_rag_document_metadata.sql（M5 知识库体验重构）
-- 契约：只追加迁移（工程契约 §5.1），用于重复导入识别、源文件状态和可恢复错误。
-- 既有文档保持空元数据，首次重新导入或重新嵌入时补齐，不修改历史文档状态。

ALTER TABLE documents ADD COLUMN content_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE documents ADD COLUMN size_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE documents ADD COLUMN source_modified_at TEXT NOT NULL DEFAULT '';
ALTER TABLE documents ADD COLUMN updated_at TEXT NOT NULL DEFAULT '';
ALTER TABLE documents ADD COLUMN error_code TEXT NOT NULL DEFAULT '';
ALTER TABLE documents ADD COLUMN error_action TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_documents_content_hash ON documents(content_hash);
