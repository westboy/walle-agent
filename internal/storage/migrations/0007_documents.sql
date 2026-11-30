-- 0007_documents.sql（M5 T2 RAG 知识库）
-- 契约：只追加迁移（工程契约 §5.1），禁止修改已应用迁移。
-- documents/chunks 为架构文档 §3.2 预留但 0001 未建的表，本迁移补齐（设计 D1）：
-- chunks.embedding 以 float32 小端 BLOB 存储，检索走 Go 侧暴力余弦（sqlite-vec 为规模演进项）。

CREATE TABLE documents (
  id              TEXT PRIMARY KEY,
  name            TEXT NOT NULL,
  path            TEXT NOT NULL DEFAULT '',
  mime            TEXT NOT NULL DEFAULT '',
  status          TEXT NOT NULL DEFAULT 'pending',   -- pending / ready / stale / error
  chunk_count     INTEGER NOT NULL DEFAULT 0,
  embedding_model TEXT NOT NULL DEFAULT '',          -- 嵌入模型引用；与当前设置不符 → stale
  error           TEXT NOT NULL DEFAULT '',
  created_at      DATETIME NOT NULL
);

CREATE TABLE chunks (
  id          TEXT PRIMARY KEY,
  document_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL,
  content     TEXT NOT NULL,
  embedding   BLOB,                                  -- float32 小端序列化
  created_at  DATETIME NOT NULL
);
CREATE INDEX idx_chunks_document ON chunks(document_id, seq);
