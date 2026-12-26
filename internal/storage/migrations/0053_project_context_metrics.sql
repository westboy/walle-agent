-- Phase 3：项目上下文实验指标。仅保存聚合计数和稳定工作区哈希，不保存路径、参数或内容。
CREATE TABLE project_context_runs (
  run_id            TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  variant           TEXT NOT NULL,
  workspace_key     TEXT NOT NULL,
  map_calls         INTEGER NOT NULL DEFAULT 0 CHECK (map_calls >= 0),
  map_cache_hits    INTEGER NOT NULL DEFAULT 0 CHECK (map_cache_hits >= 0),
  map_output_tokens INTEGER NOT NULL DEFAULT 0 CHECK (map_output_tokens >= 0),
  dir_list_calls    INTEGER NOT NULL DEFAULT 0 CHECK (dir_list_calls >= 0),
  grep_calls        INTEGER NOT NULL DEFAULT 0 CHECK (grep_calls >= 0),
  file_read_calls   INTEGER NOT NULL DEFAULT 0 CHECK (file_read_calls >= 0),
  tool_calls        INTEGER NOT NULL DEFAULT 0 CHECK (tool_calls >= 0),
  model_rounds      INTEGER NOT NULL DEFAULT 0 CHECK (model_rounds >= 0),
  created_at        DATETIME NOT NULL
);

CREATE INDEX idx_project_context_runs_variant
  ON project_context_runs(variant, created_at, run_id);
CREATE INDEX idx_project_context_runs_workspace
  ON project_context_runs(workspace_key, created_at, run_id);
