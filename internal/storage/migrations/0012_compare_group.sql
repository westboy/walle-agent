-- M5 T4：多模型对比影子会话组。
-- 契约：本文件只追加不修改（工程契约 §5.1）；一次对比 = 主会话 + N 个影子会话
-- （archived=1，同 compare_group_id），ConversationRepo.List 的 archived=0 过滤
-- 保证影子会话不出现在会话列表（设计文档 M5 D6）。
ALTER TABLE conversations ADD COLUMN compare_group_id TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_conversations_compare_group ON conversations(compare_group_id);
