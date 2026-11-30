-- 0011_artifacts.sql（M5 T6 Artifacts 产物面板）
-- 契约：只追加迁移（工程契约 §5.1），禁止修改已应用迁移。
-- artifacts 为版本化产物的头记录（current_version 指向最新版本号）；
-- artifact_versions 为 append-only 版本内容（只 INSERT，更新即 version+1 新行，设计 M5 D7）。
-- 删除会话/产物经 FK ON DELETE CASCADE 级联（foreign_keys=ON 已开启）。

CREATE TABLE artifacts (
  id              TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  run_id          TEXT NOT NULL DEFAULT '',      -- 产生产物的 Run ID（工具保存时回填）
  title           TEXT NOT NULL DEFAULT '',
  type            TEXT NOT NULL DEFAULT 'markdown', -- markdown / code / html / svg
  current_version INTEGER NOT NULL DEFAULT 1,
  created_at      DATETIME NOT NULL
);
CREATE INDEX idx_artifacts_conv ON artifacts(conversation_id, created_at);

CREATE TABLE artifact_versions (
  id          TEXT PRIMARY KEY,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  version     INTEGER NOT NULL,
  content     TEXT NOT NULL,
  created_at  DATETIME NOT NULL
);
CREATE INDEX idx_artifact_versions ON artifact_versions(artifact_id, version);
