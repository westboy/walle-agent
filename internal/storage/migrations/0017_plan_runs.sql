-- Phase 2：计划链、不可变计划版本、Run 与结果证据。
-- 契约：迁移应用后冻结，后续 schema 变更继续追加迁移。
CREATE TABLE plans (
  id                TEXT PRIMARY KEY,
  conversation_id   TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  project_id        TEXT REFERENCES projects(id) ON DELETE SET NULL,
  current_version   INTEGER NOT NULL DEFAULT 0,
  status            TEXT NOT NULL CHECK (status IN ('draft', 'refining', 'awaiting', 'confirmed', 'needs_update', 'interrupted', 'done', 'cancelled')),
  generation_run_id TEXT,
  revision          INTEGER NOT NULL DEFAULT 0,
  created_at        DATETIME NOT NULL,
  updated_at        DATETIME NOT NULL
);

CREATE UNIQUE INDEX idx_plans_one_unfinished
  ON plans(conversation_id)
  WHERE status NOT IN ('done', 'cancelled');
CREATE INDEX idx_plans_project ON plans(project_id, updated_at);

CREATE TABLE runs (
  id               TEXT PRIMARY KEY,
  conversation_id  TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  project_id       TEXT REFERENCES projects(id) ON DELETE SET NULL,
  source           TEXT NOT NULL,
  status           TEXT NOT NULL CHECK (status IN ('pending', 'running', 'done', 'failed', 'cancelled', 'interrupted')),
  plan_id          TEXT REFERENCES plans(id) ON DELETE SET NULL,
  plan_version     INTEGER,
  parent_run_id    TEXT,
  failure_phase    TEXT NOT NULL DEFAULT '',
  failure_reason   TEXT NOT NULL DEFAULT '',
  model_ref        TEXT NOT NULL DEFAULT '',
  endpoint_id      TEXT NOT NULL DEFAULT '',
  preset_id        TEXT NOT NULL DEFAULT '',
  workspace_path   TEXT NOT NULL DEFAULT '',
  workspace_mode   TEXT NOT NULL DEFAULT '',
  config_json      TEXT NOT NULL DEFAULT '{}',
  created_at       DATETIME NOT NULL,
  claimed_at       DATETIME,
  finished_at      DATETIME,
  updated_at       DATETIME NOT NULL
);

CREATE UNIQUE INDEX idx_runs_one_implementation
  ON runs(plan_id, plan_version)
  WHERE source = 'plan_implementation' AND plan_id IS NOT NULL;
CREATE INDEX idx_runs_conversation ON runs(conversation_id, created_at);
CREATE INDEX idx_runs_status ON runs(status, updated_at);
CREATE INDEX idx_runs_plan ON runs(plan_id, plan_version);
CREATE INDEX idx_runs_parent ON runs(parent_run_id);

CREATE TABLE plan_versions (
  plan_id          TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
  version          INTEGER NOT NULL,
  body             TEXT NOT NULL,
  structured_json  TEXT NOT NULL DEFAULT '{}',
  planning_run_id  TEXT REFERENCES runs(id) ON DELETE SET NULL,
  workspace_path   TEXT NOT NULL DEFAULT '',
  workspace_mode   TEXT NOT NULL DEFAULT '',
  baseline_json    TEXT NOT NULL DEFAULT '{}',
  config_json      TEXT NOT NULL DEFAULT '{}',
  created_at       DATETIME NOT NULL,
  PRIMARY KEY (plan_id, version)
);

CREATE INDEX idx_plan_versions_run ON plan_versions(planning_run_id);
CREATE TRIGGER trg_plan_versions_immutable
BEFORE UPDATE ON plan_versions
BEGIN
  SELECT RAISE(ABORT, 'plan versions are immutable');
END;

CREATE TABLE run_validations (
  id             TEXT PRIMARY KEY,
  run_id         TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  plan_id        TEXT,
  plan_version   INTEGER,
  item_id        TEXT NOT NULL,
  action         TEXT NOT NULL,
  call_id        TEXT NOT NULL DEFAULT '',
  started_at     DATETIME,
  finished_at    DATETIME,
  status         TEXT NOT NULL CHECK (status IN ('passed', 'failed', 'not_run', 'unknown', 'cancelled')),
  exit_code      INTEGER,
  summary        TEXT NOT NULL DEFAULT '',
  created_at     DATETIME NOT NULL
);

CREATE INDEX idx_run_validations_run ON run_validations(run_id, created_at);
CREATE INDEX idx_run_validations_item ON run_validations(run_id, item_id, call_id);

CREATE TABLE run_files (
  id              TEXT PRIMARY KEY,
  run_id          TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  workspace_path  TEXT NOT NULL,
  relative_path   TEXT NOT NULL,
  source          TEXT NOT NULL,
  created_at      DATETIME NOT NULL,
  UNIQUE (run_id, workspace_path, relative_path, source)
);

CREATE INDEX idx_run_files_run ON run_files(run_id, created_at);

CREATE TABLE run_artifacts (
  id          TEXT PRIMARY KEY,
  run_id      TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  version     INTEGER NOT NULL,
  created_at  DATETIME NOT NULL,
  UNIQUE (run_id, artifact_id, version)
);

CREATE INDEX idx_run_artifacts_run ON run_artifacts(run_id, created_at);
