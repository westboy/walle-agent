-- 0039_task_operation_review_required.sql
-- 契约：只追加迁移（工程契约 §5.1）。是否人工核验由可信操作准入边界显式登记。
ALTER TABLE conversation_task_operations ADD COLUMN review_required INTEGER NOT NULL DEFAULT 0;

-- 模型驱动的新尝试复用操作身份；高风险重试链仍由 retry_of 唯一索引串行化。
DROP INDEX idx_task_original_operation;
CREATE INDEX idx_task_original_operation ON conversation_task_operations(task_id, operation_key) WHERE retry_of IS NULL;

-- 仅保留旧版扩展未决操作的保守核验状态；普通内置工具不继承全局阻塞。
UPDATE conversation_task_operations
SET review_required = 1
WHERE status IN ('pending', 'unknown')
  AND tool_name NOT IN (
    'web_fetch','file_read','dir_list','grep','file_write','shell_exec',
    'save_artifact','save_memory','load_skill','recall_memory','knowledge_search',
    'TaskCreate','TaskList','TaskGet','TaskUpdate','TaskComplete','run_program'
  );
