# walle M4 · 扩展生态 —— 详细设计与任务拆解

> 所属里程碑：M4（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标：**手写插件热加载可用；一句话让 Agent 自生成工具并固化；接入社区 MCP Server**
> 原始设计 v1.0（2026-11-26）。2026-12-14 核对扩展入口与验收范围，真实模型编排和社区 MCP 连接仍需人工验证。

---

## 1. 范围

### 1.1 本阶段交付

- 脚本插件：`plugin.json` + 执行脚本，热插拔（免编译），与 Skills 同构的三级作用域
- 创造模式：Agent 经自然语言自生成插件（create → 试运行 → 审批 → 固化），staging 三态生命周期
- PTC 运行时：`run_program` 工具（goja JS 引擎），模型写程序编排多步工具调用，中间结果不占上下文
- MCP Host：stdio + SSE/Streamable HTTP，配置兼容 Claude Desktop `mcpServers` 格式，内置发现目录
- 内嵌运行模式：程序开发者预定义，用户只选择

### 1.2 明确不做

- Go 编译型插件动态加载（.so）——宪章级决策，不做
- 远程 MCP 的 OAuth 认证（M6）
- 插件市场的服务端（本地 curated 列表即可）

### 1.3 关键设计决策

**D1 插件是"单目录纯文本资产"。** 一个插件 = `plugin.json`（声明：name/description/parameters schema/entry/runtime/riskLevel/timeoutMs）+ 执行脚本（sh/py/js）。调用时 fork 子进程，stdin 传参数 JSON、stdout 收结果 JSON。与 Skills 一样可 diff、可 git 管理、可分享——这是 Agent 能自生成的前提。

**D2 三级作用域与覆盖规则同 Skills。** 项目级 `<workspace>/.agent/plugins/` > 用户级 `~/.walle/plugins/` > 内置。重名时高级覆盖；每个插件可独立启停（settings 持久化）。

**D3 创造模式。** `creator` 预设提供 `create_tool`、`test_tool`、`register_tool` 及辅助工具。暂存插件绑定会话，试运行和固化为高风险操作。固化时另发专项审批。

**D4 PTC 使用 goja。** `run_program` 通过同步 `callTool` 使用当前 Run 的工具与审批策略。程序限时、限制工具调用次数，最终结果通过 `result` 返回。

**D5 MCP 走 eino-ext 官方组件。** `github.com/cloudwego/eino-ext/components/tool/mcp`，stdio 用本地 npx/uvx 启动，HTTP 用 SSE/Streamable。工具命名空间 `mcp__{server}__{tool}`。Server 配置兼容 Claude Desktop 格式（用户可直接抄社区配置）。

**D6 运行模式是程序资产。** 定义位于 `internal/agent/presets/*.json`，包含稳定 ID、名称、用途、能力摘要、系统提示词、工具白名单、权限档、技能与迭代上限；经 `go:embed` 随应用发布。用户端只展示名称、用途和能力摘要，不提供 JSON 或内部配置编辑。

---

## 2. 子任务拆解

| # | 子任务 | 产出物 | 依赖 | 验收标准 |
|---|---|---|---|---|
| **T1** | M4 设计文档 | 本文档 | — | 评审通过 |
| **T2** | 插件框架 | `internal/plugin/`（manifest/loader/executor）、`PluginService`、`mcp__*` 之外的注册接入 | M2 | 单测：manifest 解析校验、作用域覆盖、子进程执行协议、超时/输出限长、workspace 校验 |
| **T3** | 内置示例插件 | 内置 1-2 个插件（如 `json_format` 格式化、`word_count` 统计） | T2 | 内置插件开机可用 |
| **T4** | 创造模式 | `creator` 预设 + `create_tool`/`test_tool`/`register_tool` 元工具 + staging 生命周期 + 固化审批 | T2 | E2E：模型生成插件→staging 试运行→审批→固化→后续会话可用 |
| **T5** | PTC 运行时 | `internal/ptc/`（goja 沙箱 + callTool 桥）、`run_program` 工具 | M2 | E2E：模型写 JS 编排 3 次 file_read，最终只返回汇总；审批链生效 |
| **T6** | MCP Host | `internal/mcp/`（client manager + eino-ext 适配）、`MCPService`（配置/状态/发现目录） | M2 | E2E：mock MCP server（stdio echo）接入，工具出现且可调用 |
| **T7** | 内嵌运行模式 | `internal/agent/presets/*.json` + 加载校验 + ConfigService 列表 | M2 | 内置模式随打包加载；数据库影子不覆盖内嵌定义 |
| **T8** | 前端 | 插件管理页（含 staging 固化确认）、创造模式入口、MCP 管理页（发现目录）、运行模式选择 | T2–T7 | 页面可用，staging 弹层可操作 |
| **T9** | E2E 验收 | 验收清单 | 全部 | 第 4 章清单通过 |

工作量粗估（1 人）：T2(2d) T3(0.5d) T4(2d) T5(1.5d) T6(2d) T7(0.5d) T8(2d) T9(1d) ≈ **11.5 人日**。

---

## 3. 详细设计

### 3.1 插件清单与目录（T2）

```
<workspace>/.agent/plugins/
└── query_internal_db/
    ├── plugin.json      # 声明
    └── run.py           # 执行体
```

`plugin.json`：

```json
{
  "name": "query_internal_db",
  "version": "0.1.0",
  "description": "查询内部订单数据库，返回最近 N 条订单",
  "parameters": { "type": "object", "properties": { "limit": { "type": "integer", "default": 10 } } },
  "entry": "run.py",
  "runtime": "python3",
  "riskLevel": "low",
  "timeoutMs": 30000,
  "author": "user",
  "createdBy": "manual"
}
```

[执行器](../internal/plugin/executor.go) 启动子进程，stdin 写入 JSON 参数，stdout 读取 `output` 或 `error`，兼容普通文本。stdout 和 stderr 各使用 64 KiB 有界缓冲。脚本有执行超时，当前没有将子进程工作目录限定到会话根。

注册表集成：插件以 `plugin.<name>` 还是本名进入工具集？——**用本名**（`query_internal_db`），与内置工具同命名空间；MCP 才用 `mcp__` 前缀。风险级来自 manifest（缺省 high——第三方内容从严）。

### 3.2 创造模式（T4）

[Creator](../internal/plugin/creator.go) 通过三个受控工具管理暂存和固化。

1. `create_tool` 检查名称、入口与脚本，写入用户插件目录的 `.staging/<name>/`，记下所属会话。
2. `test_tool` 校验会话归属，用 `sampleInput` 试运行，返回执行结果或失败原因。
3. `register_tool` 核对暂存归属并发起固化审批。拒绝时保留暂存内容，允许后移入正式插件目录并重载。设置页可查看已登记插件的 manifest，审批内容不包含完整源码差异。

内置 [plugin-dev](../internal/skills/builtin/plugin-dev/SKILL.md) 提供清单、入口脚本和结果协议说明。

### 3.3 PTC 运行时（T5）

- [Runtime.Run](../internal/ptc/runtime.go) 为每次执行创建 goja 运行时。使用普通同步 JavaScript，`callTool(name, params)` 返回字符串，最终结果赋给全局变量 `result`。
- 默认超时 60 秒，最多 50 次工具调用。当前没有独立的 128 MB 内存上限。
- 调用受当前 Run 的策略和审批约束，不能递归调用 `run_program`。普通工具错误可由程序处理，操作结果边界或证据登记失败时停止后续调用。

### 3.4 MCP Host（T6）

- [MCPService](../internal/services/mcp_service.go) 提供 `ListServers`、`SaveServer`、`DeleteServer`、`SetServerEnabled`、`ImportClaudeConfig` 和 `ListTemplates`。设置页可导入 Claude Desktop 的 `mcpServers` 配置。
- [迁移 0006](../internal/storage/migrations/0006_mcp_servers.sql) 保存传输、命令参数、环境、URL、请求头、启用状态和连接结果。
- [连接管理器](../internal/mcp/manager.go) 支持 stdio、SSE 与 Streamable HTTP。初始化握手使用 30 秒超时，工具以 `mcp__{server}__{tool}` 登记为中风险。断开时移除相应工具并关闭连接。CLI 单次运行不启动 MCP 连接。

### 3.5 内嵌运行模式（T7）

- 定义：`internal/agent/presets/*.json`，每个文件包含 `schemaVersion`、稳定 `id`、`name`、`description`、`order`、能力摘要与执行配置。
- 加载：`go:embed` 编译进程序，启动时统一解析、校验、去重并排序；非法定义阻止启动。
- 运行时：内嵌定义优先；旧 `presets` 表只回退解析已有会话引用的自定义 ID，且不再出现在新选择器。
- 前端：只读展示名称、用途和能力标签，提供“使用此模式”；不暴露 JSON、工具标识、权限档或迭代上限编辑。

---

## 4. E2E 验收清单（T9）

> 2026-11-26 的完成记录涵盖下列已勾选项。真实模型生成编排代码及社区 MCP 服务联通仍未勾选。

**脚本插件**

- [x] manifest 解析校验与缺省值（`TestManifestValidation`）
- [x] 手写插件真实子进程执行（`TestExecuteEchoPlugin`，Python）
- [x] 三级作用域与停用（`TestScopeOverrideAndDisable`）
- [x] 子进程有超时与输出限制，超限截断导致 JSON 不能完整解析时返回明确错误（`TestExecuteLargeJSONOutputReturnsExplicitError`）。
- [x] 停用插件不出现在工具集（EnabledPlugins 过滤）
- [x] 放置新插件后「重新扫描」热加载（ReloadPlugins + 工具重注册，无需重启）

**创造模式**

- [x] create → test → 审批 → register 完整生命周期（`TestCreatorFullCycle`）
- [x] 固化后重启可加载（测试内模拟重启验证）
- [x] 拒绝固化保持 staging（`TestCreatorDenyKeepsStagingWithAutoApproval`）
- [x] staging 重启清理（`TestCleanStaging`）
- [x] 非法名/覆盖内置拒绝（`TestCreateValidation`）

**PTC**

- [x] 程序编排多次调用只返回 result（`TestRunProgramBasic`）
- [x] 工具失败不中断程序（`TestRunProgramToolFailure`）
- [x] 死循环超时 / 调用超限（`TestRunProgramTimeout` / `TestRunProgramCallLimit`）
- [x] 沙箱无 IO（`TestRunProgramNoIO`）
- [x] 高风险工具经 callTool 仍触发审批（ExecuteGuarded 复用，M2 审批测试覆盖）
- [ ] 真实模型编写 run_program 的行为（待人工确认）

**MCP**

- [x] Claude Desktop 配置导入（`TestImportClaudeConfig`，stdio + SSE）
- [x] 命名空间注册与断开注销（`TestNamespacedToolInfo` / `TestRegistryRemove`）
- [x] 发现目录（`TestMCPTemplates`）
- [ ] 真实社区 MCP Server 连接（需用户机 npx/uvx，人工验证项）

**运行模式**

- [x] 内嵌清单加载、schema 校验、去重与排序（`TestEmbeddedPresetCatalog`）
- [x] 内嵌定义优先于数据库影子（`TestResolvePresetPrefersEmbeddedAndSupportsLegacy`）
- [x] 旧自定义预设只读兼容（`TestListPresetsIncludesLegacyCustomAsReadOnly`）

---

## 5. 风险与注意点

| 风险 | 对策 |
|---|---|
| 插件与生成代码 | 按会话隔离暂存内容，校验入口并经过审批。脚本进程的系统权限另行评估 |
| Windows 进程树 | 验证取消和超时后的进程收尾，不将命令初始目录视为系统隔离 |
| PTC 执行 | 按运行时限制执行时长与工具次数，守卫继续校验每次调用 |
| MCP 连接 | 初始化使用超时，应用退出时关闭连接，异常断开后的恢复需要真实服务验证 |
| staging 目录堆积 | 重启清理 + 单会话上限（如 10 个） |
| 运行时依赖缺失（python3/node） | 启动时探测可用 runtime，不可用则在插件列表标注 |
| 旧数据库预设覆盖内置 | 内嵌定义优先；旧表仅只读兼容 |
