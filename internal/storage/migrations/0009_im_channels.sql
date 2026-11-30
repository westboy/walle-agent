-- M6 T7：IM 远程控制渠道与配对绑定
-- 契约：迁移只追加；webhook_url 内含密钥，日志与轨迹禁打印全串。
CREATE TABLE im_channels (
  id          TEXT PRIMARY KEY,
  platform    TEXT NOT NULL,            -- feishu / wecom
  name        TEXT NOT NULL,
  direction   TEXT NOT NULL,            -- inbound / outbound
  app_id      TEXT NOT NULL DEFAULT '', -- 飞书 inbound：App ID
  webhook_url TEXT NOT NULL DEFAULT '', -- outbound：群机器人 Webhook（内含 key，掩码显示、日志禁打印）
  secret_ref  TEXT NOT NULL DEFAULT '', -- Keychain 引用：飞书 App Secret（inbound）/ 加签 secret（outbound，可选）
  bind_code   TEXT NOT NULL DEFAULT '', -- inbound 配对码（6 位，可重置）
  enabled     INTEGER NOT NULL DEFAULT 1,
  created_at  DATETIME NOT NULL
);
CREATE TABLE im_bindings (
  id         TEXT PRIMARY KEY,
  channel_id TEXT NOT NULL REFERENCES im_channels(id) ON DELETE CASCADE,
  open_id    TEXT NOT NULL,
  bound_at   DATETIME NOT NULL,
  UNIQUE(channel_id, open_id)
);
CREATE INDEX idx_im_bindings_channel ON im_bindings(channel_id);
