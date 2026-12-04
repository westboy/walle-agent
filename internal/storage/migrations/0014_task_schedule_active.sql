-- 周期计划的启用状态独立于最近一次执行状态。
-- 契约：迁移只追加，既有已取消周期任务保持停用。
ALTER TABLE tasks ADD COLUMN schedule_active INTEGER NOT NULL DEFAULT 0;

UPDATE tasks SET schedule_active = 1 WHERE type = 'cron' AND status <> 'cancelled';
