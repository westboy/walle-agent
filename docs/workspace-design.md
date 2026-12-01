# 会话级工作区设计（Phase 2）

> 状态：待评审 · 版本 v0.1（2026-12-01）
> 目标：把当前“所有会话共用用户主目录”改为“每个会话绑定一个工作目录”，并为后续终端能力铺路。

## 1. 背景与目标

当前 `conversations.workspace_path` 已建列但从未写入；Agent 工具、AGENTS.md、文件树都使用应用启动时的全局 workspace（用户主目录）。这导致三个问题：

1. 文件树打开的是 home，不是项目目录
2. 不同项目会话的工具可能读写同一根目录
3. 终端未来无处绑定

Phase 2 交付：新建会话时选工作目录、会话持久化、工具按会话根解析、文件树跟随会话、侧栏按工作区分组。

## 2. 非目标

- 不建独立 `projects` 表，不做完整项目管理
- 不支持创建后更换工作区（Phase 2 不可变）
- 不实现完整项目级扩展信任系统（Skills/Hooks/Plugins 的作用域隔离另立阶段）
- 不实现终端

## 3. 核心决策

### 3.1 Workspace 解析规则

| 输入 | 行为 |
|---|---|
| `workspace_path == ""` | 回退应用全局 workspace（兼容旧会话、headless 临时会话） |
| 非空、目录存在且可访问 | 规范化为绝对路径（`Abs` + `EvalSymlinks`），作为本会话有效根 |
| 非空但不存在/不是目录/不可访问 | **fail closed：明确报错，禁止静默回退全局根** |

- 创建时由 Service 校验；每次 Run 再校验一次，防止运行中目录失效
- Windows 路径比较不区分大小写；规范化后再比较，避免同一目录出现多个分组
- 工作区创建后不可变，避免历史消息、Goal、Task 的根目录快照不一致

### 3.2 工具根目录传递

采用 **RunContext 承载 + 工具单例**，不复制 Registry、不按 workspace 缓存 Engine：

1. `tools.RunContext` 增加 `Workspace string`
2. `Engine.run` 读取会话后计算有效 workspace，传给 `buildInstruction`、`HookContext`、`RunContext`
3. 六个 builtin 文件/Shell 工具在调用时通过 `WorkspaceFrom(ctx, constructorFallback)` 取根；构造函数 fallback 保留，兼容现有直接调用测试
4. `WrapWhitelist` 仍每次 Run 生成守卫包装，工具实例无需重建

这样同一 Engine/Registry 可并发服务不同工作区会话，PTC 桥接天然透传 RunContext。

### 3.3 项目级扩展的过渡策略

这是本次范围控制的关键。当前项目级 Skills/Hooks/Plugins 在启动时从全局 workspace 加载，且**没有首次信任确认流程**；直接让任意会话目录自动加载可执行扩展会突破现有安全设计。

Phase 2 采用以下过渡策略：

| 扩展 | Phase 2 行为 |
|---|---|
| `AGENTS.md` | **每次 Run 从会话有效 workspace 读取**并注入（沿用现有 8KB 上限） |
| Skills | 继续加载全局 workspace 的项目级 Skills；**不自动加载其他会话目录的 Skills** |
| Hooks | 继续只加载全局 workspace 的项目级 Hooks；**不自动加载其他会话目录的可执行 Hooks** |
| Plugins | 继续只加载全局 workspace 的项目级插件；**不自动加载其他会话目录的插件** |
| 个人记忆 | 保持全局，不引入 workspace 维度 |

理由：AGENTS.md 是既定的项目记忆机制且不执行代码；Skills/Hooks/Plugins 的作用域、首次信任、内容变更失效与并发隔离需要独立的规则与 UI 设计，不能边做边补。该限制必须写入工程契约，作为 Phase 2 的显式约束。

### 3.4 文件服务

`FileService` 从“单例全局根”改为“按会话解析根”：

- `ListDirectory(conversationID, path)`
- `ReadFile(conversationID, path, offset, limit)`
- `conversationID == ""` 时使用全局根（无会话浏览）；非空时加载会话并解析有效 workspace
- 前端不允许传任意绝对根路径，继续由 `ResolvePath` + `EvalSymlinks` 双校验

### 3.5 派生流程

| 流程 | 工作区行为 |
|---|---|
| 子智能体普通隐藏会话 | 继承父会话 workspace |
| Worktree 子会话 | 使用 worktree 路径作为根 |
| 多模型对比影子会话 | 继承主会话 workspace |
| 后台/cron/闲时 Task | 无需改 schema，执行时经 Engine 解析目标会话 |
| Headless `RunOnce` | 创建临时会话时写入应用 workspace；CLI 增加 `--workspace` |

**Worktree 兼容**：当前 `WorktreeManager` 捕获全局根。Phase 2 对非全局 workspace 会话**禁用 worktree 隔离**，退化为普通子智能体（同工作区执行），并在设计/测试中明确；Worktree 的 workspace 参数化留待后续。

### 3.6 MCP 与插件边界

- MCP Server 保持全局连接，不作为 workspace 沙箱；文档需明确其可访问范围不受会话根限制
- 插件子进程当前未设置 cwd，Phase 2 不扩大项目插件加载范围，保持全局 only

### 3.7 Goal 与 Plan 互斥

Goal（持续推进直至达成）与 Plan（只读分析、不做修改）在产品语义上互斥：

- 后端 `GoalEngine.Start` 与会话预设为 `plan` 时拒绝创建 Goal，返回明确错误；每轮迭代前复核，预设变为 plan 则将 Goal 置为 `blocked` 并提示切换模式
- 前端模式芯片选中「计划（只读分析）」时禁用「目标」动作；已有活跃 Goal 时禁用计划档，提示先暂停/终止
- Goal 创建弹窗捕获后端错误并通过 Naive UI `message` 展示，避免静默失败

## 4. API 契约

```go
// ChatService
CreateConversation(modelRef, presetID, workspacePath string) (*ConversationDTO, error)

type ConversationDTO struct {
    // ...existing fields
    WorkspacePath string `json:"workspacePath"`
}

// FileService
ListDirectory(conversationID, path string) ([]FileEntryDTO, error)
ReadFile(conversationID, path string, offset, limit int) (FileContentDTO, error)
```

- 所有 Service 签名变化后重新生成 Wails 绑定，禁止手改
- `Dialogs.OpenFile` 已支持目录选择（`CanChooseDirectories: true`），无需新增 Dialog Service

## 5. 前端交互

1. **新建会话**：侧栏与命令面板共用“选择工作区 → 创建会话”动作；原生目录对话框取消则不创建
2. **侧栏分组**：工作区为顶层分组（目录名 + 完整路径 tooltip），组内保留“今天/昨天/更早”；空值显示“默认工作区”
3. **文件树**：监听当前会话/工作区变化，清空目录缓存、展开状态、当前文件与错误；目录请求增加代次令牌，丢弃切换前的迟到响应
4. **旧会话**：归入“默认工作区”，文件树由后端回退全局根
5. **失效工作区**：文件树与新建/运行入口显示明确错误，不静默回退

## 6. 规则补充草案（实现前写入 `.rule/engineering-contract.md`）

1. 会话工作区解析优先级：会话显式值 > 应用全局值；显式值失效必须报错，禁止静默回退
2. 工作区路径须规范化并验证存在、为目录、可访问；Windows 比较不区分大小写
3. Phase 2 工作区创建后不可变；RunContext 必须携带有效工作区，builtin 文件/Shell 工具只从 RunContext 取根（构造函数值仅作兼容 fallback）
4. Phase 2 项目级扩展策略：AGENTS.md 按会话根加载；Skills/Hooks/Plugins 仍只从全局 workspace 加载，禁止自动加载未信任会话目录的可执行扩展
5. 非全局 workspace 会话暂不支持 Worktree 隔离，退化为普通子智能体

## 7. 实施顺序

1. **规则先行**：工程契约新增“会话工作区”条款（独立 `rule` 提交）
2. **后端契约**：ChatService/DTO、FileService 签名、绑定生成
3. **运行时**：Engine 有效 workspace 解析、RunContext 透传、六个 builtin 工具改造、AGENTS.md 按会话读取
4. **派生兼容**：子会话/对比影子会话继承、RunOnce/CLI、Worktree 降级
5. **前端**：共享新建动作、侧栏分组、文件树跟随工作区与缓存隔离
6. **测试与文档**：契约测试、实机验证、架构/UI/README 同步

## 8. 测试与验收

- 两个不同 workspace 的会话共用同一 Engine/Registry，工具互不串根
- 跨 workspace 绝对路径、`..`、符号链接逃逸均被拒绝
- AGENTS.md 来自正确会话根；旧会话空值回退全局
- 失效 workspace 明确报错，不回退
- 子智能体/对比影子会话继承正确根；Worktree 在非全局根下降级
- 文件树切换会话后不展示旧工作区缓存，迟到响应被丢弃
- 侧栏与命令面板两条新建入口行为一致；取消选目录不创建
- `go build/vet/test` 与 `npm run build` 全绿

## 9. 风险与回滚

- **最大风险**：工具根改造遗漏导致某工具仍写全局目录 → 以跨根契约测试覆盖六个 builtin + PTC
- **扩展语义**：Phase 2 只切换 AGENTS.md，项目 Skills/Hooks/Plugins 仍全局 → 规则与 UI 文案必须明确，避免误期望
- **Worktree 降级**：非全局会话失去隔离并行 → 显式提示，后续参数化 Manager
- **回滚**：工作区字段已存在，无需迁移；回滚时忽略 `workspace_path` 即恢复全局行为，数据不丢失
