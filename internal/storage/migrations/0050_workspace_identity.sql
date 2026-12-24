-- 主工作区目录身份：项目与会话绑定后固定，目录被替换时拒绝继续访问。
-- 旧数据先保留空身份，由 workspace Resolver 在首次成功打开时回填；新绑定必须写入身份。
ALTER TABLE projects ADD COLUMN identity TEXT NOT NULL DEFAULT '';

ALTER TABLE conversations ADD COLUMN workspace_identity TEXT NOT NULL DEFAULT '';
