-- 目标验收方式和按轮保存的逐项判断。只追加，既有标准沿用自动核验，旧判断没有逐项引用。
ALTER TABLE goal_criterion_items ADD COLUMN verification TEXT NOT NULL DEFAULT 'auto'
    CHECK (verification IN ('auto','artifact','semantic','manual'));
ALTER TABLE goal_judgments ADD COLUMN items_json TEXT NOT NULL DEFAULT '[]';
