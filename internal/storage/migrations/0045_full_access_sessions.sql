-- 契约冻结：会话级完全访问授权与 Run 回执。
-- 旧 run_full_access 行保留实际到期时间；新行必须引用会话授权且不设到期时间。
CREATE TABLE full_access_sessions (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects(id) ON DELETE SET NULL,
  first_run_id TEXT NOT NULL UNIQUE REFERENCES runs(id) ON DELETE CASCADE,
  scope_digest TEXT NOT NULL CHECK (length(trim(scope_digest)) > 0),
  confirmed_at DATETIME NOT NULL CHECK (length(trim(confirmed_at)) > 0),
  state TEXT NOT NULL CHECK (state IN ('active', 'revoked', 'interrupted')),
  finished_at DATETIME,
  reason TEXT NOT NULL DEFAULT '',
  revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
  CHECK (
    (state = 'active' AND finished_at IS NULL AND reason = '')
    OR
    (state IN ('revoked', 'interrupted') AND finished_at IS NOT NULL AND length(trim(reason)) > 0)
  )
);

CREATE UNIQUE INDEX full_access_sessions_one_active
  ON full_access_sessions(conversation_id)
  WHERE state = 'active';

CREATE TABLE run_full_access_new (
  run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  id TEXT NOT NULL UNIQUE,
  preparation_digest TEXT NOT NULL UNIQUE,
  snapshot_json TEXT NOT NULL,
  user_message_id TEXT NOT NULL,
  assistant_message_id TEXT NOT NULL,
  confirmed_at DATETIME NOT NULL CHECK (length(trim(confirmed_at)) > 0),
  session_id TEXT REFERENCES full_access_sessions(id) ON DELETE CASCADE,
  expires_at DATETIME,
  revoked_at DATETIME,
  finished_at DATETIME,
  state TEXT NOT NULL CHECK (state IN ('active', 'revoked', 'expired', 'ended')),
  reason TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL DEFAULT 'pending' CHECK (outcome IN ('pending', 'checked', 'needs_review')),
  revision INTEGER NOT NULL DEFAULT 1,
  CHECK (
    (session_id IS NULL AND expires_at IS NOT NULL AND length(trim(expires_at)) > 0)
    OR
    (session_id IS NOT NULL AND expires_at IS NULL)
  )
);

INSERT INTO run_full_access_new (
  run_id, id, preparation_digest, snapshot_json, user_message_id, assistant_message_id,
  confirmed_at, session_id, expires_at, revoked_at, finished_at, state, reason, outcome, revision
)
SELECT
  run_id, id, preparation_digest, snapshot_json, user_message_id, assistant_message_id,
  confirmed_at, NULL, expires_at, revoked_at, finished_at, state, reason, outcome, revision
FROM run_full_access;

DROP TABLE run_full_access;
ALTER TABLE run_full_access_new RENAME TO run_full_access;

CREATE INDEX run_full_access_session ON run_full_access(session_id);
