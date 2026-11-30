-- M6 T5：Git Worktree 并行子智能体隔离登记。
-- 契约：本文件只追加不修改（工程契约 §5.1）；worktree 目录固定 <workspace>/.worktrees/<task-id>，
-- 分支固定 walle/task-<task-id>（设计文档 M6 D2）。
CREATE TABLE worktrees (
  id          TEXT PRIMARY KEY,
  task_id     TEXT NOT NULL,                -- 子任务 ID（批次内唯一，决定目录与分支名）
  run_id      TEXT NOT NULL DEFAULT '',     -- 子智能体 Run ID（回填）
  conv_id     TEXT NOT NULL DEFAULT '',     -- 隐藏子会话 ID（回填）
  path        TEXT NOT NULL,                -- worktree 绝对路径
  branch      TEXT NOT NULL,                -- 分支名 walle/task-<task-id>
  status      TEXT NOT NULL DEFAULT 'active', -- active / merged / discarded / failed
  summary     TEXT NOT NULL DEFAULT '',     -- diff 变更摘要（文件清单 + 增删行数）
  created_at  DATETIME NOT NULL,
  finished_at DATETIME                      -- 终态（merged/discarded/failed）时间；active 为 NULL
);
CREATE INDEX idx_worktrees_task_id ON worktrees(task_id);
CREATE INDEX idx_worktrees_status ON worktrees(status);
