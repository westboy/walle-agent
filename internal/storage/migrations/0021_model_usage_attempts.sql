-- Per-dispatch usage receipts are independent of optional diagnostic events.
ALTER TABLE runs ADD COLUMN metering_conversation_id TEXT;

UPDATE runs SET metering_conversation_id = COALESCE(
  (SELECT m.conversation_id FROM conversations c JOIN messages m ON m.id = c.compare_group_id
    WHERE c.id = runs.conversation_id AND c.archived = 1 AND runs.source = 'compare' AND m.role = 'user'),
  conversation_id);

WITH RECURSIVE ancestry(origin, id, parent_run_id, source, quota_owner, depth) AS (
  SELECT id,id,parent_run_id,source,metering_conversation_id,0 FROM runs WHERE source = 'subagent'
  UNION ALL
  SELECT a.origin,p.id,p.parent_run_id,p.source,p.metering_conversation_id,a.depth + 1
    FROM ancestry a JOIN runs p ON p.id = a.parent_run_id WHERE a.source = 'subagent' AND a.depth < 32
)
UPDATE runs SET metering_conversation_id = COALESCE(
  (SELECT quota_owner FROM ancestry WHERE origin = runs.id AND source <> 'subagent' ORDER BY depth DESC LIMIT 1),
  conversation_id) WHERE source = 'subagent';

ALTER TABLE usage_records ADD COLUMN owner_conversation_id TEXT;
ALTER TABLE usage_records ADD COLUMN price_currency TEXT;
UPDATE usage_records SET owner_conversation_id = COALESCE(
  (SELECT r.metering_conversation_id FROM runs r WHERE r.id = usage_records.run_id),
  (SELECT MIN(m.conversation_id) FROM messages m WHERE m.run_id = usage_records.run_id AND m.role = 'assistant'
    HAVING COUNT(DISTINCT m.conversation_id) = 1));
CREATE INDEX idx_usage_legacy_owner ON usage_records(owner_conversation_id, created_at);

ALTER TABLE model_prices ADD COLUMN cache_read_per_million REAL;
ALTER TABLE model_prices ADD COLUMN cache_write_per_million REAL;

CREATE TABLE usage_observability_revision (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  revision INTEGER NOT NULL CHECK (revision >= 0)
);
INSERT INTO usage_observability_revision (singleton,revision) VALUES (1,0);

CREATE TABLE model_usage_attempts (
  id TEXT PRIMARY KEY,
  logical_request_id TEXT NOT NULL,
  run_id TEXT NOT NULL,
  conversation_id TEXT NOT NULL,
  owner_conversation_id TEXT NOT NULL,
  provider_id TEXT NOT NULL,
  model TEXT NOT NULL,
  run_source TEXT NOT NULL,
  endpoint_id TEXT NOT NULL DEFAULT '',
  purpose TEXT NOT NULL CHECK (purpose IN ('work','history_summary','goal_judge','embedding')),
  state TEXT NOT NULL CHECK (state IN ('prepared','dispatched','completed','failed','cancelled','unknown','not_sent')),
  revision INTEGER NOT NULL,
  started_at DATETIME NOT NULL,
  dispatched_at DATETIME,
  responded_at DATETIME,
  finished_at DATETIME,
  first_output_at DATETIME,
  last_output_at DATETIME,
  estimate_input INTEGER,
  context_window INTEGER,
  input_limit INTEGER,
  reserved_output INTEGER,
  estimate_source TEXT NOT NULL DEFAULT '',
  window_source TEXT NOT NULL DEFAULT '',
  compression TEXT NOT NULL DEFAULT '',
  input_tokens INTEGER,
  output_tokens INTEGER,
  provider_total_tokens INTEGER,
  cache_read_tokens INTEGER,
  cache_write_tokens INTEGER,
  reasoning_tokens INTEGER,
  speed_output_tokens INTEGER,
  speed_duration_ms INTEGER,
  speed_source TEXT,
  speed_scope TEXT,
  price_json TEXT NOT NULL DEFAULT '',
  currency TEXT NOT NULL DEFAULT '',
  cost_estimate REAL
);
CREATE INDEX idx_model_usage_attempt_owner ON model_usage_attempts(owner_conversation_id,started_at,id);
CREATE INDEX idx_model_usage_attempt_run ON model_usage_attempts(run_id,started_at,id);
CREATE INDEX idx_model_usage_attempt_response ON model_usage_attempts(owner_conversation_id,responded_at,id) WHERE responded_at IS NOT NULL;
CREATE INDEX idx_model_usage_attempt_started ON model_usage_attempts(started_at,id);

CREATE TABLE run_usage_metrics (
  run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  started_at DATETIME NOT NULL,
  ttft_ms INTEGER,
  elapsed_ms INTEGER,
  revision INTEGER NOT NULL
);

-- The two sources have disjoint write paths. An observed Run is counted only through its actual request receipts.
CREATE VIEW metered_usage_ledger AS
  SELECT id,run_id,owner_conversation_id,provider_id,model,started_at AS created_at,purpose,state,run_source,
    input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,currency,cost_estimate,0 AS legacy
  FROM model_usage_attempts
  UNION ALL
  SELECT u.id,u.run_id,u.owner_conversation_id,u.provider_id,u.model,u.created_at,'legacy','legacy',
    COALESCE((SELECT source FROM runs WHERE id = u.run_id),'legacy'),
    u.input_tokens,u.output_tokens,NULL,NULL,NULL,COALESCE(u.price_currency,''),
    CASE WHEN u.cost_estimate > 0 OR u.price_currency IS NOT NULL THEN u.cost_estimate END,1
  FROM usage_records u WHERE NOT EXISTS (SELECT 1 FROM model_usage_attempts a WHERE a.run_id = u.run_id);
