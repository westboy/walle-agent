-- 0052_repair_full_access_write_rejection_paths.sql
-- 契约冻结：只追加迁移（工程契约 §5.1）。
-- 旧版完全访问曾清空写前拒绝的目标路径，导致已知未执行的回执无法进入统一结算。
-- 仅从可信 JSON 回执恢复主工作区相对路径；绝对路径、父目录跳转、写冲突和已结算记录保持原样。
WITH candidate AS (
  SELECT
    id,
    json_extract(CASE WHEN json_valid(evidence) THEN evidence ELSE '{}' END, '$.path') AS path,
    replace(json_extract(CASE WHEN json_valid(evidence) THEN evidence ELSE '{}' END, '$.path'), '\', '/') AS normalized
  FROM conversation_task_operations
  WHERE tool_name = 'file_write'
    AND status = 'failed'
    AND not_started = 1
    AND target_path = ''
    AND conflict_version = ''
    AND accepted_failure = 0
    AND superseded = 0
    AND work_item_id IS NOT NULL
    AND work_item_id <> ''
    AND scope <> ''
    AND json_valid(evidence)
    AND json_type(CASE WHEN json_valid(evidence) THEN evidence ELSE '{}' END, '$.path') = 'text'
    AND json_extract(CASE WHEN json_valid(evidence) THEN evidence ELSE '{}' END, '$.path') <> ''
)
UPDATE conversation_task_operations
SET target_path = (SELECT path FROM candidate WHERE candidate.id = conversation_task_operations.id)
WHERE target_path = ''
  AND id IN (
    SELECT id
    FROM candidate
    WHERE normalized NOT LIKE '/%'
      AND normalized NOT LIKE '%:%'
      AND normalized <> '..'
      AND normalized NOT LIKE '../%'
      AND normalized NOT LIKE '%/../%'
      AND normalized NOT LIKE '%/..'
  );
