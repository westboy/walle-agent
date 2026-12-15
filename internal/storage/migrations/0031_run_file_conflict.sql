-- 仅记录收尾时发现的偏差，不覆盖受管写入的哈希、补丁或原文引用。
ALTER TABLE run_files ADD COLUMN undo_blocker TEXT NOT NULL DEFAULT '';
