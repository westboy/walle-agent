-- M3：任务关联目标会话（调度任务执行时需要）
ALTER TABLE tasks ADD COLUMN conversation_id TEXT NOT NULL DEFAULT '';
