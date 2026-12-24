-- 附件交付方式：inline 内容内联进模型上下文，workspace 原件在 Run 启动时交付到会话工作区。
-- 旧数据默认 inline，保持既有内联行为不变。
ALTER TABLE chat_attachments ADD COLUMN delivery TEXT NOT NULL DEFAULT 'inline';
