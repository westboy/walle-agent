-- 老记录只有审阅差异，不能据此推断可恢复的文件内容。
ALTER TABLE run_files ADD COLUMN before_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE run_files ADD COLUMN after_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE run_files ADD COLUMN undo_state TEXT NOT NULL DEFAULT ''
    CHECK (undo_state IN ('', 'available', 'undone', 'expired'));
