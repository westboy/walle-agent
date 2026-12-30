# 运行环境与项目上下文地图设计

> 状态：Phase 1/2/3/4A 已实施 · 2026-12-26
>
> 基线：`main` 分支 `030ce5b`
>
> 目标：用可核验、有预算、按需加载的上下文，减少模型探索目录和猜测环境的成本，同时不把完整仓库索引常驻系统提示。
>
> 关联设计：[项目工具链识别与命令前置校验](project-toolchain-design.md)、[工程契约 §5.10](../.rule/engineering-contract.md)、[工程契约 §5.6](../.rule/engineering-contract.md)、[工程契约 §6](../.rule/engineering-contract.md)

## 1. 背景与问题

walle 已经具备较好的项目执行上下文基础：

- 系统提示会注入预设提示词、根目录 `AGENTS.md`、项目执行上下文、技能索引、记忆索引和插件索引。
- `internal/workspace/project_profile.go` 会检测常见项目标记、包管理器、脚本名和常用命令。
- `dir_list`、`grep`、`file_read` 可以按需读取项目结构。
- 上下文超窗时会压缩历史对话。

但在新项目或大型仓库中，模型仍然需要多次调用 `dir_list`、`grep` 和 `file_read` 才能回答以下问题：

1. 当前运行的 walle 是什么版本、什么平台、哪些能力可用？
2. 当前项目是 Git 仓库吗？在哪个分支、哪个提交、工作区是否干净？
3. 顶层目录和关键入口在哪里？
4. 这是 monorepo 吗？主要子项目分别使用什么工具链？
5. 项目规则、设计文档、前端、后端和测试分别位于哪里？

如果每次都注入完整文件树，又会带来三个问题：

- 系统提示膨胀，长期占用上下文窗口；
- 目录结构和文件内容快速变化，静态索引容易过期；
- 把无关文件、秘密文件和构建产物暴露给模型。

因此需要一种**分层上下文机制**：常驻极小的事实简报，详细地图按需获取。

## 2. 设计目标

1. 减少模型在新项目中的探索轮次和无关文件读取。
2. 提供可核验的运行环境与项目事实，减少猜测。
3. 控制常驻提示和单次工具结果的 token 预算。
4. 保证地图新鲜度、截断状态和失败原因可见。
5. 复用现有工作区解析、只读附加根、完全访问和工具守卫边界。
6. 不引入向量数据库、外部索引服务或新的顶层包。
7. 可灰度、可关闭、可度量，不因索引失败影响主任务。

## 3. 非目标

- 不常驻完整文件树、完整符号表或全量代码内容。
- 不建设语义向量索引、Embedding 检索或跨项目代码搜索。
- 不用地图替代真实文件读取，也不允许模型仅凭地图确认实现细节。
- 不自动执行安装、构建、测试或修复命令。
- 不绕过 `AGENTS.md`、`.rule/`、审批链和工作区权限。
- 不在首期支持跨工作区聚合索引。
- 不默认自动改写项目内文档，也不把生成地图当作权威源码。
- 不把宿主绝对路径、用户目录、密钥或原始错误写入提示。
- Phase 4A 不检测编辑器/GUI 程序，不提供“在编辑器中打开”，不自动安装或启动任何工具。

## 4. 现状与复用边界

### 4.1 当前提示组装

`internal/agent/engine.go` 的 `buildWorkspaceInstructionForTools` 当前按顺序组装：

1. 预设系统提示；
2. 根目录 `AGENTS.md`，最多 8000 字符；
3. `projectContextInstruction` 注入的项目执行上下文；
4. 可用技能索引；
5. 长期记忆索引；
6. 插件索引。

本设计不新建第二套提示组装流程，而是扩展现有项目上下文，并在合适位置加入极小的运行环境段。

### 4.2 当前项目检测

`internal/workspace/project_profile.go` 已经提供：

- 受限深度和条目数的项目扫描；
- Node、Go、Rust、Python、Java 等常见标记识别；
- 包管理器及证据来源；
- 脚本名和受控常用命令；
- 扫描截断标记。

项目地图应复用这些边界常量、忽略目录和路径规范化能力，不再实现一套并行扫描器。

项目标记只能说明“项目声明使用某工具链”，不能证明对应 CLI 已安装。Phase 4A 新增独立的 `internal/hostprobe`，通过 `exec.LookPath` 和固定版本命令确认宿主机能力；该探针不扫描工作区，也不属于 `project_map`。

### 4.3 当前目录与搜索工具

- `dir_list` 支持深度限制、单层截断和忽略目录。
- `grep` 支持路径范围、文件过滤和大小限制。
- 两者都通过 `tools.OpenFileToolPath` 取得有效根，并遵守只读附加工作区和完全访问语义。

`project_map` 必须复用同一路径入口，不能直接使用裸 `filepath.Walk` 绕过工作区边界。

## 5. 总体方案

采用“两层常驻 + 一个按需工具”：

```text
系统提示
├─ 预设与项目规则
├─ 运行环境简报（极小，常驻）
├─ 项目执行简报（小，常驻）
│  ├─ Git 分支 / HEAD / dirty 数量
│  ├─ 项目类型与包管理器
│  └─ 顶层目录与关键入口
├─ 技能 / 记忆 / 插件索引
└─ 不注入完整项目地图

模型按需调用
└─ project_map(path, depth, max_tokens)
   ├─ 返回裁剪后的目录树
   ├─ 返回关键入口文件
   ├─ 返回新鲜度与截断标记
   └─ 不返回文件正文
```

### 5.1 常驻运行环境简报

目标预算：**不超过 150 token**。

建议内容：

```text
## 运行环境
walle dev (commit b633145) · windows/amd64 · go1.26
host: git✓ go✓ node✓ python✓ pnpm✗
当前日期：2026-12-26
工作区：已绑定；权限：需批准；执行模式：普通会话
进度格式：ordered/v2
```

原则：

- 只注入稳定、可核验、能改变模型行为的事实。
- 不注入完整工具列表，工具定义已经由 ADK 提供。
- 不注入会话标题、用户姓名、项目绝对路径或模型密钥。
- 宿主机工具只注入紧凑状态摘要；完整版本、分类和探测时间通过 ConfigService API 查询，不进入常驻提示。
- `dev` 版本没有区分度时保留 `dev`，但必须同时给出可用的构建提交号。
- 运行环境不可用时省略对应字段，不阻塞 Run。

### 5.2 常驻项目执行简报

目标预算：**不超过 800 token**。

建议内容：

```text
## 项目简报
git: main@b633145 (dirty: 3)
projects:
- . : go；go build ./... / go vet ./... / go test ./...
- frontend : node；pnpm；脚本 build / dev / test
  - 注意：未找到 pnpm 可执行文件；不要声称可以运行该包管理器命令。
key paths: AGENTS.md, .rule/, docs/, frontend/src/, internal/
map freshness: 2026-12-26T12:20:00+08:00；扫描未截断
```

项目简报应与现有 `FormatProjectContext` 合并为同一章节，避免重复包管理器信息。

### 5.3 按需项目地图工具

工具名建议：`project_map`。

默认预算：**1200 token**；允许范围：256–4000 token。

适用场景：

- 新项目首次接触；
- 跨模块修改；
- 找不到入口文件；
- 需要理解 monorepo 结构；
- 用户要求“先看一下项目结构”。

不适用场景：

- 已明确知道目标文件；
- 单文件小改动；
- 只需要读取一个函数；
- 规则和入口已由 `AGENTS.md` 明确指出。

## 6. 运行环境上下文设计

### 6.1 数据来源

建议由应用装配层提供结构化运行时信息，通过 `EngineDeps` 注入 Agent，而不是让 Agent 直接读取进程全局变量或 CLI 参数。

建议类型：

```go
type RuntimeInfo struct {
    AppName       string
    Version       string
    Commit        string
    BuildDate     string
    GOOS          string
    GOARCH        string
    GoVersion     string
    ProgressSchema string
}
```

来源优先级：

1. 构建时由 `scripts/build.sh` 通过 `-ldflags` 注入 `internal/app` 的版本、提交号和构建时间，GUI 与 CLI 共用；
2. 开发构建使用 `debug.ReadBuildInfo` 的 `Main.Version` 与 `vcs.revision` 回退；
3. 构建时间仅在 `-ldflags` 提供时展示；无法取得提交号或构建时间时省略，不伪造。

实现位于 `internal/app/build_info.go`，由应用装配层转换为 `agent.RuntimeInfo` 注入 Engine。开发构建不在运行时读取用户当前目录的 Git 状态，避免把用户项目提交号误报为 walle 提交号。`cmd/walle` 的 `update` 与 GUI 使用同一构建信息源。

### 6.2 注入规则

- 每个 Run 开始前生成一次，不在每次模型请求时重复读取。
- 只注入非空字段。
- 日期使用运行环境本地时区，格式 `YYYY-MM-DD`。
- 不注入精确到秒的当前时间，避免无意义的变化。
- `OmitLocalContext=true` 的内部 Run 不注入本地运行环境。
- 对比 Run 当前使用 `OmitLocalContext=true`，因此不注入本地运行环境或项目简报；Phase 1 保持该现状，不引入“对比 Run 最小本地上下文”。

## 7. 项目简报设计

### 7.1 Git 事实

通过 `internal/gitdiff` 或 workspace 领域包使用固定只读参数获取：

- 是否 Git 仓库；
- 当前分支； detached HEAD 时显示短提交号；
- HEAD 短 SHA；
- dirty 文件数量，不默认列出文件名；
- 是否 submodule；
- 仓库根相对于工作区的位置。

约束：

- 关闭外部 diff、textconv、pager 和可选锁；
- 设置超时；
- 限制输出大小；
- Git 不可用时静默省略 Git 段；
- 不把 `.git` 内部路径、用户目录或远端 URL 注入提示。

### 7.2 顶层目录与关键入口

只扫描工作区顶层和少量固定子目录，不递归全仓。

关键文件启发式：

- 规则：`AGENTS.md`、`.rule/`、`CONTRIBUTING.md`；
- 文档：`README*`、`docs/`；
- 前端：`frontend/`、`src/`、`app/`、`pages/`；
- 后端：`internal/`、`server/`、`api/`；
- 测试：`tests/`、`test/`、`*_test.go`、`*.test.ts`；
- 配置：`go.mod`、`package.json`、`Cargo.toml`、`pyproject.toml` 等。

输出只包含相对路径和目录名，不读取文件正文。

### 7.3 项目版本

“项目版本”分三类，分别处理：

1. **Git 项目**：以分支、HEAD、dirty 状态作为版本事实，优先于语义版本号。
2. **Node 项目**：可读取 `package.json.version`，但只作为展示信息，不替代 Git 事实。
3. **非 Git 项目**：不强行生成版本号；可记录主要清单文件的存在性和最后修改时间。

语义版本号不能证明当前磁盘代码状态，因此不能单独作为索引新鲜度依据。

## 8. `project_map` 工具设计

### 8.1 输入

```json
{
  "path": ".",
  "depth": 2,
  "max_tokens": 1200,
  "include_files": true
}
```

| 字段 | 默认值 | 约束 | 说明 |
|---|---:|---:|---|
| `path` | `.` | 工作区相对路径 | 只读附加根可按现有规则使用绝对路径 |
| `depth` | `2` | `1..4` | 相对 `path` 的递归深度 |
| `max_tokens` | `1200` | `256..4000` | 输出预算，包含结构标记 |
| `offset` | `0` | 非负整数 | 已扫描节点的分页起点，不影响缓存键 |
| `include_files` | `true` | 布尔 | 是否显示文件节点；关闭时只显示目录 |
| `follow_links` | `false` | 布尔 | 是否跟随工作区内的安全符号链接/Junction；外部链接永不跟随 |

### 8.2 输出

示例：

```text
# 项目地图
root: frontend/src
freshness: 2026-12-26T12:20:00+08:00
git: main@b633145 (dirty: 3)
truncated: false

components/
  ApprovalModal.vue
  AssistantMessage.vue
  FileChangeCard.vue
  FileChangeGroup.vue
composables/
  messageOutputs.ts
  taskPresentation.ts
stores/
  conversation.ts
  messageOutputs.ts
views/
  ChatView.vue

key entrypoints:
- frontend/src/main.ts
- frontend/src/App.vue
- frontend/package.json
```

输出必须包含：

- `root`；
- `freshness`；
- Git HEAD（可得时）；
- `truncated`；
- 忽略目录说明（可折叠为一行）；
- 关键入口文件（有空间时）。

### 8.3 输出格式原则

- 使用稳定、可解析的纯文本，不返回 Markdown 表格。
- 路径统一使用 `/`。
- 文件按名称排序，目录优先。
- 不返回文件正文、Diff、哈希或符号内容。
- token 超预算时优先保留目录骨架和关键入口，裁剪深层文件。
- 截断时明确标记，不得让模型误认为地图完整。分页按深度升序、同层目录优先，显示带父目录的路径；关键入口、项目标记等摘要不计入节点数，也不保证跨页补齐。
- 根为第 0 层，depth 指展开目录的递归深度，边界目录的直接子项可能显示到 depth+1。scanned_max 和 page_max 分别指已扫描节点和本页节点的最大层级，不是仓库真实深度。过滤掉的条目不计入 scanned。
- token_budget 表示输出受限；scanned 为本次扫描可展示的节点数，returned 为本页数，remaining 为后续已扫描但未展示的数量，first 为首个待展示路径预览。has_more 仅描述已扫描节点。有 next_offset 时保持扫描参数不变，用其值作为下一次 project_map 的 offset；目录变化后从 0 重查。若首项放不下，增大 max_tokens 或缩小 path，不原样重试。
- dir_limit、scan_limit、timeout、unreadable、cycle、link_limit 表示扫描受限，可与预算裁剪同时出现。total=unknown 时翻完页也不能推断路径不存在；对子目录重新调用 project_map，或按可用工具使用 dir_list、grep、file_read 核实。

### 8.4 工具注册与预设

- 实现位于 `internal/tools/builtin/project_map.go`。
- 领域扫描、预算格式化与进程内缓存位于 `internal/workspace/project_map.go` 和 `internal/workspace/project_map_cache.go`。
- 在 `internal/app/app.go` 的 `registerBuiltinTools` 中注册。
- `RiskLow`、`EffectNone`，不进入审批。
- 只开放主工作区与显式只读附加根；完全访问不得扩大 `project_map` 的路径范围，但不得仅因当前 Run 为完全访问而隐藏该工具，宿主外部路径继续拒绝。
- 内置预设中，已包含 `dir_list` 或 `grep` 的预设显式加入 `project_map`。当前为 `creator`、`plan`；通配符预设自动获得；`minimal`、`chat` 保持不变。自定义历史预设不自动修改。
- 计划模式固定只读集合加入 `project_map`；检测到计划观察者时绕过缓存实时扫描，并通过 `ObserveWorkspaceFS` 记录真实目录读取。

### 8.5 符号链接与 Junction 策略

项目地图应支持识别链接，但不能把“支持链接”实现成“无条件跟随链接”。

#### 8.5.1 节点类型

地图中的节点分为：

- `dir`：普通目录；
- `file`：普通文件；
- `symlink`：符号链接；
- `junction`：Windows Junction；
- `external_link`：指向工作区外部的链接，只显示标记，不显示宿主目标路径。

示例：

```text
shared -> internal target (indexed)
vendor-link -> external target (not indexed)
```

#### 8.5.2 默认行为

- 默认 `follow_links=false`：只展示链接节点，不递归目标。
- 链接目标不注入宿主绝对路径。
- 外部链接、失效链接、循环链接都标记为不可索引。
- 写入、撤销和文档生成继续拒绝符号链接/Junction，不因项目地图支持链接而改变写安全边界。

#### 8.5.3 安全内部链接

当 `follow_links=true` 时，仅允许跟随同时满足以下条件的链接：

1. 解析后的目标仍在同一已授权主工作区内；
2. 目标不是 `.git`、`.walle`、秘密目录、依赖目录或构建产物；
3. 未形成循环；
4. 链接深度不超过 4；
5. 总条目数和 token 预算未超限；
6. 使用 `os.Root`、`Lstat`、`EvalSymlinks` 和目录身份复核，不依靠字符串前缀判断。

如果链接指向已显式授权的只读附加工作区，必须通过 `workspace.Resolver` 重新确认归属；未授权的附加根不能因为链接存在而自动放行。

#### 8.5.4 缓存键

缓存键必须加入 `follow_links`。链接目标变化时，通过链接节点元数据或目录项变化触发失效；不能仅缓存链接名称。

## 9. 缓存与失效

### 9.1 缓存范围

首期使用进程内缓存，不落 SQLite，不跨进程共享。Phase 3 的后台探索与项目地图持久化复用同一扫描器和缓存，但只把有界地图事实写入应用数据目录或显式启用的项目 `.walle/context/`，不把完整地图常驻注入提示。

已实施参数：

- TTL：60 秒；
- 最大条目：32；
- 单次扫描超时：2 秒；
- 单次最大访问条目：4000；
- 单层最大返回条目：200（读取 201 项用于判断截断）；
- 最大输出 token：4000。

### 9.2 缓存键

```text
workspaceIdentity + normalizedPath + displayRoot + depth + includeFiles + followLinks + indexVersion + gitHead + gitRef
```

`indexVersion` 是地图格式和忽略规则的版本号，规则变化时递增。`displayRoot` 区分主工作区相对路径与 `additional://<rootId>` 命名空间；缓存键不保存宿主绝对路径。

### 9.3 失效条件

- Git HEAD 变化；
- 工作区身份变化；
- 已扫描目录的目录项指纹变化（包含链接目标分类，不保存或展示链接目标路径）；
- `project_map` 规则或忽略目录变化；
- 缓存 TTL 到期；
- 文件写入导致目录结构变化。

普通文件内容修改不改变目录地图，不需要仅因内容编辑而失效。若未来增加符号索引，则必须把内容哈希或文件 mtime/size 纳入失效条件。计划模式检测到 `WorkspaceObserver` 时完全绕过缓存，避免缓存命中替代真实只读观察。

### 9.4 新鲜度展示

工具结果必须显示：

- 生成时间；
- Git HEAD（可得时）；
- 是否截断；
- 是否降级；
- 缓存命中、实时扫描或计划观察绕过。

项目简报继续显示自身生成时间与扫描状态，但不写入完整地图。模型指令必须明确：地图只用于定位，修改前仍要读取真实文件。

### 9.5 后台探索与项目内持久化（Phase 3，实现完成）

项目地图可以由后台任务定期探索并持久化，但不建议把“自动生成的文件”直接放进普通 `docs/` 并长期覆盖。推荐定位为：

- **机器可读结果**：`.walle/context/project-map.json`；
- **人类可读副本**：`.walle/context/project-map.md`；
- **默认关闭项目内写入**：首期默认持久化到应用数据目录；
- **用户显式启用项目内持久化**：写入 `<workspace>/.walle/context/`，并提示其可能出现在 Git 未跟踪列表中；
- **团队共享导出**：提供显式“导出项目地图文档”动作，由用户决定是否提交到 `docs/`。

#### 9.5.1 为什么默认不放普通 docs

1. 后台自动更新会持续产生 Git diff，污染提交历史。
2. 地图可能包含目录名、内部模块名或项目结构，不适合无意中公开。
3. 自动生成文档容易与手写文档混淆。
4. 一旦提交到仓库，其他开发者可能把过期地图当作事实。

因此项目内持久化只作为本地缓存；需要团队共享时再显式导出。

#### 9.5.2 推荐目录

```text
<workspace>/
└─ .walle/
   └─ context/
      ├─ project-map.json
      └─ project-map.md
```

`.walle` 已经被附件机制使用，并且目录扫描工具默认忽略它，可避免地图扫描自身产生递归。

如果工作区是 Git 仓库，推荐在用户启用项目内持久化时：

- 默认只提示，不自动修改 `.gitignore`；
- 用户选择“仅本机忽略”时，写入 `.git/info/exclude`，不进入提交；
- 用户选择“团队共享”时，走显式导出流程，不后台覆盖。

#### 9.5.3 JSON 结构

```json
{
  "schema_version": 1,
  "generated_at": "2026-12-26T12:30:00+08:00",
  "workspace_key": "sha256:...",
  "git": {
    "branch": "main",
    "head": "b633145",
    "dirty_count": 3
  },
  "scan": {
    "root": ".",
    "depth": 3,
    "entries": 842,
    "truncated": false,
    "duration_ms": 46
  },
  "projects": [],
  "directories": [],
  "links": [],
  "entrypoints": [],
  "ignored": ["node_modules", "dist", ".git", ".walle"]
}
```

约束：

- 不保存宿主绝对路径；
- 不保存文件正文；
- 不保存秘密文件内容；
- `workspace_key` 使用稳定身份哈希，不使用用户目录明文；
- JSON 是缓存事实来源，Markdown 只是渲染副本。

#### 9.5.4 Markdown 结构

```markdown
# walle 项目地图

> 自动生成，请勿手改。生成时间：2026-12-26 12:30
>
> Git：main@b633145（dirty: 3）
>
> 扫描：未截断

## 项目
- .：Go
- frontend：Node / pnpm

## 关键入口
- AGENTS.md
- .rule/
- frontend/src/
- internal/

## 目录地图
...
```

Markdown 必须带新鲜度和截断标记，不能看起来像手写设计文档。

#### 9.5.5 后台探索触发

- 首次绑定或打开项目；
- 用户调用“刷新项目地图”服务 API（首期不强制接入完整界面入口）；
- Git HEAD 或目录结构显著变化；
- 空闲时检测到过期；
- 新项目创建后的第一次任务启动前。

默认策略：

- 防抖 5–10 秒；
- 同一工作区同时最多一个探索任务；
- 单次扫描超时 2–5 秒；
- 用户切换工作区时取消旧任务；
- 探索失败不影响对话和工具执行。

#### 9.5.6 探索方式

推荐“确定性扫描 + 可选摘要”，不要让后台 Agent 无边界自由探索：

1. `workspace` 包扫描目录、项目标记、Git 事实和关键入口；
2. 生成 JSON；
3. 可选调用低成本模型把 JSON 压缩成中文 Markdown 摘要；
4. 模型失败时回退规则化 Markdown，不阻塞持久化。

如果未来允许模型探索，也必须限制：

- 只读工具；
- 固定路径范围；
- 最大工具调用次数；
- 最大读取字节数；
- 禁止写入项目文件；
- 禁止执行 Shell；
- 禁止读取秘密和 `.walle` 自身。

#### 9.5.7 原子写入与并发

- 先写同目录临时文件；
- 刷新并关闭文件；
- 使用排他锁或单实例任务防止并发覆盖；
- 原子替换 JSON 和 Markdown；
- 替换失败时保留上一份有效地图；
- 进程退出或取消时清理临时文件；
- 不使用数据库长事务持有文件锁。

#### 9.5.8 提示词消费

后台持久化**不等于常驻注入完整地图**。系统提示仍只注入项目简报，并在预算允许时追加一行安全的地图状态：

```text
项目地图：.walle/context/project-map.md（生成于 12:30，fresh）
```

默认写入应用数据目录时只显示“应用数据目录”，不注入宿主绝对路径。模型需要细节时：

- 调用 `project_map` 获取预算内片段；或
- 在用户显式启用项目内持久化时读取生成文档；或
- 直接读取真实源码。

地图超过 5 分钟、目录指纹或 Git HEAD 变化时显示 `stale`，并触发后台刷新。

### 9.6 宿主机 CLI 能力探针（Phase 4A）

#### 9.6.1 边界

宿主机能力与项目结构是两类事实：

- `project_map` 回答“工作区里有什么”；
- `hostprobe` 回答“这台机器能否执行项目所需的 CLI”。

`hostprobe` 不向模型注册新工具，不写入项目地图，不读取文件正文，也不扩大工作区、完全访问或附加根权限。

#### 9.6.2 探测目录

首期只探测低成本、强确定的 CLI：

| 分类 | 工具 |
|---|---|
| 核心 | `git`、`go`、`node`、`python`/`python3`/`py`、当前平台 Shell |
| Node | `pnpm`、`npm`、`yarn`、`bun` |
| 其他语言 | `cargo`、`rustc`、`java`、`mvn`、`gradle`、`ruby`、`php` |
| Python 工具 | `pip`/`pip3`、`uv` |
| 构建与容器 | `make`、`task`、`docker`、`bundle`、`composer` |
| Shell | `sh`、`bash`、`zsh`、`powershell`、`pwsh`、`cmd` |

编辑器、IDE 和 GUI 程序检测延后到 Phase 4B；本期只返回 CLI 能力。代码编辑器入口使用的探测由 `FileService` 独立完成，不进入 hostprobe 快照或提示词。

#### 9.6.3 生命周期与缓存

1. 应用启动后异步探测核心 CLI，不阻塞窗口和 Run；
2. 打开项目、绑定工作区或 CLI 指定工作区时，按项目标记补探所需工具；
3. 可用/降级结果缓存 5 分钟，不可用结果缓存 60 秒；
4. ConfigService 提供手动刷新，刷新绕过缓存；
5. 应用停机取消探测并等待收尾；取消、超时和失败不改变应用或 Run 终态。

#### 9.6.4 安全执行

- 只使用 `exec.LookPath` 与目录中的固定版本参数；
- 不通过 Shell，不使用用户输入拼接探测命令；
- 单个候选命令超时 1.5 秒、合并输出最多 4096 字节、并发最多 4 个；
- 只保存解析后的版本号，不保存可执行路径、完整 PATH、原始输出或原始错误；
- 不自动安装工具，不启动编辑器，不扫描磁盘。

#### 9.6.5 状态与消费

状态统一为 `unknown / available / unavailable / degraded`：

- `unknown`：尚未探测或探测被取消；
- `available`：已定位且版本命令成功；
- `unavailable`：所有候选均未定位；
- `degraded`：已定位但版本命令失败或超时。

消费方式：

1. 运行环境简报注入核心工具的紧凑状态，如 `host: git✓ go✓ node✓ pnpm✗`；
2. 项目简报为所需工具追加不可用/降级提示；
3. `shell_exec` 在启动前对白名单内已知命令做 `LookPath` 复核，只拒绝确认不可用的工具；
4. ConfigService 的 `GetHostCapabilities` / `RefreshHostCapabilities` 返回完整安全 DTO，供后续设置页使用。

## 10. Token 预算与提示优先级

### 10.1 预算

| 内容 | 常驻/按需 | 建议预算 |
|---|---|---:|
| 运行环境简报 | 常驻 | ≤150 token |
| 项目执行简报 | 常驻 | ≤800 token |
| `project_map` | 按需 | 默认 1200，最大 4000 token |
| `AGENTS.md` | 常驻 | 维持现有 8000 字符上限 |
| 完整文件树 | 不提供 | 0 |

### 10.2 提示优先级

空间不足时按以下优先级保留：

1. 预设系统提示；
2. `AGENTS.md` 与 `.rule/` 指向的项目规则；
3. 运行环境关键事实；
4. 项目执行简报；
5. 技能、记忆、插件索引。

项目简报预算不足时优先保留：

1. 工作区是否绑定；
2. Git 分支和 HEAD；
3. 项目类型与包管理器；
4. 顶层目录；
5. 关键入口文件。

### 10.3 避免重复

- 包管理器、脚本和常用命令只保留现有项目执行上下文一份。
- Git 事实只注入项目简报，不在运行环境段重复。
- `project_map` 是工具结果，不写回系统提示。
- 同一 Run 内重复调用相同参数时返回缓存结果，不重复膨胀历史。

## 11. 安全与隐私

1. 只使用工作区相对路径；宿主绝对路径不进入提示和工具结果。
2. 复用 `tools.OpenFileToolPath`、`os.Root` 和 `ObserveWorkspaceFS`。
3. 默认不跟随符号链接/Junction；`follow_links=true` 时只跟随解析后仍位于同一已授权工作区内的安全内部链接，外部链接仅标记不索引。
4. 只读附加工作区保持只读；`project_map` 在完全访问下按当前预设开放，但仍只读取主工作区与显式附加根，宿主外部路径拒绝访问。
5. 地图只读取目录项和文件元数据，不读取文件正文。
6. 忽略 `.git`、`.env*`、`*.pem`、`*.key`、凭据文件、`node_modules`、`vendor`、`dist`、`bin`、`target`、`.walle`、构建产物和缓存目录。
7. 不索引未跟踪的疑似密钥、临时探针、PPTX 等二进制杂物。
8. 日志只记录调用次数、耗时、条目数、缓存命中和截断状态，不记录用户文件内容。
9. 错误信息固定中文，不回显宿主路径、SQL 或原始堆栈。
10. 索引失败不得取消 Run、改变工具结果或阻断后续任务。

## 12. 失败与降级

| 场景 | 行为 |
|---|---|
| Git 不可用 | 省略 Git 段，继续返回目录地图 |
| 扫描超时 | 返回已取得的部分地图，标记 `truncated=true` |
| 权限不足 | 跳过该目录并累计失败数，不中止全部扫描 |
| 路径越界或链接逃逸 | 按现有工具拒绝语义返回，不访问目标 |
| token 预算过小 | 优先返回目录骨架，标记截断 |
| 缓存失效检查失败 | 按缓存未命中实时扫描；扫描也失败时返回固定错误，不伪装新鲜度 |
| 工作区未绑定 | 不注入项目简报；工具返回固定说明 |
| 内部异常 | 记录脱敏诊断，返回固定中文错误，不影响 Run |

## 13. 可观测性与效果评估

### 13.1 指标

Phase 3 通过追加迁移建立 `project_context_runs`，与 Run 终态原子提交以下无敏感内容指标：

- `project_map.calls`；
- `project_map.cache_hit` / `cache_miss`；
- `project_map.output_tokens`；
- `dir_list` / `grep` / `file_read` 调用次数；
- 工具调用总数与模型输出轮次；
- 实验组与稳定工作区哈希。

输入 token、端到端耗时和成功率从已有 Run 用量与终态记录关联汇总。不记录具体文件路径、工具参数、文件内容或原始错误。

### 13.2 A/B 评估

选择一组相同任务，对比开启和关闭项目地图时的：

- 总输入 token；
- `dir_list` 调用次数；
- `grep` 调用次数；
- `file_read` 调用次数；
- 工具往返轮次；
- 端到端延迟；
- 任务成功率；
- 错误读取无关目录的次数。

只有当“工具调用和 token 的减少量”大于“地图本身的 token 成本”时，才扩大默认启用范围。

### 13.3 实验配置

- `project.mapExperiment=off`：缺省值，所有普通聊天本地 Run 记为 `default`，不自动分流。
- `project.mapExperiment=auto`：按稳定工作区身份哈希均分为 `treatment` 与 `control`。
- `project.mapExperiment=treatment|control`：强制指定实验组，便于回归验证。
- 实验只控制 `project_map` 工具；Phase 1 常驻简报保持不变。
- `OmitLocalContext=true` 的对比 Run 不注入本地上下文，也不写入实验指标。

## 14. 测试设计

### 14.1 Workspace 领域测试

- Git 仓库、非 Git 仓库、detached HEAD；
- dirty 文件计数，不泄露文件名；
- monorepo 多项目检测；
- 顶层目录和关键入口识别；
- 忽略目录、秘密文件和二进制文件；
- 深度、条目数和 token 预算截断；
- 符号链接和 Junction 逃逸；
- 安全内部链接跟随、外部链接拒绝、循环链接和失效链接；
- `follow_links` 缓存隔离；
- 权限不足、扫描超时和 Git 不可用降级。

### 14.2 工具测试

- 默认参数和边界参数；
- 工作区相对路径；
- 只读附加工作区；
- 完全访问边界（按预设开放、不扩大路径、拒绝宿主外部路径）；
- 计划模式可用且缓存命中不能替代真实目录观察；
- 取消和超时；
- 缓存命中与失效；
- 输出不包含绝对路径、文件正文和秘密标记。

### 14.3 Agent 集成测试

- 工作区未绑定时不注入项目简报；
- 已绑定时注入运行环境和项目简报；
- `AGENTS.md` 优先级高于项目简报；
- 不重复注入包管理器信息；
- `OmitLocalContext` 和对比 Run 不注入本地上下文；
- 内置预设正确暴露 `project_map`；
- 自定义预设不被静默修改。

### 14.4 端到端验收

- 新项目中模型能通过 `project_map` 更快定位入口；
- 相同任务下探索工具调用次数下降；
- 地图过期后能识别 `truncated` 或 `freshness`；
- 写入新文件后缓存正确失效；
- 地图失败不影响任务完成；
- 日志、提示和工具结果中无宿主路径、密钥或原始错误。

## 15. 分阶段实施

### Phase 1：运行环境与项目简报（已实施）

- 统一构建版本、提交号和平台信息来源；
- 扩展 `ProjectDetection`，加入 Git、顶层目录和关键路径事实；
- 合并现有 `FormatProjectContext`，注入常驻项目简报；
- 运行环境简报限制为 150 token，项目简报限制为 800 token，超预算按优先级裁剪并标记；
- 设置项 `project.contextEnhancements` 缺省开启，值 `0` 关闭；
- 不新增工具调用，不实现 `project_map`、后台探索或项目内持久化。

### Phase 2：按需 `project_map`（已实施）

- 在 workspace 包实现有界地图扫描、链接分类、token 预算格式化与进程内缓存；
- 在 builtin 包实现低风险、无副作用工具；
- 仅开放主工作区与显式只读附加根；完全访问按预设开放但不扩大路径；
- 注册内置工具；`creator`、`plan` 显式加入，通配符预设自动获得，`minimal`、`chat` 保持不变；
- 计划模式固定只读集合加入 `project_map`，检测到观察者时绕过缓存并记录真实目录读取；
- 设置项 `project.contextEnhancements` 同时控制常驻简报与显式地图工具，缺省开启，值 `0` 关闭；
- 不实现后台探索、项目内持久化、JSON/Markdown 导出或 A/B 自动化。

### Phase 3：后台探索与效果优化（实现完成，效果待实测）

- 首次打开项目后防抖 5 秒触发；应用空闲时每 30 秒检查一次过期地图；提供手动刷新服务 API；
- 同一工作区同时最多一个探索任务，项目关闭或应用停机取消任务；
- 生成 JSON 与 Markdown 双份结果，默认写应用数据目录；
- 设置项 `project.mapPersistToWorkspace=1` 时额外写 `.walle/context/`，不修改 `docs/` 或 `.gitignore`；
- JSON/Markdown 通过同目录临时文件和原子替换写入，失败保留上一份有效地图；
- 设置项 `project.mapExperiment` 支持 `off / auto / treatment / control`，缺省 `off`；
- 通过 `project_context_runs` 持久化无敏感内容的 Run 级指标，并提供汇总查询；
- 提供 A/B 汇总数据；默认预算和缓存 TTL 待实测后再调整，如仍有大量符号定位成本，再评估轻量符号索引；
- 不提前引入向量库或语义检索。

### Phase 4A：宿主机 CLI 能力探针（已实施）

- 新增独立 `internal/hostprobe`，使用白名单、`exec.LookPath` 和固定版本命令；
- 启动后异步探测核心 CLI，项目打开、工作区绑定和 CLI 指定工作区时补探项目所需工具；
- 可用/降级缓存 5 分钟、不可用缓存 60 秒，手动刷新绕过缓存；
- 运行环境简报注入紧凑核心工具状态，项目简报标注确认不可用或降级的项目工具；
- `shell_exec` 对已知不可用工具在启动前拒绝，未知命令、内建命令和包装脚本保持既有行为；
- ConfigService 提供能力查询与手动刷新 API，并生成 Wails 绑定；
- 不检测编辑器/GUI 程序，不自动安装或启动工具。

## 16. 验收标准

### 16.1 Phase 1/2 验收

1. 运行环境简报不超过 150 token，项目简报不超过 800 token。
2. `project_map` 默认不超过 1200 token，硬上限 4000 token。
3. 地图只包含相对路径和元数据，不包含文件正文、秘密或宿主路径。
4. Git 不可用、扫描超时、权限不足均能降级，不阻断 Run。
5. 缓存键包含工作区身份、路径、显示命名空间、深度、格式版本、Git HEAD 与链接策略。
6. 写入导致目录结构变化后，缓存下次调用失效；普通内容修改不触发目录地图失效。
7. 内置预设只显式暴露 `project_map`，历史自定义预设不被静默修改。
8. 计划模式可安全使用 `project_map`，实时扫描并形成真实只读观察，不产生副作用。
9. `project_map` 在完全访问下按预设开放，宿主外部路径被拒绝。
10. 设置项 `project.contextEnhancements` 缺省开启，值 `0` 同时关闭常驻简报与地图工具。
11. Go build/vet/test、前端 build/test 和平台打包通过。
12. 符号链接/Junction 默认只展示不跟随；可选跟随仅限同一已授权根内、非忽略目录、无循环且链接深度不超过 4 的安全目标，外部、循环和失效链接不索引且不泄露目标路径。

### 16.2 Phase 3 验收（实现已完成，效果待实测）

1. 指标采集与汇总能力已落地，可用来判断地图调用是否减少探索轮次或总 token；实际净收益需积累 A/B 数据后确认。
2. 项目内持久化默认关闭；启用后只写 `.walle/context/`，不自动修改普通 `docs/` 或 `.gitignore`。
3. JSON 与 Markdown 原子替换，失败时保留上一份有效地图。
4. 后台探索取消、超时或失败不影响主 Run，不产生未完成临时文件。
5. 首次打开、空闲检查和手动刷新均可触发探索；同一工作区不并发扫描。
6. A/B 分流按稳定工作区身份哈希产生，对比 Run 不进入实验。

### 16.3 Phase 4A 验收

1. 启动探测异步执行，不阻塞应用装配、窗口或 Run；停机可取消并收尾。
2. 只探测固定白名单和固定版本参数，不通过 Shell，不安装或启动工具。
3. 版本输出有上限，缓存、提示、API 和日志不含宿主路径、完整 PATH 或原始错误。
4. 可用/降级缓存 5 分钟、不可用缓存 60 秒；手动刷新绕过缓存。
5. 项目打开、工作区绑定和 CLI 显式工作区会补探对应项目工具。
6. 运行环境简报仍不超过 150 token，项目简报仍不超过 800 token。
7. 项目所需 CLI 确认不可用或降级时，项目简报给出固定提示。
8. `shell_exec` 对已知不可用工具在进程启动前拒绝；未知命令、内建命令和包装脚本不被误拒绝。
9. ConfigService 能力 API 与 Wails 绑定生成物一致，内部生命周期方法不暴露给前端。
10. Go build/vet/test、前端 build/test 和平台打包通过。

## 17. 风险与权衡

| 风险 | 说明 | 缓解 |
|---|---|---|
| 提示膨胀 | 常驻内容过多会挤占历史窗口 | 严格预算、合并章节、按需地图 |
| 地图过期 | 文件结构变化后模型误判 | 显示新鲜度、缓存失效、修改前读真实文件 |
| 过度依赖 | 模型只看地图不读代码 | 提示中明确地图仅用于定位 |
| 隐私泄露 | 索引秘密或宿主路径 | 忽略规则、相对路径、正文不读取 |
| 性能抖动 | 大仓库扫描阻塞工具调用 | 深度/条目限制、超时、缓存 |
| Git 不可用 | 部分环境没有 Git | 静默省略 Git 段 |
| 工具探测抖动 | 版本命令启动慢或输出异常 | 固定参数、超时、输出上限、并发限制与降级状态 |
| 误判工具可用 | 项目声明与宿主能力不一致 | 绑定项目时补探，Shell 执行前快速复核 |
| 无净收益 | 地图成本高于节省 | A/B 指标达标后再扩大启用 |

## 18. 已确认决策

1. GUI 与 CLI 统一通过 `-ldflags` 注入版本、提交号和构建时间；开发构建回退到 `debug.ReadBuildInfo`，缺少字段时省略。
2. 预算采用运行环境 150 token、项目简报 800 token、`project_map` 默认 1200 token、最大 4000 token，统一使用 `provider.EstimateTextTokens` 保守估算。
3. dirty 默认只显示数量；超过输出上限时显示 `N+`，不列文件名。
4. Phase 2 实施时，`creator`、`plan` 显式加入 `project_map`；通配符预设自动获得；`minimal`、`chat` 保持不变。
5. 首期使用设置项 `project.contextEnhancements` 控制，缺省开启，不做完整 UI。
6. 符号索引不在首期实现，Phase 3 根据实测数据再决定。
7. Phase 1 的 `project_map` 完全不实现；完全访问按预设开放、计划模式实时扫描和缓存失效在 Phase 2 开始前按工程契约 §5.10 复核。
8. Phase 2 的 `project_map` 只开放主工作区与显式只读附加根；完全访问不得扩大路径或隐藏预设已开放的工具，宿主外部路径继续拒绝。
9. 计划模式检测到 `WorkspaceObserver` 时绕过进程内缓存，必须通过 `ObserveWorkspaceFS` 记录真实目录读取；缓存命中不能替代基线观察。
10. `project.contextEnhancements` 同时控制常驻运行环境/项目简报和显式 `project_map` 工具，缺省开启，值 `0` 关闭；读取设置失败按开启降级。
11. 符号链接/Junction 默认只展示不跟随；可选跟随仅限同一已授权根内、非忽略目录、无循环且链接深度不超过 4 的安全目标，外部、循环和失效链接不索引且不泄露目标路径。
12. 项目地图默认持久化到应用数据目录；`project.mapPersistToWorkspace=1` 时才额外写入 `.walle/context/`，禁止自动修改 `docs/` 或 `.gitignore`。
13. 后台探索防抖 5 秒，同一工作区串行，沿用 2 秒扫描上限；项目关闭和应用停机取消任务。
14. `project.mapExperiment` 缺省 `off`，支持 `auto / treatment / control`；实验只控制 `project_map`，不改变常驻简报。
15. Run 级效果指标通过 `project_context_runs` 与终态原子提交，不保存路径、参数、内容或原始错误。
16. Phase 4A 使用独立 `internal/hostprobe`，只探测 CLI；编辑器/GUI 程序检测延后。
17. 启动时异步探测核心 CLI，打开项目、绑定工作区和 CLI 指定工作区时补探项目所需工具。
18. 探针使用固定白名单、`exec.LookPath`、固定版本参数、1.5 秒超时、4096 字节输出上限和最多 4 并发；可用/降级缓存 5 分钟，不可用缓存 60 秒。
19. `shell_exec` 只对白名单内已知命令做执行前检查，只拒绝确认不可用的工具；未知命令、内建命令和包装脚本保持既有行为。
20. 宿主机能力通过 ConfigService API 提供，常驻提示只保留紧凑状态和项目缺口，不注入完整版本清单或宿主路径。

## 19. 预计改动文件

- `internal/app/app.go`：注入运行信息、注册 `project_map` 并接入设置开关。
- `internal/app/build_info.go` 或现有构建信息文件：统一版本来源。
- `internal/agent/engine.go`：组装运行环境和项目简报。
- `internal/agent/project_context.go`：接入 Git 与关键路径事实。
- `internal/workspace/project_profile.go`：扩展项目画像。
- `internal/workspace/project_map.go`：地图扫描、链接分类、预算与格式化。
- `internal/workspace/project_map_cache.go`：进程内缓存、目录指纹与失效。
- `internal/tools/builtin/project_map.go`：工具实现。
- `internal/workspace/project_map_explorer.go`：后台探索、取消、串行与持久化编排。
- `internal/workspace/project_map_document.go`：项目地图 JSON/Markdown、新鲜度与实验分组。
- `internal/storage/project_context_repo.go`、`internal/storage/migrations/0053_project_context_metrics.sql`：Run 级效果指标与汇总。
- `internal/agent/run_metrics.go`、`internal/agent/run_stream.go`、`internal/tools/guard.go`：无敏感内容的工具与模型轮次计数。
- `internal/services/project_service.go`：后台生命周期、手动刷新、状态与指标 API。
- `internal/tools/workspace_observer.go`：支持有界目录读取并保留计划观察。
- `internal/plan/plan.go`：计划模式固定只读集合。
- `internal/agent/presets/*.json`：按需显式加入工具。
- 对应单元、集成、端到端测试。
- `docs/project-toolchain-design.md`：增加关联设计链接。
- `internal/hostprobe/`：宿主机 CLI 白名单、版本探测、状态缓存、异步生命周期与执行前检查。
- `internal/app/app.go`：装配探针并接入 GUI/CLI 启动、工作区补探和停机。
- `internal/services/config_service.go`：宿主机能力查询与手动刷新 API。
- `internal/services/project_service.go`：项目打开和工作区绑定时补探。
- `internal/agent/runtime_context.go`、`internal/agent/project_context.go`：注入紧凑工具摘要与项目能力缺口。
- `internal/workspace/project_brief.go`、`internal/workspace/shell_command.go`：项目所需工具映射与 Shell 已知命令前置校验。
- `internal/tools/builtin/shell_exec.go`：接入宿主机执行前检查。
- 对应单元、集成和端到端测试，以及重新生成的 Wails 绑定。
