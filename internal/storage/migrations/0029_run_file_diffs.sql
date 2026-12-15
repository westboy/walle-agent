-- 空状态表示历史文件记录没有捕获差异。沿用 run_files 的归属、唯一键和级联删除。
ALTER TABLE run_files ADD COLUMN diff_state TEXT NOT NULL DEFAULT '';
ALTER TABLE run_files ADD COLUMN diff_text TEXT NOT NULL DEFAULT '';
ALTER TABLE run_files ADD COLUMN added INTEGER NOT NULL DEFAULT 0;
ALTER TABLE run_files ADD COLUMN removed INTEGER NOT NULL DEFAULT 0;
