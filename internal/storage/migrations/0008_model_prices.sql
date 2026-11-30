-- M5 用量报表（T8）：模型价格表 + 用量聚合所需索引
-- model_prices 是成本估算的唯一事实来源（设计 D8）：UsageRepo.Create 写入时按
-- (provider_id, model) 查表估算 cost_estimate；未命中记 0，报表标注"未配置价格"。
CREATE TABLE model_prices (
  provider_id        TEXT NOT NULL,
  model              TEXT NOT NULL,
  input_per_million  REAL NOT NULL DEFAULT 0,   -- 每百万输入 token 价格
  output_per_million REAL NOT NULL DEFAULT 0,   -- 每百万输出 token 价格
  currency           TEXT NOT NULL DEFAULT 'CNY',
  note               TEXT NOT NULL DEFAULT '',
  updated_at         DATETIME NOT NULL,
  PRIMARY KEY (provider_id, model)
);

-- 用量报表按创建时间范围聚合（按日/区间总量）
CREATE INDEX idx_usage_created ON usage_records(created_at);

-- 按会话聚合经 messages.run_id 归属用量记录
CREATE INDEX idx_messages_run ON messages(run_id);
