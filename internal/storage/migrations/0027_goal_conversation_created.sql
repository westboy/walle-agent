-- 占位标题按会话读取最早的目标，避免在加载侧栏时为每个会话扫描全部目标。
CREATE INDEX idx_goals_conversation_created ON goals(conversation_id, created_at);
