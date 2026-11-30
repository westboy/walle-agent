-- M4：MCP Server 配置
CREATE TABLE mcp_servers (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  transport  TEXT NOT NULL DEFAULT 'stdio',   -- stdio / sse / streamable-http
  command    TEXT NOT NULL DEFAULT '',        -- stdio：启动命令（npx/uvx/可执行文件）
  args       TEXT NOT NULL DEFAULT '',        -- stdio：参数（JSON 数组）
  env        TEXT NOT NULL DEFAULT '',        -- 环境变量（JSON 对象）
  url        TEXT NOT NULL DEFAULT '',        -- sse / streamable-http：端点
  headers    TEXT NOT NULL DEFAULT '',        -- HTTP 头（JSON 对象）
  enabled    INTEGER NOT NULL DEFAULT 1,
  status     TEXT NOT NULL DEFAULT 'disconnected', -- connected / disconnected / error
  last_error TEXT NOT NULL DEFAULT '',
  tool_count INTEGER NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL
);
