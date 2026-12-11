-- Goal v2：版本化完成标准、证据验收、修订与活动时间。
-- v1 记录保留原绝对截止时间语义，仅补充可读取的默认字段。
ALTER TABLE goals ADD COLUMN schema_version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE goals ADD COLUMN criterion_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE goals ADD COLUMN execution_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE goals ADD COLUMN stop_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE goals ADD COLUMN request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN active_duration_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE goals ADD COLUMN active_started_at DATETIME;
ALTER TABLE goals ADD COLUMN active_heartbeat_at DATETIME;

CREATE UNIQUE INDEX idx_goals_v2_one_unfinished
  ON goals(conversation_id) WHERE schema_version = 2 AND status IN ('active','paused','blocked','awaiting_review');
CREATE UNIQUE INDEX idx_goals_v2_request
  ON goals(conversation_id, request_id) WHERE schema_version = 2 AND request_id <> '';

CREATE TABLE goal_criterion_sets (
  goal_id TEXT NOT NULL REFERENCES goals(id) ON DELETE CASCADE,
  revision INTEGER NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('user','agent','mixed')),
  confirmed_by_user INTEGER NOT NULL DEFAULT 0 CHECK (confirmed_by_user IN (0,1)),
  created_at DATETIME NOT NULL,
  PRIMARY KEY (goal_id, revision)
);

CREATE TABLE goal_criterion_items (
  goal_id TEXT NOT NULL REFERENCES goals(id) ON DELETE CASCADE,
  criterion_revision INTEGER NOT NULL,
  item_id TEXT NOT NULL,
  text TEXT NOT NULL,
  required INTEGER NOT NULL DEFAULT 1 CHECK (required IN (0,1)),
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','satisfied','unknown')),
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (goal_id, criterion_revision, item_id)
);

CREATE TABLE goal_evidence (
  id TEXT PRIMARY KEY,
  goal_id TEXT NOT NULL REFERENCES goals(id) ON DELETE CASCADE,
  criterion_id TEXT NOT NULL,
  criterion_revision INTEGER NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('run_verification','file','artifact','work_item','user_confirmation')),
  ref_id TEXT NOT NULL,
  run_id TEXT NOT NULL DEFAULT '',
  revision INTEGER NOT NULL DEFAULT 0,
  summary TEXT NOT NULL DEFAULT '',
  created_at DATETIME NOT NULL,
  UNIQUE (goal_id, criterion_id, criterion_revision, kind, ref_id, run_id)
);
CREATE INDEX idx_goal_evidence_goal ON goal_evidence(goal_id, criterion_revision, criterion_id);

CREATE TABLE goal_judgments (
  goal_id TEXT NOT NULL REFERENCES goals(id) ON DELETE CASCADE,
  criterion_revision INTEGER NOT NULL,
  run_id TEXT NOT NULL,
  decision TEXT NOT NULL CHECK (decision IN ('continue','awaiting_review')),
  reason TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (goal_id, criterion_revision, run_id)
);

INSERT INTO goal_criterion_sets (goal_id, revision, source, confirmed_by_user, created_at)
SELECT id, 1, CASE WHEN trim(criterion) = '' THEN 'agent' ELSE 'user' END,
       CASE WHEN trim(criterion) = '' THEN 0 ELSE 1 END, created_at FROM goals;
INSERT INTO goal_criterion_items (goal_id, criterion_revision, item_id, text, required, status, created_at, updated_at)
SELECT id, 1, 'legacy-criterion', criterion, 1, 'pending', created_at, updated_at FROM goals;
