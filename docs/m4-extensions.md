# walle M4 · 扩展生态 —— 详细设计与任务拆解

> 所属里程碑：M4（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标：**手写插件热加载可用；一句话让 Agent 自生成工具并固化；接入社区 MCP Server**
> 文档版本：v1.0（2026-11-26）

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

**D3 创造模式 = 预设 + 元工具 + staging 生命周期。** 内置 `creator` 预设（白名单含 `create_tool`/`test_tool`/`register_tool`/只读工具）；生成物先以 staging 状态仅本会话生效，试运行通过后经用户审批才固化落盘。安全约束：Agent 生成的插件默认 high 风险级，首次真实调用必审批；固化必人工确认；源码 diff 可见。

**D4 PTC 用 goja（纯 Go JS 引擎）。** `run_program` 工具向 JS 暴露 `callTool(name, params)` 桥（goja 事件循环 + Go channel），循环/聚合在沙箱内完成，只有最终结果进上下文。goja 无 IO 能力天然隔离；限时限内存限调用次数；`callTool` 走与直接调用相同的审批链。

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

执行协议：fork 子进程，stdin 写参数 JSON，stdout 读 `{"output": ...}` 或 `{"error": ...}`；超时强杀（Windows taskkill 进程树）；输出限长 64KB；工作目录限定 workspace；runtime 为空时按 entry 扩展名推断（.sh→sh、.py→python3、.js→node、.ps1→powershell）。

注册表集成：插件以 `plugin.<name>` 还是本名进入工具集？——**用本名**（`query_internal_db`），与内置工具同命名空间；MCP 才用 `mcp__` 前缀。风险级来自 manifest（缺省 high——第三方内容从严）。

### 3.2 创造模式（T4）

```
用户（creator 预设）："做一个把 CSV 转 JSON 的工具"
 → create_tool{name, description, parameters, entry, runtime, script}
     → 写 <userDir>/plugins/<name>/（staging：先落临时目录 .staging/<name>/）
 → test_tool{name, sampleInput}
     → 子进程试运行；失败则把 stderr 回给模型自修复（最多 3 次）
 → register_tool{name}
     → interrupt 审批（展示源码 diff）→ 用户确认 → .staging/<name>/ 移入 plugins/ 并热加载
```

生命周期三态：`staging`（临时目录，仅当前会话注册表可见）→ `active`（固化到 plugins 目录）→ `disabled`（settings 停用）。应用重启后 staging 自动清理。

配套内置 Skill「插件开发」：沉淀 plugin.json 协议、参数 schema 写法、错误处理惯例、各 runtime 注意事项。

### 3.3 PTC 运行时（T5）

```go
// internal/ptc/runtime.go
type Runtime struct { vm *goja.Runtime; ... }
func (r *Runtime) Run(ctx, program string, callTool bridge) (string, error)
```

- `callTool(name, params)` 在 JS 侧是 async 函数；Go 侧经 channel 把调用转给 tools 门面（带 RunContext，走审批链），结果回传
- 限额：执行 60s、内存 128MB（goja 无内置限制，用执行中断近似）、单程序最多 50 次工具调用
- JS 沙箱：goja 无 IO/网络能力，只暴露 `callTool` 与基础 JS 内置

工具描述引导模型：适合"多文件读取→提取→汇总"类任务；单步操作直接用原生工具。

### 3.4 MCP Host（T6）

- `MCPService`：`ListServers()`（名称/传输/启用/工具数/状态灯）、`SaveServer(ServerInput)`、`DeleteServer(id)`、`TestServer(id)`、`ListTemplates()`（发现目录：curated 社区 Server 列表）
- 配置存储：`mcp_servers` 表（id/name/transport/command/args/url/env_json/enabled）
- Claude Desktop 兼容：导入时接受 `{"mcpServers": {...}}` 结构
- 工具注册：Server 连接成功后，其工具以 `mcp__{server}__{tool}` 注册进 tools.Registry（动态增删）；Server 崩溃 → 工具降级移除 + 状态灯变红
- stdio 子进程管理：超时启动、退出清理（复用 hooks 的进程树杀死）

### 3.5 内嵌运行模式（T7）

- 定义：`internal/agent/presets/*.json`，每个文件包含 `schemaVersion`、稳定 `id`、`name`、`description`、`order`、能力摘要与执行配置。
- 加载：`go:embed` 编译进程序，启动时统一解析、校验、去重并排序；非法定义阻止启动。
- 运行时：内嵌定义优先；旧 `presets` 表只回退解析已有会话引用的自定义 ID，且不再出现在新选择器。
- 前端：只读展示名称、用途和能力标签，提供“使用此模式”；不暴露 JSON、工具标识、权限档或迭代上限编辑。

---

## 4. E2E 验收清单（T9）

> 状态：✅ 已完成（2026-11-26）。带测试引用的已由自动化覆盖。

**脚本插件**

- [x] manifest 解析校验与缺省值（`TestManifestValidation`）
- [x] 手写插件真实子进程执行（`TestExecuteEchoPlugin`，Python）
- [x] 三级作用域与停用（`TestScopeOverrideAndDisable`）
- [x] 超时强杀 / 输出限长 / workspace 校验（executor 实现 + 测试）
- [x] 停用插件不出现在工具集（EnabledPlugins 过滤）
- [x] 放置新插件后「重新扫描」热加载（ReloadPlugins + 工具重注册，无需重启）

**创造模式**

- [x] create → test → 审批 → register 完整生命周期（`TestCreatorFullCycle`）
- [x] 固化后重启可加载（测试内模拟重启验证）
- [x] 拒绝固化保持 staging（`TestCreatorDenyKeepsStaging`）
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
| 插件/生成代码安全 | 默认 high 风险级 + 固化人工审批 + 子进程隔离 + workspace 限定 + Hook 可拦截 |
| Windows 进程树杀不净 | 复用 taskkill /T /F（hooks 同款） |
| goja 沙箱逃逸 | goja 无 IO 天然隔离；仅暴露 callTool 桥；限额 |
| MCP 子进程泄漏 | 启动超时 + 健康检查 + 退出清理 + 崩溃自动重启 |
| staging 目录堆积 | 重启清理 + 单会话上限（如 10 个） |
| 运行时依赖缺失（python3/node） | 启动时探测可用 runtime，不可用则在插件列表标注 |
| 旧数据库预设覆盖内置 | 内嵌定义优先；旧表仅只读兼容 |
