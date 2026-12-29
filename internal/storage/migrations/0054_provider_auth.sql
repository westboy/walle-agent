-- Codex 账户认证与订阅计量：旧 Provider 默认保持 API Key 语义。
ALTER TABLE providers ADD COLUMN auth_kind TEXT NOT NULL DEFAULT 'api_key';
ALTER TABLE providers ADD COLUMN account_id TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN account_label TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN auth_status TEXT NOT NULL DEFAULT 'ready';
ALTER TABLE providers ADD COLUMN auth_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN credential_expires_at DATETIME;
ALTER TABLE providers ADD COLUMN auth_metadata_json TEXT NOT NULL DEFAULT '{}';

CREATE INDEX idx_providers_auth_account
  ON providers(auth_kind, account_id);

ALTER TABLE model_usage_attempts
  ADD COLUMN billing_kind TEXT NOT NULL DEFAULT 'api';

-- 保持既有列顺序，在 legacy 标记后追加计价语义。
DROP VIEW metered_usage_ledger;
CREATE VIEW metered_usage_ledger AS
  SELECT id,run_id,owner_conversation_id,provider_id,model,started_at AS created_at,purpose,state,run_source,
    input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,currency,cost_estimate,0 AS legacy,
    billing_kind
  FROM model_usage_attempts
  UNION ALL
  SELECT u.id,u.run_id,u.owner_conversation_id,u.provider_id,u.model,u.created_at,'legacy','legacy',
    COALESCE((SELECT source FROM runs WHERE id = u.run_id),'legacy'),
    u.input_tokens,u.output_tokens,NULL,NULL,NULL,COALESCE(u.price_currency,''),
    CASE WHEN u.cost_estimate > 0 OR u.price_currency IS NOT NULL THEN u.cost_estimate END,1,
    'api'
  FROM usage_records u WHERE NOT EXISTS (SELECT 1 FROM model_usage_attempts a WHERE a.run_id = u.run_id);
