-- 保存 Goal 启动时的执行配置。迁移应用后冻结，后续变更使用新版本。
ALTER TABLE goals ADD COLUMN execution_json TEXT NOT NULL DEFAULT '{}';
