-- 0044_task_supersession_multiple_rejections.sql
-- 0043 错误地把 replacement 设为唯一：同一份成功回执可以按严格修订顺序
-- 替代同一工作项、同一路径下的多个历史写前拒绝。此处重建表以移除该约束，
-- 保留主键、外键、检查条件与已有关系；已应用迁移不得修改。
ALTER TABLE conversation_task_operation_supersessions
  RENAME TO conversation_task_operation_supersessions_v43;

CREATE TABLE conversation_task_operation_supersessions (
  rejected_operation_id TEXT NOT NULL,
  rejected_result_revision INTEGER NOT NULL,
  replacement_operation_id TEXT NOT NULL,
  replacement_result_revision INTEGER NOT NULL,
  task_revision INTEGER NOT NULL,
  reason_code TEXT NOT NULL,
  PRIMARY KEY (rejected_operation_id, rejected_result_revision),
  FOREIGN KEY (rejected_operation_id, rejected_result_revision)
    REFERENCES conversation_task_operation_resolutions(operation_id, task_revision) ON DELETE CASCADE,
  FOREIGN KEY (replacement_operation_id, replacement_result_revision)
    REFERENCES conversation_task_operation_resolutions(operation_id, task_revision) ON DELETE CASCADE,
  FOREIGN KEY (rejected_operation_id, task_revision)
    REFERENCES conversation_task_operation_resolutions(operation_id, task_revision) ON DELETE CASCADE,
  CHECK (rejected_result_revision < replacement_result_revision),
  CHECK (replacement_result_revision < task_revision)
);

INSERT INTO conversation_task_operation_supersessions
  (rejected_operation_id,rejected_result_revision,replacement_operation_id,replacement_result_revision,task_revision,reason_code)
SELECT rejected_operation_id,rejected_result_revision,replacement_operation_id,replacement_result_revision,task_revision,reason_code
FROM conversation_task_operation_supersessions_v43;

DROP TABLE conversation_task_operation_supersessions_v43;

CREATE INDEX idx_task_supersessions_replacement
  ON conversation_task_operation_supersessions(replacement_operation_id, replacement_result_revision);
