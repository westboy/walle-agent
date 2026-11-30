# walle 工程契约（Engineering Contract）

> 本契约是 walle 的可执行工程规则。规则等级见项目宪章 §3.1。
> 冲突时优先级：禁止（MUST NOT）> 强制（MUST）> 推荐（SHOULD）> 现状（AS-IS）。

## 1. 依赖与版本治理契约

### 1.1 依赖管理（MUST）

- Go 依赖版本由 `go.mod` 统一管理，禁止在业务代码中 `replace` 或散落锁定版本。
- 前端依赖由 `frontend/package.json` + lock 文件统一管理，禁止通过 CDN 引入运行时依赖。
- 新增依赖前必须确认：框架（Wails / Eino / eino-ext）或内部包未提供同等能力（宪章 §4.2）。

### 1.2 网络与代理（SHOULD）

- 开发机在中国大陆时，Go 模块拉取使用 `GOPROXY=https://goproxy.cn,direct`；该配置不入库（属环境变量）。

## 2. 复用优先契约（禁止重复实现）

### 2.1 禁止重复实现（MUST NOT）

- 禁止重复实现流式事件协议（统一用 `internal/events` + `eventbus`）。
- 禁止重复实现工具参数 schema（统一用 `tool/utils.InferTool`）。
- 禁止重复实现模型调用（统一经 `provider.Registry`）。
- 禁止在前端手写 Wails 调用协议（统一用生成的绑定，见 §7）。

## 3. 代码组织与命名契约

### 3.1 包结构（MUST）

- 包结构遵循 `.rule/package-structure.md`；新增能力必须落入现有包，禁止新建平行顶层分层目录（`dto/`、`vo/`、`util/` 等）。
- 依赖方向：`services` → 领域包 → 基础设施包；禁止反向与循环依赖。

### 3.2 Go 命名（MUST）

| 类型 | 命名 | 示例 |
|---|---|---|
| 包 | 全小写单词，无下划线 | `agent`、`eventbus`、`tools` |
| Wails Service | `{Xxx}Service`，方法导出 | `ChatService.SendMessage` |
| 引擎/管理器 | `{Xxx}Engine` / `{Xxx}Manager` | `agent.Engine`、`tools.ApprovalManager` |
| 存储结构体 | 领域名词，无后缀 | `storage.Conversation` |
| Repo | `{Xxx}Repo` | `storage.ConversationRepo` |
| DTO | `{Xxx}DTO` | `services.ConversationDTO` |
| 事件类型常量 | `Event{Xxx}` | `events.EventToolCall` |
| 错误哨兵 | `err{Xxx}` | `services.errEmptyContent` |

### 3.3 前端命名（MUST）

- 组件文件 PascalCase（`ChatView.vue`），composable `useXxx.ts`，store `useXxxStore`（Pinia setup 语法）。
- API 访问一律经 `frontend/src/api/index.ts`，禁止组件直接 import 生成绑定目录。

### 3.4 注释（MUST）

- 包声明处必须有包职责注释（`// Package xxx ...`）。
- 导出类型、Wails Service 方法必须有中文职责注释；注释解释"为什么"，不复述"做什么"。
- 契约性代码（`StreamEvent`、迁移文件）必须注明契约规则与冻结状态。

## 4. 错误处理契约

### 4.1 错误传递（MUST）

- 错误包装用 `fmt.Errorf("...: %w", err)`，保留链；禁止丢弃 error 或仅返回字符串。
- 可判定的错误用哨兵变量（`errors.New` / `storage.ErrNotFound`），调用方用 `errors.Is` 判断。
- 禁止 `panic` 出现在请求路径；启动期致命错误才允许 `log.Fatalf`。

### 4.2 用户可见错误（MUST）

- 推给前端的错误必须带 `code` 与人类可读 `message`（见 `events.ErrorPayload`）。
- 上游模型错误必须分类（401/402/429）后转述，禁止裸抛英文堆栈。

## 5. 存储契约

### 5.1 迁移（MUST）

- schema 变更只允许新增迁移文件 `internal/storage/migrations/{NNNN}_{desc}.sql`，禁止修改已应用迁移。
- 迁移在事务内执行；版本号记录于 `schema_migrations`。

### 5.2 数据访问（MUST）

- SQL 一律参数化，禁止字符串拼接（`storage` 外禁止出现裸 SQL）。
- 写操作多步必须包事务；查询经 repo 方法，Service/Engine 不直接持有 `*sql.DB`。

## 6. 事件契约（前后端宪法）

### 6.1 StreamEvent（MUST）

- `internal/events/stream_event.go` 是前后端唯一事件契约，**冻结**：字段只增不改不删；新增事件类型必须向后兼容（前端忽略未知类型）。
- 后端事件必须经 `eventbus` 发布；禁止旁路直接调前端 API。

### 6.2 绑定生成（MUST）

- 前端绑定由 `wails3 generate bindings -ts -d frontend/bindings ./...` 生成，**禁止手改** `frontend/bindings/`。
- Service 方法签名变更后必须重新生成绑定并同步前端调用方。

## 7. Wails 应用契约

### 7.1 服务注册（MUST）

- 所有 Service 在 `main.go` 集中注册；Service 只做编排，业务逻辑在领域包。
- 应用级能力（窗口、托盘、菜单）集中在 `main.go`，禁止散落到 Service。

### 7.2 启动顺序（MUST）

- 存储打开 → 崩溃恢复（streaming 消息标记）→ 注册表/引擎装配 → 服务注册 → 窗口创建 → `app.Run()`。

## 8. 测试契约

### 8.1 分层（MUST）

- 纯逻辑（解析、白名单、路径校验、错误分类）用纯单元测试，不启数据库。
- 涉及持久化语义、多组件协作（审批/Hooks/记忆链路）用 E2E 测试：临时 `WALLE_DATA_DIR` + mock OpenAI 服务器 + fake 模型。

### 8.2 测试价值（MUST）

- 每个测试必须覆盖：业务规则、状态转换、契约行为、边界条件或持久化语义之一。
- 断言必须针对契约本身（事件序列、拦截结果、落库内容），禁止只断言 mock 透传。
- 禁止反射调用 private 方法；需覆盖的逻辑应抽为可测组件或经公开入口验证。

### 8.3 测试命名（SHOULD）

- 名称说明验证的契约，如 `TestApprovalDenyFlow`（拒绝后模型收到拦截结果），禁止夸大覆盖范围。

## 9. 静态检查与完成标准

### 9.1 提交前检查（MUST）

- Go：`go build ./...` + `go vet ./...` + `go test ./internal/...` 全绿。
- 前端：`npm run build` 通过。
- 格式：`gofmt -l` 无输出；前端随构建检查。

### 9.2 变更完成标准（MUST）

- 变更必须同时满足：编译通过、相关测试通过、文档同步（涉及设计决策时更新 `docs/` 对应章节）。

## 10. 安全红线契约

### 10.1 禁令（MUST NOT）

- 禁止提交密钥/Token 到仓库；禁止在日志、轨迹（`run_events`）中记录敏感信息。
- 禁止文件/命令工具绕过 workspace 校验（`tools.ResolvePath`）。
- 禁止高风险工具绕过审批链；禁止 Hook/插件执行绕过超时与输出限制。
- 禁止前端组件直接调用生成绑定目录之外的私有协议。

## 11. Git 代码提交规范契约

### 11.1 提交信息格式（MUST）

采用 Conventional Commits：

```
<type>(<scope>): <subject>
```

- `type`：`feat` / `fix` / `refactor` / `perf` / `docs` / `style` / `test` / `build` / `ci` / `chore` / `revert`。
- `scope`：优先完整模块名——`agent` / `tools` / `storage` / `events` / `eventbus` / `provider` / `hooks` / `skills` / `memory` / `services` / `frontend` / `main` / `rule` / `doc`；跨多模块横切变更省略 scope。
- `subject`：中文优先，动词开头，不加句号，≤ 50 字符。

示例：

- `feat(agent): 新增 ADK Runner 事件翻译层`
- `fix(tools): 修复审批总是允许被 Run 收尾清理`
- `docs(rule): 新增工程契约`

### 11.2 提交粒度（MUST）

- 原子提交：一个提交只做一件事；重构与功能变更分离。
- 规则文件（`.rule/`）独立提交，scope 用 `rule`。

### 11.3 提交前检查（MUST）

- 提交前必须满足 §9.1；禁止 `--no-verify` 绕过检查；禁止 force push 主分支。
