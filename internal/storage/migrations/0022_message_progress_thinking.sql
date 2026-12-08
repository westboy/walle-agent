ALTER TABLE message_progress_parts
  ADD COLUMN is_thinking INTEGER NOT NULL DEFAULT 0 CHECK (is_thinking IN (0,1));
