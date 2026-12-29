# Codex 官方 OAuth + Responses 接入实现方案

> 状态：已实现，自动化验证通过；真实 ChatGPT 账户与 Windows 原生验收待执行
>
> 核对日期：2026-12-29
>
> 协议基线：OpenAI Codex CLI `main` 与 `@openai/codex@0.180.0`
>
> 适用范围：walle 桌面端与 CLI 共用的 Provider 领域；本期只实现 Codex 账户，不包含 Claude

## 1. 结论与范围

walle 不复用 models.dev 的 API Key 路径来承载 Codex 账户，而是把现有 Provider 扩展为两个独立维度：

- **协议**：`openai-compatible`、`openai-codex`，后续可增加 `anthropic`。
- **认证**：`api_key`、`openai-codex-oauth`。

Codex 账户接入由四层组成：

1. **凭据层**：OS Keychain 保存版本化 OAuth JSON，SQLite 只保存非秘密账号元数据。
2. **OAuth 层**：PKCE、回环回调、token 交换、单飞刷新、撤销与恢复。
3. **协议层**：实现 Eino `model.ToolCallingChatModel` 的 Codex Responses 适配器。
4. **产品层**：设置页登录/退出、账号级模型目录、订阅计量、路由身份与完全访问复核。

### 1.1 本期目标

- 用户通过 ChatGPT 账户授权登录 Codex，不要求 OpenAI API Key。
- 自动刷新 access token，正确处理 refresh token 轮换和永久失效。
- 登录后同步账号可用模型，模型选择器显示账号与套餐信息。
- 支持文本流、推理摘要、函数工具调用、工具结果回填和 reasoning encrypted content 回放。
- 复用 walle 的 Registry、审批链、工具守卫、Run、用量和事件体系。
- 订阅账户的 token 用量正常计量，但不按 API 单价折算费用。
- 账号切换、退出和撤销会使旧路由与完全访问快照失效。

### 1.2 非目标

- 不读取或导入 `~/.codex/auth.json`，不依赖本机已安装的 Codex CLI。
- 不支持前端传入 access token / refresh token。
- 不支持自定义 Codex BaseURL、代理转发或把 OAuth token 发往第三方端点。
- 不实现 WebSocket、Responses Lite、服务端工具、tool search、deferred tools。
- 不实现多账号自动轮换、订阅额度查询或官方账单同步。
- 不把 Codex OAuth 客户端协议描述为 OpenAI 公共稳定 API。
- 不实现 Claude OAuth；Claude 复用本方案的凭据与协议分层，但协议适配另案设计。

### 1.3 合规与产品标记

Codex CLI 是官方开源客户端，但 walle 复用其 OAuth client ID、回调参数和 ChatGPT 后端并不等于 OpenAI 官方支持 walle 接入。上线前必须：

- 在设置页标记“实验性：使用 ChatGPT 订阅账户”。
- 首次登录前展示简短说明，由用户主动确认。
- 记录协议基线版本；上游变更时以兼容性测试决定是否停用，而不是静默改协议。
- 不宣称订阅费用为零，只显示“订阅额度内，API 费用不适用”。

## 2. 官方协议事实

以下事实来自 Codex CLI 官方源码，作为实现基线，不凭第三方文章猜测。

| 项目 | 基线值 | 说明 |
|---|---|---|
| OAuth issuer | `https://auth.openai.com` | 固定 HTTPS |
| OAuth client ID | `app_EMoamEEZ73f0CkXaXp7hrann` | Codex CLI 内置值 |
| 授权端点 | `/oauth/authorize` | Authorization Code + PKCE |
| token 端点 | `/oauth/token` | 授权码交换使用 form，刷新使用 JSON |
| 撤销端点 | `/oauth/revoke` | 退出时 best-effort 撤销 |
| 回调端口 | `1455`，冲突回退 `1457` | 仅绑定 `127.0.0.1` |
| 回调路径 | `/auth/callback` | 精确匹配 |
| scope | `openid profile email offline_access api.connectors.read api.connectors.invoke` | 与 Codex CLI 一致 |
| PKCE | `S256` | verifier 不落盘、不日志 |
| 授权附加参数 | `id_token_add_organizations=true`、`codex_cli_simplified_flow=true`、`originator=codex_cli_rs` | 重新登录可加 `prompt=select_account` |
| originator | `codex_cli_rs` | 授权请求与推理请求均使用 |
| access token 刷新窗口 | 到期前 5 分钟 | 另可按 8 天周期刷新，本期只做按需刷新 |
| Codex 后端 | `https://chatgpt.com/backend-api/codex` | 固定，不允许用户修改 |
| 推理路径 | `/responses` | `POST`，SSE |
| 模型目录 | `/models?client_version=0.180.0` | 账号级目录，不是 models.dev |
| Responses 请求 | `store:false`、`stream:true`、`include:["reasoning.encrypted_content"]` | 与 Codex CLI 一致 |
| 用量字段 | `input_tokens`、`output_tokens`、`total_tokens`、`input_tokens_details.cached_tokens`、`output_tokens_details.reasoning_tokens` | 映射到 walle 现有计量结构 |

参考源码：

- [登录回调与授权参数](https://github.com/openai/codex/blob/main/codex-rs/login/src/server.rs)
- [token 刷新、client ID 与错误分类](https://github.com/openai/codex/blob/main/codex-rs/login/src/auth/manager.rs)
- [originator 与 User-Agent](https://github.com/openai/codex/blob/main/codex-rs/login/src/auth/default_client.rs)
- [Responses 请求构造](https://github.com/openai/codex/blob/main/codex-rs/core/src/client.rs)
- [账号模型目录](https://github.com/openai/codex/blob/main/codex-rs/codex-api/src/endpoint/models.rs)
- [Responses SSE 解析](https://github.com/openai/codex/blob/main/codex-rs/codex-api/src/sse/responses.rs)

## 3. walle 现状与差距

### 3.1 可复用部分

- `internal/provider/registry.go`：Provider 缓存、模型元数据、推理强度、ChatModel 创建入口。
- `internal/secret/keychain.go`：OS Keychain 与 CI 内存回退。
- `internal/services/config_service.go`：Provider CRUD、DTO、设置页 API。
- `internal/provider/catalog.go`：models.dev 目录与模型元数据规范化。
- `internal/provider/usage_transport.go`：请求尝试、派发前授权复核、TTFT/TPS 与用量回执。
- `internal/agent`：Eino ADK ReAct、工具审批、Run 终态、错误分类和完全访问快照。
- `frontend/src/components/settings/`：供应商编辑、目录选择与模型选择器。

### 3.2 必须改造的边界

| 现状 | 问题 | 改造 |
|---|---|---|
| `Registry` 固定创建 Eino OpenAI Chat Completions | 无法调用 Codex Responses | 按 `Provider.Type` 分派协议工厂 |
| Keychain 只保存字符串 API Key | 无法表达 access/refresh token、过期时间和账号 | 版本化凭据 JSON，旧字符串按 API Key 兼容 |
| `ProviderDTO` 只有 `hasKey` | 无法展示登录状态、账号、套餐、过期时间 | 增加 auth DTO 字段 |
| `models.dev` 只接受 OpenAI 兼容目录 | 不能提供 Codex 账号权限与模型 | Codex 独立账号模型目录 |
| `usage_wire.go` 只解析 `messages/choices/usage` | Responses SSE 无法计量 | 协议化请求检查与用量解析 |
| 路由身份主要是 `providerID|baseURL` | 同端点换账号无法使旧授权失效 | 增加 `accountID + authRevision + protocol` |
| 完全访问快照 pin API Key digest | OAuth 自动刷新会误判端点变化 | pin 账号代次，不 pin 会轮换的 access token |
| `TestConnection` 发送 `ping` | 会消耗订阅额度 | Codex 改为校验凭据并拉取模型目录 |

## 4. 目标架构

```text
设置页 / 模型选择器
        │
        ▼
ProviderAuthService ───────────────┐
        │                          │
        ▼                          ▼
provider.OAuthManager       provider.CredentialManager
        │                          │
        ├── ProviderRepo 元数据     └── OS Keychain（OAuth JSON）
        ├── CodexModelCatalog
        └── Registry.Invalidate

Agent / Compare / Plan
        │
        ▼
provider.Registry
        ├── openai-compatible → 现有 Eino OpenAI
        └── openai-codex      → CodexResponsesModel
                                      │
                                      ▼
                             usageTransport / 路由复核
                                      │
                                      ▼
                     https://chatgpt.com/backend-api/codex/responses
```

### 4.1 包职责

本期不新建顶层包，能力落在 `internal/provider`：

- `credential.go`：版本化凭据、Keychain 读写、旧 API Key 兼容。
- `codex_oauth.go`：OAuth attempt、PKCE、回调、token 交换、刷新、撤销。
- `codex_models.go`：账号模型目录同步与 `ModelMeta` 映射。
- `codex_responses.go`：Responses 请求、SSE、Eino 消息与原生 item 映射。
- `registry.go`：协议工厂分派、账号感知缓存与路由身份。
- `usage_transport.go` / `usage_wire.go`：增加协议感知，不另建计量账本。

实现时同步更新 `.rule/package-structure.md` 中 `provider` 的职责说明，明确其负责“模型协议、账户认证、账号模型目录与请求计量”，仍禁止知悉会话领域概念。

## 5. 数据与存储设计

### 5.1 Provider 元数据迁移

新增 `internal/storage/migrations/0054_provider_auth.sql`，只追加，不修改历史迁移：

```sql
ALTER TABLE providers ADD COLUMN auth_kind TEXT NOT NULL DEFAULT 'api_key';
ALTER TABLE providers ADD COLUMN account_id TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN account_label TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN auth_status TEXT NOT NULL DEFAULT 'ready';
ALTER TABLE providers ADD COLUMN auth_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN credential_expires_at DATETIME;
ALTER TABLE providers ADD COLUMN auth_metadata_json TEXT NOT NULL DEFAULT '{}';

CREATE INDEX idx_providers_auth_account
  ON providers(auth_kind, account_id);

ALTER TABLE model_usage_attempts
  ADD COLUMN billing_kind TEXT NOT NULL DEFAULT 'api';
```

同一迁移按 0021 的现有 UNION 结构重建 `metered_usage_ledger` 视图，增加 `billing_kind` 列：`model_usage_attempts` 分支读取新列，`usage_records` legacy 分支固定为 `api`；既有列顺序与查询语义保持不变。

字段语义：

| 字段 | 值 / 用途 |
|---|---|
| `type` | `openai-compatible`、`openai-codex`；表示协议与端点模板 |
| `auth_kind` | `api_key`、`openai-codex-oauth` |
| `account_id` | ChatGPT workspace/account ID；API Key 为空 |
| `account_label` | 邮箱或用户自定义名称；仅本地展示 |
| `auth_status` | `ready` / `pending` / `catalog_required` / `reauth_required` / `revoking` / `logged_out` / `revoked` |
| `auth_revision` | 显式登录生成的 UUID；账号切换、重新登录、退出时变化 |
| `credential_expires_at` | access token 过期时间；API Key 为空 |
| `auth_metadata_json` | 套餐、user ID、目录 ETag/同步时间、协议版本、最近安全错误码 |
| `billing_kind` | `api` / `subscription`，用于阻止订阅账户套用 API 价格 |

旧 Provider 自动获得 `auth_kind=api_key`、`auth_status=ready`、`billing_kind=api`，不需要数据迁移。

### 5.2 Keychain 凭据格式

继续使用现有 Keychain account：`provider/<providerID>`。OAuth 值保存为版本化 JSON：

```json
{
  "version": 1,
  "kind": "openai-codex-oauth",
  "accessToken": "...",
  "refreshToken": "...",
  "expiresAt": "2026-12-29T10:00:00Z",
  "accountId": "...",
  "authRevision": "...",
  "tokenRevision": 1
}
```

规则：

- 旧的非 JSON 字符串继续按 API Key 读取，不自动迁移。
- JSON 版本或 kind 不支持时返回 `ErrCredentialCorrupt`，禁止把 JSON 当 API Key 发送。
- ID token 仅在登录/刷新时解析账号声明，不长期保存；access token 和 refresh token 必须留在 Keychain。
- Windows Credential Manager 单条凭据上限为 2560 字节；`internal/secret` 对超限值透明分块并校验完整性，Provider 层仍按完整 JSON 读写。
- `authRevision` 表示账号代次；`tokenRevision` 仅用于刷新并发与诊断。
- 常规刷新不改变 `authRevision`，因此不会中断正在执行的 Run。
- Keychain 是凭据事实来源；SQLite 元数据不一致时由启动恢复程序从凭据重建，但 `revoking` / `revoked` 必须优先完成本地凭据删除，禁止复活已退出账户。
- 分块写入每次使用独立随机代次；同值重试失败时不得清理旧清单仍引用的分块。清单与分块的完整读取、轮换和删除在同一进程门控下串行化。

### 5.3 auth_metadata_json

仅保存非秘密信息：

```json
{
  "planType": "plus",
  "userId": "...",
  "catalogEtag": "...",
  "catalogSyncedAt": "2026-12-29T10:00:00Z",
  "protocolClientVersion": "0.180.0",
  "lastErrorCode": ""
}
```

禁止保存 token、授权码、state、PKCE verifier、完整回调 URL、请求头或原始错误正文。

### 5.4 存储访问

- 扩展 `storage.Provider` 与 `ProviderRepo` 的 CRUD，所有新增列参数化读写。
- 增加 `UpdateAuthMetadata(ctx, providerID, expectedAuthRevision, input)`，用 `auth_revision` 做乐观并发。
- `BeginUsageAttemptInput` 增加 `BillingKind`；`makeUsagePriceSnapshot` 对 `subscription` 直接返回空价格快照。
- `model_usage_attempts.billing_kind` 随请求持久化，Provider 删除后历史用量仍知道是否计价。

## 6. OAuth 登录与刷新

### 6.1 状态机

```text
not_logged_in
  → pending（创建 Provider 行与 attempt）
  → authenticating（等待回调）
  → exchanging_token
  → syncing_models
  → ready

ready → refreshing → ready
ready → reauth_required（refresh token 永久失效或账号不匹配）
ready → logged_out / revoked（用户退出）
pending / authenticating → cancelled / expired / failed
```

`pending` 和 `catalog_required` 状态的 Provider 必须禁用，不能参与模型选择、故障转移或自动摘要。`authenticating`、`exchanging_token`、`syncing_models`、`refreshing` 是 attempt/操作内存状态；`revoking` 会短暂持久化，用于停机恢复时继续完成本地清理。

### 6.2 开始登录

`ProviderAuthService.BeginCodexLogin(providerID)`：

1. 校验当前没有同一 Provider 的在途登录；全局最多允许一个 Codex 登录 attempt。
2. 新登录创建 `type=openai-codex`、`auth_kind=openai-codex-oauth`、`auth_status=pending`、`enabled=false` 的 Provider 行；重新登录已有账号时保留原 `ready` 配置，直到新登录成功后再切换。
3. 生成 32 字节随机 state、PKCE verifier 和 S256 challenge。
4. 优先绑定 `127.0.0.1:1455`，失败时绑定 `1457`；两者都失败时返回 `oauth_callback_port_unavailable`。
5. 构造授权 URL 并启动回环服务器。
6. 返回 `CodexLoginDTO{attemptId, authUrl, expiresAt, status}`，由应用层打开系统浏览器。
7. attempt 默认 10 分钟过期；仅保存在内存，重启后失效。

若绑定端口或构造授权 URL 失败，新登录删除 `pending` 行；重新登录失败保留原账号。回调后 token 交换失败同样按此规则清理，不留下可被模型选择器选中的半成品账号。

授权 URL 参数：

```text
client_id=app_EMoamEEZ73f0CkXaXp7hrann
response_type=code
redirect_uri=http://127.0.0.1:<port>/auth/callback
scope=openid profile email offline_access api.connectors.read api.connectors.invoke
state=<random>
code_challenge=<S256>
code_challenge_method=S256
id_token_add_organizations=true
codex_cli_simplified_flow=true
originator=codex_cli_rs
```

重新登录已有账号时增加 `prompt=select_account`。

### 6.3 回调服务器安全边界

- 只监听 `127.0.0.1`，不监听 `localhost` 别名或 `0.0.0.0`。
- 只接受 `GET /auth/callback`；其他路径返回 404。
- 使用常量时间比较 state；不匹配时不交换 token，并返回固定页面。
- 授权码只消费一次；回调处理期间标记 claimed，防并发重放。
- 查询串、回调 URL、授权码和错误描述不写日志，不回显到页面。
- 页面使用固定 HTML、`Cache-Control: no-store` 和保守 CSP。
- 不向未知端口发送 `/cancel`；官方 CLI 的“取消旧登录”行为不复制，避免干扰其他进程。
- 用户取消、应用停机、超时均关闭 listener 并清理内存 attempt；新登录的 `pending` Provider 随之删除，重新登录则保留原账号。

### 6.4 token 交换与账号解析

授权码交换：

```text
POST https://auth.openai.com/oauth/token
Content-Type: application/x-www-form-urlencoded

grant_type=authorization_code
client_id=...
code=...
redirect_uri=...
code_verifier=...
```

刷新：

```text
POST https://auth.openai.com/oauth/token
Content-Type: application/json

{"grant_type":"refresh_token","client_id":"...","refresh_token":"..."}
```

处理规则：

- token 请求禁止跟随重定向；授权码可能已被消费，不能盲目重放 POST。
- 响应体限制 1 MiB，只解析 JSON；原始错误正文不进入日志或前端。
- access token 的 JWT `exp` 作为过期时间；缺失时使用 `expires_in`，再缺失则标记 `credential_expiry_unknown` 并拒绝启用。
- 从 ID token 解析 `chatgpt_account_id`、`chatgpt_user_id`、`chatgpt_plan_type`、`email`。
- 检测到 `chatgpt_account_is_fedramp=true` 时本期拒绝登录，返回 `oauth_account_unsupported`，避免走错边缘路由。
- refresh 返回新 ID token 时再次校验 account ID；账号变化返回 `oauth_account_mismatch`，要求重新登录。
- refresh 响应省略 refresh token 时保留旧值；省略 ID token 时保留已有账号元数据。

### 6.5 模型目录同步

登录 token 交换成功后：

1. 使用 access token 调用 `GET https://chatgpt.com/backend-api/codex/models?client_version=0.180.0`。
2. 请求头带 `Authorization`、`ChatGPT-Account-Id`、`originator` 和 Codex 兼容 User-Agent。
3. ChatGPT 认证模式下按 `visibility=list` 过滤可见模型，不按 `supported_in_api` 过滤；该字段只用于 API Key 模式。再要求 slug 非空。
4. 映射为 `ModelMeta`：ID、显示名、上下文窗口、推理档位、工具/视觉能力。工具能力按本地 function tool 支持默认开启；视觉优先采用模型目录能力，未知保持 `unknown`，不臆造支持。
5. 保存 `models_json`、ETag、同步时间和协议版本。
6. 首次登录或 `catalog_required` 同步成功后将 Provider 标记 `ready`、启用并失效 Registry 缓存；对已有 `ready` 账户的手动刷新保留用户启用/停用选择，启动恢复同样不得重新启用停用账户。

模型目录失败时保留凭据，Provider 进入 `catalog_required`，界面提示“登录成功，模型列表同步失败，请重试”。不自动发送推理 ping，不消耗订阅额度。

`client_version` 使用固定 Codex 兼容版本常量，不使用 walle 版本；升级协议基线时同步更新常量与 fixture。

### 6.6 刷新策略

- 每次请求前检查 access token；到期前 5 分钟内主动刷新。
- 每个 Provider 一把刷新锁；获取锁后双重检查，复用已完成刷新的新 token。
- 本地凭据提交另用同一 Provider 的认证门控，与登录提交、目录提交和撤销串行化；网络刷新在门控外执行。返回后必须在门控内重新检查认证代次、状态与取消，旧代次的成功或永久失败均不得覆盖新账户或退出状态。
- 重新登录提交使用发起时冻结的 `authRevision`，禁止临时读取最新代次作为预期值；SQLite 提交失败时尝试恢复先前 Keychain 值。
- 刷新成功更新 Keychain、过期时间和 `tokenRevision`，不改变 `authRevision`，不失效正在运行的 Run。
- 永久失效：HTTP 401、HTTP 400 `invalid_grant`、`refresh_token_expired`、`refresh_token_reused`、`refresh_token_invalidated`。标记 `reauth_required` 并阻止后续派发。
- 网络、超时、5xx 为暂时错误：保留凭据，允许下次请求重试；不删除 token。
- 刷新 POST 结果不明时不盲目重放。下次若返回 reused/invalidated，再引导重新登录。
- 不启动定时刷新线程；只有模型请求、手动刷新或目录同步触发。

### 6.7 退出与撤销

`RevokeCodexLogin(providerID)`：

1. 在认证门控内取消同账户在途登录，将 Provider 设为禁用，进入 `revoking` 临时状态并立即推进认证代次，阻止新请求；在网络撤销前失效 Registry 并复核在途完全访问授权。
2. best-effort 调用 `/oauth/revoke`，超时 10 秒；网络失败不阻塞本地退出。
3. 删除 Keychain 条目。
4. 增加新的 `auth_revision`，状态设为 `revoked`，保留非秘密配置供用户查看或删除。
5. 失效 Registry、完全访问快照与附件路由身份。

若应用在 `revoking` 状态停机，启动恢复只继续本地删除与状态收尾，不再次等待网络撤销。删除 Provider 时复用同一清理逻辑，再删除数据库行。

## 7. Codex Responses 适配器

### 7.1 Eino 接口

新增 `CodexResponsesModel`，实现：

```go
type CodexResponsesModel struct {
    // 协议配置、CredentialManager、Provider 元数据、HTTPClient、已绑定工具
}

func (m *CodexResponsesModel) Generate(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.Message, error)
func (m *CodexResponsesModel) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error)
func (m *CodexResponsesModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error)
```

约束：

- `WithTools` 返回新实例，不修改接收者，满足 Eino 并发安全约定。
- `Generate` 内部复用同一 SSE 实现，再用 `schema.ConcatMessageStream` 汇总，不维护两套协议。
- 禁止重复实现工具 schema 推断；只把已有 `schema.ToolInfo` 序列化为 Responses function tool。
- `model.GetCommonOptions` 读取 temperature、top_p、max tokens、tool choice；不支持的选项显式报错，不静默丢弃。

### 7.2 请求映射

| Eino 输入 | Responses `input` |
|---|---|
| `schema.System` | `role:"developer"` 的 message item，content 为 `input_text` |
| `schema.User` 文本 | `role:"user"`，content 为 `input_text` |
| 用户图片 | `input_image`，仅接受 data URL / base64，不抓取任意远端 URL |
| `schema.Assistant` 文本 | `role:"assistant"`，content 为 `output_text` |
| Assistant `ToolCalls` | 独立 `function_call` item：`call_id`、`name`、`arguments` |
| `schema.Tool` | `function_call_output`：`call_id`、`output` |
| `ReasoningContent` | 仅用于展示；真正的推理回放使用原生 `reasoning` item |
| `Message.Extra` 中的原生 items | 优先原样回放，避免丢失 encrypted content |

Codex CLI 当前把基础指令作为 developer message 放在 `input`，不使用顶层 `instructions`。walle 按此映射，避免订阅后端拒绝公开 API 风格字段。

请求体白名单：

```json
{
  "model": "账号目录中的 slug",
  "stream": true,
  "input": [],
  "tools": [],
  "tool_choice": "auto",
  "parallel_tool_calls": true,
  "reasoning": {"effort": "medium", "summary": "auto"},
  "store": false,
  "include": ["reasoning.encrypted_content"],
  "max_output_tokens": 4096
}
```

- `max_output_tokens` 仅在调用方指定时发送。
- 无工具时省略 `tools`、`tool_choice`、`parallel_tool_calls`；有工具时默认 `auto`。
- `reasoning` 仅对支持推理的模型发送；`summary` 仅在模型声明支持 `reasoning.summary` 时发送，否则省略。
- 不发送 `service_tier`、`temperature`、`top_p`、`stop`、`response_format`、WebSocket/Responses Lite 内部字段，除非后续明确验证。
- 模型 ID 必须来自当前账号目录；OAuth Provider 不允许手填任意模型 ID。
- 工具定义使用 function tool；deferred tools、tool search、服务端工具返回 `provider_invalid_request`。
- `output_item.done` 补齐未分片参数时，不重复发送已公布的 ToolCall ID/name，避免 Eino 汇总时连接出重复调用标识。

### 7.3 请求头

固定发送：

```text
Authorization: Bearer <access token>
ChatGPT-Account-Id: <account id>
originator: codex_cli_rs
User-Agent: codex_cli_rs/0.180.0 (<os>; <arch>) walle/<version>
Accept: text/event-stream
Content-Type: application/json
```

可选兼容头：

- `session-id`、`thread-id`、`x-client-request-id`：由 Agent 通过通用 `provider.RequestMetadata` 上下文注入；provider 包不直接读取会话领域对象。
- `x-codex-exclude`：首期不发送，除非兼容性测试证明必须。
- 不发送 `OpenAI-Beta`、attestation、WebSocket、内部 guardian 或 cyber 字段。

User-Agent 只包含系统类型、架构和 walle 版本，不包含宿主路径、用户名或设备名。

### 7.4 SSE 映射

| Codex 事件 | walle / Eino 输出 |
|---|---|
| `response.output_text.delta` | `schema.Message.Content` 增量 |
| `response.reasoning_summary_text.delta` | `ReasoningContent` 增量 |
| `response.reasoning_text.delta` | 首期忽略，避免把内部推理当作展示摘要 |
| `response.output_item.added`（function_call） | 初始 ToolCall：ID、name、空 arguments |
| `response.function_call_arguments.delta` | 对应 Index 的 arguments 分片 |
| `response.output_item.done` | 完成 ToolCall；收集原生 item |
| `response.completed` | usage、finish reason、原生 items，终止流 |
| `response.failed` / `error` | 按错误码分类，终止流 |
| `response.incomplete` | 保留已输出内容，返回可判定的未完成错误 |

原生 item 保存位置：

```go
message.Extra["walle.codex.response_items"] = []map[string]any{...}
```

只在 `response.completed` 的最终 chunk 写入一次，避免 Eino `ConcatMessages` 对重复 slice 做追加。当前 Run 内 `cloneRunMessages` 已克隆 `Extra`，可支撑工具循环和自动分段；跨用户消息的历史重建仍遵循 walle 现有文本历史策略，本期不新增推理持久化表。

### 7.5 工具调用细节

- Eino `ToolCall.ID` 使用 Responses 的 `call_id`，不是 item `id`。
- item `id` 保存在 `ToolCall.Extra["codex.item_id"]`，用于原生 item 回放。
- 参数分片按 `output_index` 聚合；最终 `response.output_item.done` 是权威值。
- 若已发送 arguments delta，done 事件只补 ID/name 或缺失元数据，不再次发送完整 arguments，避免 Eino 拼接出重复 JSON；若没有 delta，则 done 时发送完整参数。
- 工具结果使用原 `call_id` 回填，保持审批、操作账本和进度批次身份不变。
- 流中只出现工具调用、没有正文时，ADK 仍必须能触发工具节点。
- 参数 JSON 不合法时沿用 walle 现有“非致命工具结果交回模型”规则，不由适配器自行执行或修补。

### 7.6 流终止与错误

- 必须看到 `response.completed` 才视为成功终止。
- 流在终态事件前关闭：返回 `provider_network`，保留已输出内容，不自动重放整段。
- `response.incomplete` 统一返回 `provider_incomplete`，保留安全的原因分类（如 `max_output_tokens`）供诊断；前端显示固定中文说明，不自动重放。
- 单个 SSE event 限制 8 MiB；超限、非法 JSON、缺失终态均返回稳定错误码，不把原始 event 写入日志。
- 401 且尚未输出任何事件时，适配器刷新 token 后最多重试一次；第二次派发通过 `usageTransport` 记录独立 attempt。已有部分输出后不得重试。

## 8. Registry、路由与完全访问

### 8.1 协议工厂分派

`Registry` 按 `Provider.Type` 选择工厂：

```text
openai-compatible → existingOpenAICompatibleFactory
openai-codex      → codexResponsesFactory
```

未知类型返回 `provider_invalid_request`，不再默认回落 OpenAI Chat Completions。

为减少现有测试改动，`NewRegistry` 使用函数式选项注入 `CredentialManager` 与工厂；默认值仍使用现有 Keychain 实现。

### 8.2 缓存键

- API Key：保持现有 `providerID|modelID|effort`。
- OAuth：`providerID|accountID|authRevision|modelID|effort`。
- access token 刷新不改变缓存键；模型实例每次请求动态读取 token。
- 重新登录、账号切换、退出、撤销必须失效旧缓存。

### 8.3 路由身份

统一为：

```text
providerID|accountID|authRevision|protocol
```

API Key 账户可继续使用 `providerID|baseURL` 的兼容身份。OAuth 账户不再只比较 BaseURL，避免同端点换账号后旧附件继承、Plan、固定模型和完全访问授权仍被复用。

### 8.4 完全访问快照

`FullAccessModelSnapshot` 增加 `AccountID`、`AuthRevision`、`Protocol`：

- API Key 继续 pin key digest。
- OAuth pin 账号代次，不 pin access token digest。
- `ValidateFullAccessModel` 每次派发前确认 Keychain 中的 `accountID/authRevision` 与快照一致。
- 常规 token 刷新不使快照失效；重新登录或账号切换使快照失效。
- `OpenFullAccessModel` 按协议工厂创建客户端，OAuth 仍禁止重定向和自定义端点。

### 8.5 连通性与自动调用

- Codex `TestConnection` 只校验凭据、账号状态和模型目录，不发送推理请求。
- `FirstChatModel` 默认跳过 OAuth 订阅 Provider，避免标题、judge、摘要等自动调用悄悄消耗订阅额度。
- 当前模型明确选择 Codex 时，自动标题/摘要是否允许使用订阅账户由设置项控制，默认关闭；关闭时保留无标题/跳过摘要，不切换到其他账号。
- 用户显式配置的故障转移链可以包含 Codex，但不做账号自动轮换；401 刷新只限同一账号。

## 9. 计量、错误与可观测性

### 9.1 协议化用量

扩展 `usageTransport` / `usageReceipt`：

- 请求检查按协议分派：OpenAI Chat 继续解析 `messages`，Codex 解析 `input`、`tools`、`reasoning`、`max_output_tokens`。
- Responses 输入估算复用 `EstimateTextTokens` / `EstimateImageTokens`，不保存请求正文。
- SSE 用量在 `response.completed` 中读取，映射到现有 `UsageTokenCounts`。
- `response.failed` 不产生成功用量；已返回的 usage 仍可按事实保存。
- 每次真实 HTTP 派发独立 attempt；401 刷新后的重试是新 attempt、同一 logical request。

### 9.2 订阅计价

- Codex Provider 的 `billing_kind=subscription`。
- `BeginUsageAttempt` 不读取 `model_prices`，`price_json`、`currency`、`cost_estimate` 保持空值。
- 用量页显示 token、缓存、推理 token、TTFT/TPS，费用显示“订阅额度内，不适用”，不显示 0 元。
- 历史 Provider 删除后仍按 attempt 的 `billing_kind` 展示。

### 9.3 错误码

| 错误码 | 用户含义 | 恢复动作 |
|---|---|---|
| `oauth_cancelled` | 用户取消登录 | 重新开始 |
| `oauth_timeout` | 登录超时 | 重新开始 |
| `oauth_state_mismatch` | 回调校验失败 | 重新开始，不交换 token |
| `oauth_callback_port_unavailable` | 回调端口不可用 | 关闭占用程序后重试 |
| `oauth_token_exchange_failed` | 授权码交换失败 | 重新登录 |
| `oauth_refresh_required` | 需要重新授权 | 打开登录 |
| `oauth_account_mismatch` | 账号发生变化 | 重新登录并复核模型 |
| `oauth_account_unsupported` | 账号类型暂不支持 | 查看说明 |
| `oauth_catalog_failed` | 模型目录同步失败 | 保留登录，重试同步 |
| `provider_auth` | 模型鉴权失败 | 刷新或重新登录 |
| `provider_quota` | 订阅额度/限流耗尽 | 稍后重试或检查套餐 |
| `provider_rate_limit` | 请求过于频繁 | 遵守 Retry-After |
| `provider_incomplete` | 模型回复未完成 | 查看部分输出后继续 |

Service 错误使用带 `Code`、`Message`、`Retryable` 和单一诊断 cause 的类型；前端按 code 映射中文，不展示英文堆栈、URL、SQL 或 token 响应。`provider_incomplete` 实现时同步加入 `provider.ErrorCode`、Run 失败码白名单和前端 `taskPresentation.ts` 映射；`oauth_*` 只作为设置页 Service 错误，不写入 Run 失败码。

### 9.4 日志与轨迹

允许记录：

- `provider.oauth.begin/complete/cancel/refresh/revoke`
- attempt ID、Provider ID、HTTP 数值状态、错误码、耗时、是否 permanent、协议版本。

禁止记录：

- state、verifier、authorization code、access/refresh/id token
- 完整授权 URL、回调 URL、请求头、账号邮箱、原始 token 响应
- 请求正文、模型输出、工具参数、宿主路径

诊断轨迹继续由 walle 统一管理，OAuth 凭据不得进入 `run_events`。

## 10. Service API 与 DTO

### 10.1 新增 ProviderAuthService

```go
BeginCodexLogin(providerID string) (*CodexLoginDTO, error)
GetCodexLogin(attemptID string) (*CodexLoginDTO, error)
CancelCodexLogin(attemptID string) error
RefreshCodexModels(providerID string) (*ProviderDTO, error)
RevokeCodexLogin(providerID string) error
```

DTO：

```go
type CodexLoginDTO struct {
    AttemptID string `json:"attemptId"`
    AuthURL   string `json:"authUrl,omitempty"`
    Status    string `json:"status"`
    ExpiresAt string `json:"expiresAt,omitempty"`
    ErrorCode string `json:"errorCode,omitempty"`
    Message   string `json:"message,omitempty"`
}
```

`AuthURL` 只返回给发起登录的前端，不持久化；任何 DTO 都不包含 token。

### 10.2 ProviderDTO 扩展

```go
AuthKind          string `json:"authKind"`
AccountID         string `json:"accountId,omitempty"`
AccountLabel      string `json:"accountLabel,omitempty"`
AuthStatus        string `json:"authStatus"`
AuthExpiresAt     string `json:"authExpiresAt,omitempty"`
BillingKind       string `json:"billingKind"`
ProtocolVersion   string `json:"protocolVersion,omitempty"`
HasCredential     bool   `json:"hasCredential"`
```

保留 `hasKey` 兼容旧前端和旧测试；OAuth 账户的 `hasKey=false`，使用 `hasCredential=true`。

### 10.3 ConfigService 约束

- `SaveProvider` 拒绝前端修改 `auth_kind=openai-codex-oauth` 的账号、BaseURL、模型目录和凭据。
- OAuth Provider 只能由 `ProviderAuthService` 创建、重新登录、同步目录和撤销。
- `DeleteProvider` 对 OAuth 先执行本地撤销与 Keychain 清理，再删除数据库行。
- `ListProviders` 返回安全认证摘要，不读取 token 明文到 DTO。

### 10.4 应用装配

- `internal/app` 创建 `CredentialManager`、`OAuthManager`，注入 Registry 与 `ProviderAuthService`。
- `ProviderAuthService` 的 `openBrowser` 注入 `app.Browser.OpenURL`，Service 不依赖 Wails 窗口。
- 所有 Wails Service 在 `internal/app` 集中注册。
- 启动时执行 `OAuthManager.Recover`：只做本地一致性与状态恢复，不主动刷新 token、不拉取目录、不调用模型。Keychain 缺失时把 `ready` 标记为 `logged_out`；凭据存在但元数据为 `pending` 时按其 `authRevision` 重建元数据，模型目录为空则进入 `catalog_required`；`revoking` 只完成本地清理。
- 停机时取消在途 OAuth attempt，关闭回调 listener，并等待收尾。
- Service 方法变更后运行 `wails3 generate bindings -ts -d frontend/bindings ./...`，禁止手改绑定。

## 11. 前端交互

### 11.1 设置页

在“模型供应商”中新增“账户登录”区域：

- 卡片：ChatGPT / Codex，标注“实验性 · 订阅账户”。
- 未登录：显示“登录 ChatGPT”，首次展示说明与确认。
- 登录中：显示“等待浏览器授权”，提供“打开浏览器”“复制链接”“取消”。
- 同步中：显示“正在同步账号模型”。
- 已登录：显示账号名、套餐、模型数量、过期时间、协议版本。
- 异常：按错误码显示“需要重新授权”“模型列表同步失败”等，不显示原始错误。
- 操作：刷新模型列表、重新登录、退出登录、删除账户。

登录 attempt 由前端每秒轮询 `GetCodexLogin`，到期或终态后停止；完成后调用 `ListProviders` 回读。首期不为此新增 `StreamEvent` 类型，避免把非会话态认证状态塞进聊天事件契约。

OAuth Provider 的编辑页：

- BaseURL 只读。
- 不显示 API Key 输入框。
- 模型列表只读，支持手动刷新。
- 显示订阅计价说明。

### 11.2 模型选择器与用量

- 分组标签显示 `ChatGPT · <accountLabel>`，避免多账号混淆。
- 模型来自账号目录，不显示 models.dev 的 OpenAI API 模型作为可选项。
- 用量页对 `billingKind=subscription` 显示“订阅额度内，API 费用不适用”。
- 认证失效时在模型选择器和设置页同时提示，但不把同一错误重复写成多条全局横幅。

## 12. 测试与验收

### 12.1 单元测试

- PKCE、state、回调路径、常量时间比较、端口回退、取消和超时。
- 授权码 form 与 refresh JSON 的请求形状。
- JWT exp、账号声明、FedRAMP 拒绝、账号不匹配。
- 旧 API Key 字符串兼容、损坏凭据、版本升级拒绝。
- 单飞刷新、token 轮换、永久/暂时错误分类。
- Responses 请求映射、工具 schema、选项白名单、原生 item 回放。
- SSE 文本、推理摘要、工具分片、usage、failed/incomplete、超限和缺失终态。
- Responses 用量检查、订阅计价、路由身份与完全访问快照失效。

### 12.2 集成测试

使用临时 `WALLE_DATA_DIR`、内存 Keychain、mock OAuth 服务和 mock Codex 后端：

- 从 `BeginCodexLogin` 到回调、token、模型目录、Provider ready 的完整链路。
- 到期前刷新与 401 后刷新；确认两次真实派发有两条 usage attempt。
- 重新登录切换账号后，旧完全访问快照和附件路由身份失效。
- 退出/删除后 Keychain、Provider、Registry 缓存一致。
- 目录同步失败保留凭据并进入 `catalog_required`。
- 现有 OpenAI 兼容 Provider 的 CRUD、计量、重试和模型选择回归。

### 12.3 Windows 真机验收

- 系统浏览器打开、复制链接、回调端口冲突、取消、超时。
- 真实 ChatGPT 账号登录、模型目录同步、模型选择器显示。
- 文本流、推理摘要、至少两轮工具调用与 reasoning 回放。
- access token 刷新、重新登录、退出与撤销。
- 订阅用量显示正确，费用不按 API 价格计算。
- SQLite、应用日志、事件和诊断轨迹中无 token、state、verifier、授权码。
- 现有 API Key 供应商不受影响。

### 12.4 提交前检查

实现完成后按工程契约 §9.1 执行：

```text
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
scripts/build.sh
gofmt -l
```

涉及 Wails Service 和桌面生命周期的变更还必须验证绑定生成、启动恢复、停机取消和 Windows 原生窗口行为。

## 13. 分阶段实施

### Phase 0：协议与兼容性基线

- 固定 Codex client ID、协议版本、端点和请求/SSE fixture。
- 用真实账号验证授权、刷新、`/models`、Responses 文本与工具循环。
- 确认订阅条款风险，决定实验性标记与默认开关。

交付：协议记录、fixture、风险结论；不接生产 UI。

### Phase 1：凭据与 OAuth 基座

- 0054 迁移、ProviderRepo 扩展、版本化 Keychain。
- OAuthManager、回调服务器、token 交换、刷新、撤销、启动恢复。
- ProviderAuthService 与安全 DTO。

交付：可登录、可退出、可刷新，模型调用尚未接入。

### Phase 2：账号模型目录与设置页

- `/models` 同步、ModelMeta 映射、catalog_required 状态。
- 设置页登录卡片、账号信息、模型列表刷新。
- ProviderDTO、Wails 绑定和前端 API。

交付：用户可完成登录并看到账号模型，不发送推理请求。

### Phase 3：Responses 适配与 Registry 集成

- CodexResponsesModel、请求映射、SSE、工具调用、原生 item 回放。
- Registry 协议工厂、缓存键、路由身份、完全访问快照。
- 连通性测试改为目录检查。

交付：Codex 账户可参与普通对话与工具执行。

### Phase 4：计量、错误与验收

- Responses 用量、billing_kind、订阅计价、错误码和前端文案。
- 自动标题/摘要/judge 的订阅账户开关。
- 单元、集成、Windows 真机和跨平台构建验收。

交付：可发布的实验性 Codex 账户接入。

### 建议原子提交

1. `feat(provider): 增加版本化 OAuth 凭据基座`
2. `feat(provider): 实现 Codex OAuth 登录与刷新生命周期`
3. `feat(provider): 增加 Codex 账号模型目录同步`
4. `feat(provider): 实现 Codex Responses 模型适配器`
5. `feat(provider): 接入账号感知路由与完全访问复核`
6. `feat(services): 暴露 Codex 账户登录服务`
7. `feat(frontend): 增加 Codex 账户设置与订阅用量展示`
8. `test(provider): 补齐 Codex 协议与生命周期验收`

每次提交保持可编译、可测试，不把迁移、协议适配和 UI 混成一次不可回滚的大提交。

## 14. 风险与缓解

| 风险 | 影响 | 缓解 |
|---|---|---|
| OAuth client ID / 后端协议变更 | 登录或推理突然失败 | 固定协议基线、fixture、兼容性开关、实验性标记 |
| 订阅条款不允许第三方客户端 | 合规风险 | 登录前明确说明，不宣称官方支持，提供随时撤销 |
| refresh token 轮换与结果不明 | 账号失效 | 单飞刷新、不盲目重放、permanent 分类、重新登录恢复 |
| 模型目录与账号权限漂移 | 选择到不可用模型 | 账号目录同步、目录失败禁用、手动刷新 |
| Responses schema / SSE 漂移 | 工具循环损坏 | 白名单请求、严格终态、fixture、版本化适配器 |
| 订阅额度被自动调用消耗 | 用户意外扣额度 | 登录不 ping、TestConnection 不推理、自动辅助调用默认跳过 |
| 同端点换账号复用旧授权 | 越权风险 | accountID + authRevision 路由身份与快照复核 |
| 日志泄露 token | 安全风险 | Keychain-only、结构化白名单日志、敏感字段测试 |
| 自定义适配器维护成本 | 长期演进成本 | 首期限制功能范围，WebSocket/Responses Lite 不进入本期 |

## 15. 默认决策与待确认项

为避免方案停留在抽象层，本期采用以下默认决策：

- Codex 使用固定 BaseURL，不做自定义端点。
- 登录后必须成功同步账号模型目录才启用 Provider。
- 订阅账户默认不参与自动标题、judge 和摘要。
- 只支持 HTTP SSE，不支持 WebSocket。
- 只支持本地 function tools，不支持服务端工具。
- FedRAMP 账号本期拒绝。
- 协议客户端版本先固定 `0.180.0`，随 Codex CLI 兼容性测试升级。

评审时需要用户确认的只有产品策略，不影响架构开工：

1. 是否接受实验性接入与订阅条款风险。
2. 是否允许订阅账户用于自动标题/摘要；默认建议关闭。
3. 是否在登录时展示账号邮箱，还是只显示自定义名称；默认本地显示邮箱。

## 16. 参考

- [OpenAI Codex CLI](https://github.com/openai/codex)
- [Codex OAuth 登录源码](https://github.com/openai/codex/blob/main/codex-rs/login/src/server.rs)
- [Codex token 刷新源码](https://github.com/openai/codex/blob/main/codex-rs/login/src/auth/manager.rs)
- [Codex Responses 请求源码](https://github.com/openai/codex/blob/main/codex-rs/core/src/client.rs)
- [Codex 账号模型目录](https://github.com/openai/codex/blob/main/codex-rs/codex-api/src/endpoint/models.rs)
- [Codex Responses SSE](https://github.com/openai/codex/blob/main/codex-rs/codex-api/src/sse/responses.rs)
- [walle Provider Registry](../internal/provider/registry.go)
- [walle Keychain](../internal/secret/keychain.go)
- [walle 请求计量](../internal/provider/usage_transport.go)
- [walle 模型目录](../internal/provider/catalog.go)
- [walle 工程契约](../.rule/engineering-contract.md)

## 17. 实施记录

本轮已落地：

- `0054_provider_auth.sql`：Provider 认证元数据与订阅计量字段。
- `internal/provider/credential.go`：版本化 Keychain 凭据、单飞刷新、永久失效分类。
- `internal/provider/codex_oauth.go`：PKCE、回环回调、授权码交换、模型目录同步、退出与启动恢复。
- `internal/provider/codex_models.go`：账号级 `/models` 目录与 `ModelMeta` 映射。
- `internal/provider/codex_responses.go`：Responses 请求、SSE、工具调用、reasoning item 回放与错误分类。
- `internal/provider/registry.go`：协议工厂、账号感知缓存、路由身份和无推理连通性检查。
- `internal/services/provider_auth_service.go`：Wails 账户登录服务与安全 DTO。
- `frontend/src/components/settings/CodexAccountPanel.vue`：登录、轮询、复制链接、刷新模型、重新登录、退出与删除记录。
- 用量页与模型选择器：订阅计价说明和账号标签。

自动化验证已通过：

- `go build ./...`
- `go vet ./...`
- `WALLE_INSECURE_MEM_KEYRING=1 go test ./...`
- `pnpm --dir frontend build`
- `pnpm --dir frontend test`（134 个测试文件、943 项前端测试）
- Windows / macOS amd64 / macOS arm64 / Linux amd64 的 GUI 与 CLI 交叉编译

尚未执行：真实 ChatGPT 账户登录、真实订阅模型调用、Windows 原生浏览器回调与 Keychain 验收。这些需要在用户本机显式授权后完成，不能以 mock 测试替代。
