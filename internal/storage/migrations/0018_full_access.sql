CREATE TABLE run_full_access (
  run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  id TEXT NOT NULL UNIQUE,
  preparation_digest TEXT NOT NULL UNIQUE,
  snapshot_json TEXT NOT NULL,
  user_message_id TEXT NOT NULL,
  assistant_message_id TEXT NOT NULL,
  confirmed_at DATETIME NOT NULL,
  expires_at DATETIME NOT NULL,
  revoked_at DATETIME,
  finished_at DATETIME,
  state TEXT NOT NULL CHECK (state IN ('active', 'revoked', 'expired', 'ended')),
  reason TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL DEFAULT 'pending' CHECK (outcome IN ('pending', 'checked', 'needs_review')),
  revision INTEGER NOT NULL DEFAULT 1
);
