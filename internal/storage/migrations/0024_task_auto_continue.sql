-- Ordinary conversation tasks keep an internal execution budget. These values are
-- deliberately not user-facing configuration; they only bound automatic work.
ALTER TABLE conversation_tasks ADD COLUMN max_turns INTEGER NOT NULL DEFAULT 10 CHECK (max_turns > 0);
ALTER TABLE conversation_tasks ADD COLUMN max_tokens INTEGER NOT NULL DEFAULT 200000 CHECK (max_tokens > 0);
ALTER TABLE conversation_tasks ADD COLUMN max_duration_ms INTEGER NOT NULL DEFAULT 1800000 CHECK (max_duration_ms > 0);
