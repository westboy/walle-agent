# 飞书依赖裁剪与最小客户端

> - 日期：2026-12-26
> - 基线：`18db315` 及本轮工作树
> - 范围：`internal/remote` 飞书 inbound 长连接与文本回复
> - 目标：移除飞书 SDK 全量 service 依赖，保留现有功能并显著减小桌面 exe

## 1. 背景

原实现导入：

```go
lark "github.com/larksuite/oapi-sdk-go/v3"
larkdispatcher "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
```

其中根包、`ws` 和 `event/dispatcher` 会连带导入大量 `service/*` 包。优化前 `go list -deps ./internal/remote` 中飞书包数量为 **143**，但 walle 实际只使用：

- 飞书长连接 endpoint 获取；
- WebSocket 建连、ping/pong、重连；
- `im.message.receive_v1` 文本消息；
- 事件 ACK；
- 调用消息回复 API。

其余 service、卡片回调、市场应用和 client assertion 能力均未使用。

## 2. 方案

本轮完全移除 `github.com/larksuite/oapi-sdk-go/v3`，改为：

- 标准库 `net/http`：endpoint、租户 Token、消息回复；
- `github.com/gorilla/websocket`：WebSocket 传输；
- 包内最小 protobuf 帧编解码：只实现飞书长连接帧字段；
- 包内最小事件结构：只解析文本消息所需字段。

保留的能力：

| 能力 | 实现 |
|---|---|
| 自建应用长连接 | `POST /callback/ws/endpoint` |
| WebSocket 心跳 | 二进制 `method=0`、`type=ping` / `type=pong` |
| 断线重连 | 服务端 `ReconnectCount/ReconnectInterval/ReconnectNonce` |
| 事件拆包 | `message_id + sum + seq` 重组，5 秒过期 |
| 事件确认 | 保留原帧身份，回写 `code=200` 与 `biz_rt` |
| 消息过滤 | 忽略机器人自身、非文本、空 open_id、空内容 |
| 文本回复 | `POST /open-apis/im/v1/messages/:message_id/reply` |
| Token 管理 | 内存缓存，提前 3 分钟过期；失效码触发一次刷新重试 |

不在本轮范围内：

- 飞书市场应用；
- client assertion / JWT provider；
- 卡片交互回调；
- 除 `im.message.receive_v1` 之外的事件；
- 富文本、图片、文件、语音消息；
- 飞书 SDK 的其他 service API。

如后续需要上述能力，应单独评估依赖增量，不应恢复整包 SDK 导入。

## 3. 协议契约

### 3.1 Endpoint

请求：

```http
POST https://open.feishu.cn/callback/ws/endpoint
Content-Type: application/json
locale: zh
```

```json
{
  "AppID": "cli_xxx",
  "AppSecret": "***"
}
```

响应核心字段：

```json
{
  "code": 0,
  "data": {
    "URL": "wss://...?device_id=...&service_id=...",
    "ClientConfig": {
      "ReconnectCount": -1,
      "ReconnectInterval": 120,
      "ReconnectNonce": 30,
      "PingInterval": 120
    }
  }
}
```

### 3.2 WebSocket 帧

帧使用 protobuf 线格式，当前只声明以下字段：

| 字段 | 编号 | 类型 |
|---|---:|---|
| `SeqID` | 1 | varint，必填 |
| `LogID` | 2 | varint，必填 |
| `service` | 3 | int32，必填 |
| `method` | 4 | int32，必填 |
| `headers` | 5 | repeated message |
| `payload_encoding` | 6 | string |
| `payload_type` | 7 | string |
| `payload` | 8 | bytes |
| `LogIDNew` | 9 | string |

`method=0` 为控制帧，`method=1` 为数据帧。控制帧使用 `type=ping/pong`；数据帧使用 `type=event`。

### 3.3 事件 ACK

收到完整事件并完成本地处理后，保留原帧的 `SeqID/LogID/service/method/message_id/trace_id`，追加 `biz_rt`，并将 payload 替换为：

```json
{"code":200,"headers":null,"data":null}
```

### 3.4 回复 API

Token：

```http
POST /open-apis/auth/v3/tenant_access_token/internal
```

```json
{"app_id":"cli_xxx","app_secret":"***"}
```

回复：

```http
POST /open-apis/im/v1/messages/:message_id/reply
Authorization: Bearer <tenant_access_token>
Content-Type: application/json
```

```json
{
  "msg_type": "text",
  "content": "{\"text\":\"回复内容\"}"
}
```

## 4. 安全与资源限制

- 真实 AppSecret 只来自现有 Keychain 注入，不写日志、不写文档、不进入测试快照。
- 日志仅记录受控 `channel_id`、重连次数和错误类型，不记录 endpoint、Token、消息正文或用户标识。
- HTTP 请求超时 10 秒，WebSocket 握手超时 10 秒，单次写超时 10 秒。
- 单帧读取上限 4 MiB；拆包缓存最多 128 组，5 秒过期。
- 读超时按 `2 * PingInterval + 5s` 刷新，避免网络静默丢失后永久阻塞。
- endpoint 固定为飞书官方域名；测试注入的 base URL 只存在于包内测试配置。

## 5. 体积实测

构建参数与 `scripts/build.sh` 一致：

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w" -o bin/walle-windows-amd64.exe .
```

| 项目 | 优化前 | 优化后 | 变化 |
|---|---:|---:|---:|
| Windows exe 字节数 | 63,611,392 | 48,673,280 | -14,938,112 |
| Windows exe | 60.66 MiB | 46.42 MiB | -14.25 MiB |
| 相对体积 | 100% | 76.52% | **-23.48%** |
| 飞书包数量 | 143 | 0 | 完全移除 |

四平台 installer 暂存构建产物：

| 目标 | 字节数 |
|---|---:|
| Windows amd64 | 48,673,280 |
| macOS amd64 | 48,188,432 |
| macOS arm64 | 42,553,170 |
| Linux amd64 | 47,419,655 |

## 6. 测试与验证

新增测试位于：

- `internal/remote/feishu_test.go`
- `internal/remote/feishu_ws_test.go`

覆盖：

- protobuf 帧往返与必填字段校验；
- 拆包乱序重组；
- WebSocket 首个 ping、事件分发与 ACK；
- 断线重连；
- 鉴权失败不重试；
- 机器人、非文本、空内容事件过滤；
- endpoint、Token、回复 API 的完整 HTTP 链路；
- 消息 ID 路径转义；
- Token 失效后的刷新重试。

本轮实际执行：

| 命令 | 目录 | 结果 |
|---|---|---|
| `go build ./...` | 仓库根 | 通过 |
| `go vet ./...` | 仓库根 | 通过 |
| `go test ./...` | 仓库根 | 通过 |
| `go test -count=3 ./internal/remote` | 仓库根 | 通过 |
| `gofmt -l internal/remote/feishu*.go` | 仓库根 | 无输出 |
| `corepack pnpm@12.11.2 build` | `frontend/` | 通过 |
| `corepack pnpm@12.11.2 test` | `frontend/` | 710 个 Vitest + 23 个 Node 测试通过 |
| `WALLE_SKIP_FRONTEND_BUILD=1 WALLE_PACKAGE_MODE=installer bash scripts/build.sh` | 仓库根 | 四平台 GUI/CLI 构建与 installer 暂存通过 |

说明：

- 前端命令显式使用 `corepack pnpm@12.11.2`，因为本机 Corepack 默认固定为 pnpm 11.16.0，与项目声明不一致。
- portable 打包首次执行时，`bin/package/walle-windows-amd64` 被正在运行的 `walle.exe` 占用；未结束用户进程，改用同一脚本的 installer 模式完成四平台验证。
- 当前环境没有 `gcc`，未执行 `go test -race`。
- 未使用真实飞书 App 凭据，因此真实飞书网络的端到端验收仍需在配置渠道后执行。

## 7. 上线前真机验收

1. 在飞书开放平台保持自建应用配置，开启机器人能力与长连接事件订阅。
2. 订阅 `im.message.receive_v1`。
3. 向机器人发送 `help`，确认收到文本回复。
4. 发送 `bind <配对码>`，确认绑定成功。
5. 发送 `run <任务>`，确认任务创建回执与后续结果回推。
6. 断开网络约 1 分钟后恢复，确认长连接自动重连。
7. 确认应用日志中没有 AppSecret、Token、消息正文或完整 endpoint。

## 8. 回滚

回滚不涉及数据库或用户配置迁移：

1. 恢复 `internal/remote/feishu.go` 的 SDK 实现；
2. 删除 `internal/remote/feishu_ws.go` 及对应测试；
3. 在 `go.mod` 恢复 `github.com/larksuite/oapi-sdk-go/v3 v3.14.0`，移除直接的 `github.com/gorilla/websocket` 依赖；
4. 执行 `go mod tidy`；
5. 重新运行 `go build ./...`、`go vet ./...`、`go test ./...` 和 `scripts/build.sh`。

回滚后 exe 预计恢复至约 60.66 MiB。
