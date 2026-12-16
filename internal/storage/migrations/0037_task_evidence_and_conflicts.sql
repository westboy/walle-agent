-- 契约冻结：只保存受限引用、版本和哈希。重试消费由 retry_of 唯一索引串行化。
ALTER TABLE conversation_task_operations ADD COLUMN conflict_version TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation_task_completions ADD COLUMN expected_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversation_task_completions ADD COLUMN file_evidence_json TEXT NOT NULL DEFAULT '[]';

-- 旧冲突没有用户确认过的版本，不能当作普通参数错误直接重放。
UPDATE conversation_task_operations SET conflict_version='unverified'
WHERE tool_name='file_write' AND status='failed' AND not_started=1
  AND json_extract(CASE WHEN json_valid(evidence) THEN evidence ELSE '{}' END, '$.reason')='write_conflict';

CREATE TABLE conversation_task_corrections (
  completion_id TEXT NOT NULL REFERENCES conversation_task_completions(id) ON DELETE CASCADE,
  rejected_id TEXT NOT NULL,
  rejected_revision INTEGER NOT NULL,
  replacement_id TEXT NOT NULL,
  replacement_revision INTEGER NOT NULL,
  PRIMARY KEY (rejected_id, rejected_revision),
  UNIQUE (completion_id, replacement_id),
  FOREIGN KEY (rejected_id, rejected_revision) REFERENCES conversation_task_operation_resolutions(operation_id,task_revision),
  FOREIGN KEY (replacement_id, replacement_revision) REFERENCES conversation_task_operation_resolutions(operation_id,task_revision)
);

-- 操作行可在同键重试时复用，登记历史保留实际来源。
CREATE TABLE conversation_task_attempts (
  id TEXT PRIMARY KEY,
  operation_id TEXT NOT NULL REFERENCES conversation_task_operations(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL,
  task_revision INTEGER NOT NULL,
  created_at DATETIME NOT NULL
);
