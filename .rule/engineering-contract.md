# walle 工程契约（Engineering Contract）

> 本契约是 walle 的可执行工程规则。规则等级见项目宪章 §3.1。
> 冲突时优先级：禁止（MUST NOT）> 强制（MUST）> 推荐（SHOULD）> 现状（AS-IS）。

## 1. 依赖与版本治理契约

### 1.1 依赖管理（MUST）

- Go 依赖版本由 `go.mod` 统一管理，禁止在业务代码中 `replace` 或散落锁定版本。
- 前端依赖由 `frontend/package.json` + lock 文件统一管理，禁止通过 CDN 引入运行时依赖。
- 前端包管理器由 `frontend/package.json` 的 `packageManager` 与锁文件共同声明；本仓库固定使用 pnpm，禁止混用 npm/yarn 锁文件。
- 新增依赖前必须确认：框架（Wails / Eino / eino-ext）或内部包未提供同等能力（宪章 §4.2）。

### 1.2 网络与代理（SHOULD）

- 开发机在中国大陆时，Go 模块拉取使用 `GOPROXY=https://goproxy.cn,direct`；该配置不入库（属环境变量）。

### 1.3 项目工具链识别（MUST）

- Agent 必须使用工作区检测到的项目标记、`packageManager` 与锁文件决定执行目录和包管理器，禁止仅凭习惯默认 npm。
- `shell_exec` 必须支持工作区相对 `cwd`；子项目命令应使用检测到的目录，不得通过未校验的隐式切换绕过范围检查。
- 命令与已检测包管理器冲突时，必须在进程启动前拒绝并给出可执行的纠正建议；未知项目不得猜测包管理器。
- 会话级完全访问仍按 §10.2 保留宿主目录能力，但工作区内已识别的项目工具链冲突仍须校验。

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

- 错误包装用 `fmt.Errorf("...: %w", err)`，保留链；禁止丢弃 error 或仅返回字符串。跨层传递取消、超时或领域分类时不得用 `%v` 截断错误链。
- 可判定的错误用哨兵变量（`errors.New` / `storage.ErrNotFound`），调用方用 `errors.Is` 判断。
- 业务分类链与诊断根因链必须分离。禁止用 `Unwrap() []error`、双 `%w` 或 `errors.Join` 把不同层级的失败（如操作证据持久化失败与其底层超时、工具批次包装与多个子错误、进度冲突与其底层 `ErrNotFound`）合并成多哨兵链，供上层按 `switch` 顺序猜根因。分类包装类型的 `Unwrap()` 至多返回单一分类父节点（或不实现 `Unwrap` 而以 `Is(target)` 精确匹配本层哨兵），使上层 `errors.Is`/`errors.As` 只命中本层业务分类，不会穿透命中内层 `context.DeadlineExceeded`、`context.Canceled` 或底层哨兵；底层原始 `cause` 通过 `DiagnosticCause() error` 暴露给诊断遍历器，日志错误链、根因文本、`sqlite_code` 与诊断 `errors.As` 必须同时遍历 `Unwrap` 与 `DiagnosticCause()` 两条通道，保证 §4.3 根因可定位性不丢失。
- 错误分类归产生该语义的层负责：领域准入、展示降级、本地工具超时等不得由外层批处理或通用 `recover`/包装器改判为 `operation_evidence`、`tool_batch_failed`、`provider_timeout` 或 `user_cancelled`。
- 禁止 `panic` 出现在请求路径；启动期致命错误才允许 `log.Fatalf`。

### 4.2 用户可见错误（MUST）

- 推给前端的错误必须带 `code` 与人类可读 `message`（见 `events.ErrorPayload`）。
- 上游模型错误必须分类（401/402/429）后转述，禁止裸抛英文堆栈。
- 前端错误展示区分用户主动操作与后台自动刷新：用户主动点击触发的失败可以提示，但必须经统一清洗（如 `cleanUserFacingError`）只保留简短中文业务说明，SQL/SQLite 驱动错误、英文堆栈或网络串、`x509`/`dial tcp` 等一律回退固定中文兜底句，不得把 `cause.message` 原样塞进全局 `error` 横幅或任务/计划卡正文；后台自动刷新/自动重读（会话列表、消息重拉、计划加载、标题刷新、Run 收尾回查等）失败一律静默降级留待下次重试，不写全局 `store.error`/`planStore.error` 常驻错误横幅。同一失败在消息区的说明与决策卡正文同源，只呈现一份。
- Run 终态必须持久化机器可读的 `failureCode`，至少区分鉴权、额度、限流、超时、网络、服务端、参数、模型不存在、工具失败、预算与中断；前端不得通过解析英文错误字符串推断恢复动作。TLS/证书校验失败必须独立分类为 `provider_tls`（且 TLS/证书关键词优先于 `timeout`/`connection`/`network`，不得洗成可自动重试的超时或网络错误，恢复投影提供 `open_settings` 检查模型配置）；HTTP 数值状态码匹配必须带非数字边界（不得用裸 `"400"`/`"401"` 子串误命中端口 `4001` 或 ID `4012`）；模型路由本地校验拒绝必须记为 `model_route_changed` 并注明本次请求未发出；计划模式只读拦截外部脚本记为 `plan_read_only`，会话历史/任务上下文恢复失败（`history_error`、`task_context`，领域哨兵优先）记为 `context_load_failed`，Run 准备/启动前失败（含附件投递前准备失败与 Plan 实施未启动收尾）记为 `run_prepare_failed`；持久化/终态写入失败（`persistence_error` 等）必须归 `terminal_persistence`，不得塞进 `internal`。后端写入 Run notice、`ErrorPayload`、重试条目与 `ClassifyError` 面向用户 `Message` 的文案，必须与前端按 `failureCode`/`reasonCode` 映射的标准中文说明保持同一口径（简洁中文、带句号、不含 `Provider`/`API Key`/SQL/堆栈/英文原始错误），同一失败不得在不同位置漂移成两套互相矛盾的解释。
- `runs.failure_code`（失败分类）、`runs.failure_phase`（固定失败阶段标识，如 `adk.event`、`model.stream.recv`、`task.resume`）与 `runs.stop_reason` 必须分别填写各自语义，不得把失败分类码或进度哨兵名塞进 `failure_phase`，也不得把阶段名或内部包装名写进 `failure_code`。`ErrorPayload.code` 与诊断日志 `code` 对同一失败必须与落库的 `failure_code` 使用同一分类值，禁止同一失败在事件、日志、数据库出现三种不同码。

### 4.3 应用日志与故障诊断（MUST）

适用于新增和迁移中的应用日志，现有模块按[日志集成设计](../docs/logging-design.md)分批迁移。

- 应用层按实例装配 Zap，子模块通过依赖或既有执行上下文取得 Logger。事件名使用固定的 `模块.动作`，变量使用具名字段。禁止将旧日志字符串或进程 stderr 整体转存到文件。CLI 的标准输出只保留命令结果。
- 已进入执行的日志使用实际 `run_id` 关联。Run 内请求重试、安全重入和分段沿用原归属；手动继续作为新 Run 保留来源关联。由引擎在最终收尾结果确定后记录一次终态或收尾失败，区分业务分类与代码观察点。预期取消不记 ERROR，未预期错误只在一处采集裁剪后的调用栈。
- 单机应用日志必须保留可定位的根因：记录经敏感信息清理后的底层错误文本和错误链，不得只记录最外层错误类型。同步保留 `observed_at`、`cause_kind`、受控业务 ID、HTTP/SQLite 数值码及任务修订号等安全诊断字段；组件日志与 Run 终态日志通过 `run_id`、存在的 `call_hash` 或 `operation_id` 关联。
- 所有级别和输出目标均按 §10 限制字段。应用日志允许记录脱敏后的错误文本；禁止记录任意对象、用户内容、模型输入输出、原始工具参数与结果、凭据、地址及宿主路径。错误文本中的密钥、URL、命令、参数、工具输出、用户内容或宿主路径必须脱敏、截断或替换为固定类别；无法安全清理时只记录错误类型、可判定原因与安全数值。应用日志中的错误文本不得进入前端事件。诊断轨迹与日志分离：轨迹默认在本地保存可回放的工具参数、结果、退出码、耗时与 stderr，并按 §5.8 仅对明确凭据脱敏；不得写入应用日志或上传。完全访问的终态日志同样记录脱敏根因文本、错误链、`observed_at`、`cause_kind`、未完成批次数量与受控内置工具名、受控调用栈，并保留 HTTP/SQLite 数值码；仍不记录组件明细、原始工具参数与结果、用户内容或未脱敏宿主信息。
- 仅持锁实例写入数据目录内的日志，归档和文件关闭先于数据目录解锁。日志异常不得改变业务执行、计费或恢复结果。应用日志不得成为业务状态、权限或重试资格的数据源。
- 新增故障路径须验证底层根因可定位、错误链、诊断归属、事件级别和敏感信息隔离。修改文件输出时覆盖轮转、关闭与不可写降级。

## 5. 存储契约

### 5.1 迁移（MUST）

- schema 变更只允许新增迁移文件 `internal/storage/migrations/{NNNN}_{desc}.sql`，禁止修改已应用迁移。
- 迁移在事务内执行；版本号记录于 `schema_migrations`。

### 5.2 数据访问（MUST）

- SQL 一律参数化，禁止字符串拼接（`storage` 外禁止出现裸 SQL）。
- 写操作多步必须包事务；查询经 repo 方法，Service/Engine 不直接持有 `*sql.DB`。

### 5.3 数据目录执行权（MUST）

- `WALLE_DATA_DIR` 解析并规范化后，必须先取得操作系统级独占执行锁，才能打开 SQLite、执行迁移或启动恢复。
- 同一规范化数据目录只允许一个执行进程；路径别名、符号链接和平台大小写等价路径必须竞争同一把锁。锁句柄由应用生命周期显式持有，且不可被子进程继承。
- 数据目录占用、目录不可访问和锁操作失败必须使用可判定错误区分；错误信息必须包含实际数据目录。
- 只有持锁进程可以恢复 Run、消息、会话任务、Plan、Task、Goal 等遗留状态；初始化失败时先关闭已建立的组件与数据库，再释放锁。
- 数据目录锁只保护该数据目录的执行与写入，不替代项目工作区隔离。需要并行运行时应显式使用不同数据目录。

### 5.4 项目与会话工作区（MUST）

- 项目持久化稳定 ID、显示名、规范化目录、平台等价 `path_key` 与关闭状态；会话保存可空项目归属及 `unbound / bound / legacy` 目录模式。
- 新建普通会话必须为 `unbound`；项目内创建或用户显式选定时转为 `bound`。旧库空路径会话迁移为 `legacy`，旧库显式路径迁移为 `bound`。
- 新建对话按作用域（同一项目或独立对话区）复用空对话：该作用域已有未归档、非对比影子且没有消息、目标、会话任务、Run 与计划记录的空对话时直接复用，并按本次请求刷新模型与预设、刷新更新时间；没有空对话时才创建。全局新建按当前激活对话所属的打开项目确定作用域（项目已关闭或独立对话时落在独立对话区），项目内新建固定该项目，「对话」分区入口固定独立对话区。复用查找与创建必须在同一事务内完成，并发新建不得产生多条空对话。
- 项目目录必须存在、为目录且可访问；规范化后按 `path_key` 唯一。Windows 的大小写、盘符、分隔符和路径别名必须归一到同一 key，并发打开同一目录返回同一项目。
- 会话目录绑定后固定；目录失效、被替换或不可访问时返回错误，禁止回退到应用默认根。项目关闭只改变入口可见性，不删除项目或会话历史。
- 项目 CRUD、路径规范化、去重和有效根解析放入 `workspace` 领域包；Service 只做参数校验、事务编排与 DTO 转换。
- 会话可显式登记真实目录为只读附加工作区，保存稳定 ID、规范路径、平台等价 key、目录身份和状态；主工作区绑定语义不变。附加根失效或被替换时拒绝访问并禁止回退，只有用户显式操作可以添加或撤销。

### 5.5 计划、Run 与结果证据（MUST）

- `plans`、`plan_versions`、`runs` 及结果证据只能通过追加迁移建立。`PlanID` 串联同一件计划工作的不可变版本；每个会话最多一条未结束计划链，每个计划版本最多绑定一个实施 Run。
- 普通 Run 与计划实施 Run 必须共用准备事务和执行入口。普通 Run 在单一事务中建立 Run、用户消息、正文与助手占位；计划实施先由确认事务预留 Run ID，再由工作者在认领事务中建立初始消息。认领成功前不得发出模型或工具调用。
- 计划状态机、版本准入、基线复核和权限快照校验放入 `plan` 领域包；Service 只做参数校验、事务编排与 DTO 转换，禁止在 Service 中实现状态转换。
- 计划生成、细化与中断后重新规划只允许 `file_read`、`dir_list`、`grep` 等可核实只读能力。写文件、Shell、后台任务、工作项、持久产物、PTC、脚本插件、MCP 与网络抓取在该执行链中禁用；无法证明只读的 Hook 必须在启动子进程前阻断。
- 计划版本必须保存不可变正文、结构化步骤与验证项、相关工作区基线，以及非秘密的模型、端点、预设、工具身份版本、审批档位和有效目录快照。基线覆盖 Git 分支/HEAD、暂存区、工作树与未跟踪状态；非 Git 目录覆盖相关路径的存在性和内容指纹。
- 确认时和实际启动前必须复核会话归属、有效目录、基线、实施配置与当前授权。基线或配置变化时拒绝旧版实施；扩大目录、模型或工具权限必须生成新版本并重新确认。
- 实施固定使用已确认的模型与端点，工具权限取确认快照与当前策略的交集。停用、移除、同名换版、风险收紧或目录失效必须阻止后续调用；已开始的副作用按实际结果记录。
- 执行验证、相关文件和产物版本必须按 Run 持久化，并保留实际生产者、时间、结果状态和版本引用。验证失败、未执行、取消与结果未知必须可区分；诊断轨迹缺失或过期不得影响业务结果查询。
- 重启恢复保留待确认版本，并将遗留的生成/细化、待启动和实施中记录转为可判定中断状态。保留原 Run、快照与已有证据；再次实施必须基于新版本重新确认。

### 5.6 右侧工作区与来源审阅（MUST）

- 文件、搜索、Git 变更、逐文件 diff、产物和执行详情查询必须携带会话 ID，并通过 `workspace.Resolver` 取得同一有效根。未绑定或目录失效时返回明确错误，禁止回退。
- 右侧文件预览、文件名搜索及普通聊天只读工具可以按 `conversationId + rootId` 使用显式只读附加工作区，并复用同一 Resolver 与目录身份复核；Git、历史快照、实时差异、写入和撤销仍只使用主工作区。
- Git 读取只能使用固定只读参数，关闭外部 diff 与 textconv，并限量读取输出。会话根位于仓库子目录时，变更列表和 diff 必须过滤到该根范围内。
- 当前 Git 差异必须标明为实时工作区内容；历史 Run 打开的文件或差异不得伪装成原 Run 快照。独立 Worktree 继续使用已审阅提交快照。
- 工作区界面状态按 `conversationId + 有效根标识` 隔离。请求必须携带归属、标签和代次；切换会话、根变化、关闭标签或同标签新请求使旧回包失效。
- Run、产物版本和执行详情读取必须校验直接归属或明确的父子来源关系。跨会话传入 ID 只能定位，不能取得读取或修改权限。

### 5.7 会话任务、单 Run 推进与失败归属（MUST）

本节为 [M7 会话任务与续作](../docs/m7-work-items.md) 实施时的强制契约。现有 Run 级清单按本节的历史兼容规则处理。

- 会话任务使用独立稳定标识，绑定会话、实际工作区身份及可证明的业务来源。工作项按任务归属，跨 Run 读写须校验当前认领 Run 具备同一任务的执行身份。Run 保留独立执行状态、用量、授权回执与结果证据，历史清单按当时的修订查询。一次桌面用户指令对应一个 Run；自动推进是同一 Run 内的新段，不创建新 Run、新用户消息或自动请求记录。用户手动继续或补充指令产生新 Run，其来源 Run 关联与父子 Run 关联必须独立，禁止引入额外的续作链生命周期。
- `workitem` 负责会话任务和工作项的状态规则。任务状态、Run 终态、机器可读停因、工作项状态与操作结果须分别建模。用户停止单次 Run 时保留任务及进度。只在适用完成条件与验收成立时提交任务完成。结果未知与执行失败须能区分。
- 普通会话任务必须通过显式完成证据提交完成；禁止仅凭 Run 成功或非空最终文本推定任务完成。完成证据提交后仍须在 Run 终态事务中重新核对工作项、操作结果与适用验收条件。
- 完成证据只认可真实交付路径。工作区根下由应用保留的临时路径命名空间（至少包括 `.walle/`、`.walle-*.patch`、`.walle-write-*.tmp`、`.walle-undo-*`）仅用于 staging、撤销或恢复，必须由服务端统一规范化识别，禁止由模型参数声明或按扩展名、文件内容猜测。成功写入保留操作审计，但不得进入 `LatestTaskWrites`、完成候选、交付指纹核验、Run 变更卡片或撤销入口；`TaskComplete` 后清理这些临时路径不得单独使候选失效。该排除不得放宽真实交付物缺失、哈希漂移、写冲突或未决操作的完成校验。
- `TaskComplete` 成功记录完成候选是当前 Run 的副作用封口点。写入候选前必须确认同一 Run 无在途副作用；存在在途副作用时不得写入候选，并返回固定说明要求等待结果收尾后重新提交。候选提交后，当前 Run 不得再执行会改变工作区或外部状态的新工具调用（含文件写入、文档渲染、Shell、Hook、插件、子代理及其它副作用）；只读核对和同一完成请求的幂等处理可以继续。守卫必须在任何新副作用实际发生前拒绝，并要求模型先完成清理与验证再提交候选，或显式开启新 Run 重新认领、采集并复核证据。封口不得自动重放或代偿执行任何工具，也不得改变外部进程对真实交付物的既有漂移校验。
- 普通任务不设总时长或总 Run 次数预算。旧 `max_turns`、`max_duration_ms` 字段仅保留历史兼容，不得决定普通任务能否继续；普通聊天自动推进只受单次调用超时、Run 内迭代安全上限、无进展检测、同键无进展熔断和用户停止约束（安全、授权与工作区边界约束仍按各专项条款执行）。`MaxIterations` 退出普通预设，收敛为引擎内部安全上限；预设只负责模型行为、提示词、工具集合和审批策略，旧自定义值保留列但废弃并在导入时忽略。Goal、计划等独立入口的显式限制不受影响。
- 模型提前给出阶段回答但任务仍有可执行待办时，只有在会话、任务、目录、执行策略、当前修订和取消状态有效，且本段产生可核实进展、无阻塞时，才可在同一 Run 内串行推进下一段。段结束不得提交 Run 终态、封闭进度、释放前台占用或发布终态通知；只有真正完成、用户停止、不可恢复错误或安全额度耗尽时才提交一次终态。整个 Run 共用 Run ID、助手消息、取消信号、进度对象、事件顺序和工具上下文。段、模型输出、批次与工具调用使用稳定内部身份，供应商调用 ID 的重用不得串接结果、审批、进度或完成请求。
- 请求重试与段级安全重入必须分开。同一端点的每次逻辑生成至多请求 10 次（含首次，即最多重试 9 次）；仅本段首次生成在整段无任何输出、工具分片、审批或执行效果时，遇可重试超时、网络故障或可重试 5xx，才可最多再重入 3 次，等待 2、4、8 秒并加入抖动。429 只在原端点请求级重试并遵守 `Retry-After`，不得转移端点或从段首重入；401、402、参数、模型和配置错误不得重试或转移。已有部分输出、流读取中断或效果不明时不得自动重放整段。重试、等待和每次真实派发须重新校验取消、授权、工作区与端点，并保留真实端点、错误链和独立计量归属。
- 已知失败操作必须支持明确重试、接受失败或被后续步骤替代。动作执行者由领域层计算的允许动作决定：普通已知失败交回模型处理；严格证据满足时由系统自动替代；模型仅可接受可证明未执行且不在写冲突范围内的 `file_write` 写前拒绝。除写冲突和显式高风险未知结果外，不得要求用户对失败本身作出裁决，也不得让用户判断技术性的替代关系。任务查询须返回进度、最近尝试、检查点摘要和领域层计算的允许动作，前端统一消费该恢复投影，不得各自推导推进资格。
- 操作结算统一区分自动同路径替代、显式同路径替代、显式跨路径纠正和接受失败。普通非冲突自动替代、同路径替代与跨路径纠正必须核对同一任务、非空工作项、已验证主根、非空规范化路径或规范化 Shell 操作键、尝试时归属、结果修订和决策类型；**写冲突的同路径自动替代属于目标文件内容级重放结算，不以 `work_item_id` 非空或相等为前提**，允许被同任务、同规范化目标路径、同非空且相等 `scope`、同已验证主根与工作区身份下、拒绝之后首个满足条件且回执哈希与结果修订一致的 `file_write` 成功替代，其中成功回执必须是经 `key_version=2` 唯一局部替换的真实成功（原因码 `same_path_rebase`）或当前文件 SHA-256 与目标写入完全一致的可信 no-op 成功（原因码 `content_already_present`，不执行实际覆盖），全量覆盖、追加、过期回执与 `conflict_version` 为 `unverified` 的行不得据此自动结算。禁止以「双方 `work_item_id` 均为空」做空值相等匹配来自动配对普通失败或跨行推定工作项归属（写冲突同路径局部重放依据规范化目标路径与局部替换回执证明目标一致，不属于以工作项空值推定归属），也不得用行号替代结果顺序；但允许调用方按唯一 `operation_id` 显式接受某一条 `work_item_id` 为空的非冲突 `file_write` 写前拒绝（仍须核对该行属于同一任务、`failed`、`not_started`、非写冲突、`Scope` 与目标路径非空且无后续 `retry_of` 子行）。自动替代只接受拒绝之后首个合格成功，`CommittedRevision` 必须停在成功回执修订；Shell 仅自动结算同任务、同工作项、同范围、同规范化操作键的后续首个成功。目标路径规范化（含 `target_path` 登记与 `sameRebaseTarget` 比较）在所有平台先将 `\` 归一为 `/` 再 `Clean`（不得只依赖在 macOS/Linux 为空操作的 `filepath.ToSlash` 处理反斜杠）；大小写折叠仅限 Windows，macOS/Linux 必须保留大小写，禁止全平台转小写把不同文件误判为同一目标。结算时已过期的证据不得使用，结算后才过期的历史关系保留但不得推定当前交付仍有效。
- 工具调用结果、实际效果确定性与人工决策要求分别建模。普通工具的 `unknown`（含非 `PostExecutionReviewRequired` 的 `file_write` 结果未完全确认）仅作为审计和恢复事实，不自动使 Run、任务或工作项进入待核验，也不以 `ErrOperationOutcome` 停止 Run；工具层必须把未确认事实及「先读取/核对现场实际状态再决定是否重试、禁止盲目重放」的明确提示连同已知输出作为工具结果返回模型。Shell 超时、非零退出、启动失败、`file_write` 可证明未执行的写前拒绝（含非写冲突路径/链接/类型拒绝），以及普通工具（含 `Effect` 未指定的插件、MCP、工作树、工具管理等工具）的可判定业务错误与本地工具自身超时/网络失败，必须作为非致命工具结果返回模型，由模型调整后续动作；不得以 `tool_batch_failed`、`tool_failed`、`internal` 或 `provider_timeout` 因此停止整个 Run。`provider_timeout` 仅限模型请求派发与模型流读取超时；本地工具超时、本地数据库/存储超时不得映射为 `provider_timeout`。`user_cancelled` 仅限外层 Run 上下文的取消（用户停止、权限撤回、应用停机或明确的 Run 级取消）；子工具内部子上下文取消、子代理内部取消或展示层错误不得把外层 Run 洗成 `user_cancelled`。只有 `context.Canceled`/`context.DeadlineExceeded` 对应外层 Run 上下文已结束（`ctx.Err() != nil`）时，工具守卫才按取消边界上抛；子上下文单独取消/超时按非致命工具结果交模型。用户取消、权限撤回和应用停机仍按取消边界收尾。
- 只有工具注册元数据显式声明 `PostExecutionReviewRequired` 的高风险、不可逆操作，才允许在结果未知时进入任务级人工核验。守卫必须在执行前把策略快照持久化为 `review_required`；模型参数、工具输出和前端请求不能声明、修改或绕过该策略。核实已生效、核实未生效、授权单次重试和无需重做必须保存为独立决策；无需重做只解除重做阻塞，不声称成功、不自动完成任务，也不得作为今后启动操作的许可。
- 不打断不等于不展示。失败、未执行和未知结果仍须在操作记录与工具批次中可区分、可展开；详情与诊断查询遵循 §5.6、§5.8 与 §10.1 的归属和脱敏要求。除显式高风险未知结果外，已知失败不得生成要求用户裁决的执行后决策卡片；非专项裁决的核对类恢复投影（如 `inspect_failure`、`continue_work`）的允许动作只能从查看执行（`view_run`）、普通继续（`continue`，仅限普通可续作核对，熔断时禁止）、补充信息（`supplement`）和结束（`end`）中按领域投影组合提供；写冲突或高风险未知的逐项核对（`review`）、工作区复核（`recheck`）、终态同步重试（`retry_sync`）及绑定目录、打开设置、查看计划或 Goal 等专项入口动作按各自条款提供，不受该四动作集合限制。写冲突只阻塞受影响目标，不得停止整个 Run；模型可读取当前版本后进行安全的局部重放，未自动解决的冲突在终态统一投影为核对入口，不逐个要求用户中断裁决。同一 Run 内 `file_write` 写入后文件被外部进程（如格式化器、构建插件）修改导致写入基线漂移时，后续在工具内基于当前磁盘文本完成唯一 `oldText` 匹配的局部替换应在写前版本复核通过后直接执行，并将该路径后续差异按 rebase 排除出本 Run 净 diff 归因，不得仅因基线哈希漂移登记为写冲突失败；仅全量覆盖、追加及无法证明当前文本匹配的安全局部写入可判写冲突。写冲突的模型侧局部重放准入与自动结算均不得要求存在 `in_progress` 工作项，也不得向模型返回要求 `oldText` 局部重放却在准入层因无工作项拒绝它的矛盾指引。
- 外部漂移后的交付指纹核验：声明完成与终态复核均按同一任务逐路径核验最新成功文件写入对应的当前磁盘内容。当当前磁盘指纹与写入回执 `SHA256` 不一致（含 `evidence_stale` 或非过期回执）时，仅当本 Run 的 `file_read` 在该路径最后一次真实写入完成之后观察到了与当前磁盘一致的指纹（按路径写入序号证明写后顺序）才接受当前版本作为交付证明，并在服务端交付证明中记录不可由模型参数指定的读取核验来源；非过期回执直接匹配回执 `SHA256` 时无需额外标记。写入回执原 `SHA256` 保留审计不回写。模型未在写后读取、读取后该路径再次发生成功写入、或终态复核时磁盘已偏离声明指纹的，均必须拒绝确认完成。
- 同键无进展熔断的当前窗口与计数：同一操作键在未推进的情况下累计三次失败，必须停止自动推进并投影为查看执行（`view_run`）的恢复情境，不得把同一失败无限自动续作。当前熔断统计窗口取同一事务内任务的当前最新 Run 身份（`conversation_tasks.latest_run_id`，政策内部字段 `CurrentRunID`），按持久任务修订顺序（`task_revision`）统计该 Run 内同一规范化 `operation_key` 跨操作行、跨段的已提交 `failed` 结果，忽略重复回包、待处理和普通 `unknown`；非当前 Run 的失败既不增加也不打断当前键计数，也不因旧 Run 熔断单独阻止新 Run 推进或完成，但原始失败回执与尝试记录必须保留审计。同一键在相邻两次可核实进展或同键有效结算之间累计失败次数，不要求三次失败尝试紧挨（其他键的失败不清零也不打断该键计数）；禁止按调用方任意传入的 `runID` 另选统计窗口，也不得在 `CurrentRunID` 为空时退化为全任务历史统计（纯函数对空 `CurrentRunID` 必须返回不熔断作为防御）。
- 同键熔断的进展复位、事件归属与分类：熔断事件统一按持久任务修订号升序归并（结果与结算决议取 `resolution.task_revision`，清单项取对应任务修订号，同修订按确定顺序稳定排序）。在该失败之后发生的可核实任务进展——任务首次出现非删除清单项（首次建立状态锁存，曾建立后即使全部删除再新建也不重复算作首次）、工作项实际状态由非 `in_progress` 首次/重新进入 `in_progress`（排除 `completed` 回退）或转入 `completed`、已登记操作产生新的 `succeeded` 或 `verified_applied` 结果——结束此前全部键的未进展失败计数；仅改同状态文案、仅变 `needs_review`、删除清单项或状态回退（含 `completed → in_progress` 回退）不算进展。同键有效接受失败、有效替代或有效纠正按被拒操作（`resolution.operation_id`）所属操作键单独清零该被拒键计数，不清零其他无关键；自动替代共享替代 AttemptID 时不得因此丢弃或合并多条不同被拒操作的结算记录。失败计数与写前拒绝分类取 `attempt.run_id`、`attempt.not_started`、`attempt.conflict_version` 快照，不得取被复用操作行的当前 `run_id` 或当前结果字段。当前熔断细分为 `write_rejected_repeated`（所有达到阈值的触发键之失败全部为无写冲突的 `file_write` 写前拒绝）或 `operation_failed_repeated`（任一达到阈值的触发键包含非写前拒绝失败；多键同时命中两类时优先 `operation_failed_repeated`）。政策决策字段在 `CircuitBreaker != ""` 时必须满足 `Settled=false`、`DispatchBlocked=true`、`Blocker` 非空、`AllowSupplement=true`、`RecoveryKind="inspect_failure"`、`ReasonCode=string(CircuitBreaker)`。硬阻塞（未收尾 `pending`、`review_required` 的 `unknown`、未完成后续决策的 `review_required` 且 `verified_not_applied`）优先于熔断判定，命中硬阻塞时 `CircuitBreaker` 必须为空且 `AllowSupplement=false`。
- 当前熔断的阻塞、恢复投影与续作准入：未解除的当前熔断必须阻止普通会话任务（`chat`/`legacy`）的自动段推进与终态自动完成，并阻止经 `TaskComplete` / `RecordCompletion` 提交完成证据。既有阻塞语义不得因叠加熔断而改变：写冲突完成阻塞、未消费 `retry_authorized`（保持 `Blocker` 非空、`DispatchBlocked=false`，不单独阻断段推进）、高风险未知与证据校验仍各自独立生效。恢复投影（`ProjectRecoveryWithReview`）在终态同步重试、活动态、已完成/已结束、Goal/计划专属入口、待核验（含 `scope_changed` 工作区复核与高风险未知）、工作区或配置专项入口、写冲突逐项核对（`review_operations`）等更高优先级分支之后落到熔断分支时，投影为 `inspect_failure`（`reasonCode` 为细分码，`allowedActions` 为 `view_run`、按 `AllowSupplement` 可选的 `supplement` 与 `end`）；任何分支下都不得因当前熔断给出普通 `continue`。对允许手动续作的任务（`chat`/`legacy`），续作准入在认领前按来源任务（认领前 `task.LatestRunID`）复核：存在未解除当前熔断时拒绝普通 `continue`，仅在 `AllowSupplement=true` 时允许非空正文 `supplement` 创建新 Run；空白或纯空白字符 `supplement` 正文必须在存储层拒绝。新 Run 认领后以自身 `latest_run_id` 判定，不继承旧 Run 熔断。
- 熔断段末落库事实与检查点边界：段末仅因当前熔断停止时，Run 按真实执行结果落库（通常为 `status=done`、`failure_code` 为空、`stop_reason` 为空），细分码只写入政策 `CircuitBreaker` 与恢复投影 `reasonCode`，任务终态落 `ready` 且 `stop_reason=no_progress`，不得把细分熔断码伪装成模型调用异常写入 `Run.failure_code`。熔断只在段间、完成提交、终态和恢复/续作准入检查点判定，不得在工具执行前或模型生成前仅因操作键历史失败拦截新尝试或永久封键（含 `BeginOperation` 前基于同键熔断返回拦截结果）；模型主动重试仍经正常准入、审批和幂等校验，相同完整工具批次由无进展批次检测（`toolLoopGuard`）兜底。Goal、计划来源任务仍按各自专属状态机、预算与验收入口推进，其恢复投影保持 Goal/计划专属入口，不套用普通对话熔断紧凑卡。
- 检查点与副作用证据须持久化并独立于诊断轨迹。副作用可能发生之前必须登记操作身份与未知边界，登记失败不得执行。操作结果以可信回执或可核验事实判定。检查点只能随确认结果和工作项更新一起提交，或引用先前已经提交的结果及工作项修订。Run 与助手消息终态、任务状态及最近检查点须原子提交。禁止自动重放结果未知的操作或推定其成功。
- 工具执行前的领域准入拒绝与证据持久化失败必须分开分类。`BeginOperation` 返回可判定的任务待核验、写冲突、任务状态冲突（含 `active_run_id` 归属变化导致原归属任务查不到、Run 状态已非活动）、等价操作重复、同键操作正在执行中、重试授权已消费/失效或写冲突重试前提不匹配，以及领域输入参数校验失败（须用独立 `ErrTaskInvalidInput` 等专用哨兵与状态冲突区分）时，工具尚未执行，必须把**准确对应原因**的固定、安全未执行原因返回模型（区分「正在执行中」「重试授权已被消费或失效」「前提版本已变化」「任务归属/状态已变化」「存在真实待核验项」「参数超限」；禁止对授权已消费或在途重复统一谎称「已有保存结果请沿用」），由模型读取任务事实并调整后续动作；不得把这些领域拒绝包装为 `operation_evidence` 或据此停止整个 Run。`ErrTaskNotApplicable`（当前用户消息不构成可建任务来源、计划生成 Run 等不适用账本场景）不得视为错误，工具降级为不记操作账本直接执行并正常返回结果。`BeginOperation` 因外层 Run 上下文取消/超时（`ctx.Err() != nil`）失败时返回原始 `ctx.Err()`，不包 `operation_evidence`；插入撞 `retry_of` 唯一索引等并发约束冲突须归一化为 `ErrTaskOperationDuplicate`，不得漏出裸 SQLite 驱动错误。`ErrTaskNeedsReview` 仅对应真实 `review_required` 未决记录或任务级 `needs_review` 认领阻塞；写冲突重试的版本/键/工作区前提变化必须返回写冲突或重试前提失效提示，不冒用 `ErrTaskNeedsReview`。
- `operation_evidence` 仅用于以下**必要证据真实无法持久化**的场景，且必须使用 `OperationEvidenceError` 单分类链（`Is` 匹配 `ErrOperationEvidence`，`DiagnosticCause()` 提供底层 cause）：① 操作身份登记的真实存储失败（SQL/锁/IO 等，排除上一条全部领域、参数、不适用与外层取消原因，诊断阶段 `operation_register`）；② 可信操作回执落库的真实存储失败（`FinishOperation` 的非领域冲突/非参数类存储失败，诊断阶段 `operation_finish`）；③ 写前文件快照失败（`file_snapshot`）；④ 写后文件哈希回执计算失败（`file_receipt` 中的哈希/可信回执部分，不含 `run_files` 清单记录）。上述真实持久化失败落库 `failure_code` 时必须按诊断阶段细分，禁止统一落入未区分的 `operation_evidence`：`operation_register` / `file_snapshot` 失败（工具尚未执行）记为 **`operation_evidence_not_started`**；`operation_finish` / `file_receipt` 失败（副作用可能已发生）记为 **`operation_evidence_unconfirmed`**，恢复说明必须提示「操作可能已执行」并禁止盲目普通重试；`operation_evidence` 仅作无法归入上述阶段的历史兼容/兜底码。不得把未执行误报为可能已执行，也不得把可能已执行误报为未执行。`FinishOperation` 返回任务状态冲突（`ErrTaskConflict`）、归属不存在（`ErrNotFound`）等领域冲突时归 `task_state_conflict` 领域分类，不冒充 `operation_unknown` 或 `operation_evidence`；`FinishOperation` 遇到 `ErrTaskPolicyRequired` 等策略拒绝同样归领域/状态分类。调用 `FinishOperation` 前必须对证据 `Summary` 等自由文本做长度截断与合法 UTF-8/控制字符清洗，禁止因模型或工具输出超长触发自伤校验失败。`ErrOperationOutcome` 仅保留给工具注册元数据显式声明 `PostExecutionReviewRequired` 的高风险未知结果；普通工具非致命错误即使回执落为 `unknown` 也只作审计交模型。以下均**不属于** `operation_evidence`，失败时一律降级处理且不改变 Run 结果、不回模型致命错误：`run_files` 交付清单展示记录写入（含超时）、审批等待阶段字段（`SetApprovalWaiting`）、审批过程与工具执行过程展示进度 `UpdateCall`、正文/思考进度持久化、Hook 进度展示、终态检查点快照临时捕获失败。工具守卫的致命错误白名单仅限：外层 Run `ctx.Err() != nil` 的取消/超时、`ErrOperationEvidence`、`ErrOperationOutcome`（仅高风险核验）、真工作区身份/执行范围失效（`ErrWorkspaceIdentity`）与 ADK InterruptRerun；其余工具错误（含 `context.Canceled`/`DeadlineExceeded` 但外层 `ctx.Err() == nil` 的子上下文局部失败）一律作为非致命工具结果文本返回模型。
- 同一 Attempt 的重复回包和崩溃恢复自动重放必须保持幂等。模型根据既有结果主动再次调用工具属于新尝试，重新经过当前审批链；已成功、已知失败或普通未知结果不得仅因操作键相同而被永久禁止再次执行。显式高风险未知结果仍须先核验，再次执行须有明确用户决定并经当前准入。
- `retry_authorized` 消费必须区分真实写冲突重试与高风险未知/未生效重试两条路径，两条路径都要求原记录与本次工具注册的 `review_required` 快照一致，且只能被一条 `retry_of` 子记录在同一写事务内原子消费一次（并发或已消费的后续请求返回幂等冲突 `ErrTaskOperationDuplicate`，不插入新操作行）。真实写冲突重试（`file_write`、`not_started=true`、`review_required=false`、非空且非 `unverified` 的 `conflict_version`）资格独立于 `review_required`，不得因 `review_required=false` 拒绝其 `RetryOf` 消费：消费时必须核对原记录处于未消费的 `retry_authorized`、无后续 `retry_of` 子记录，且本次 `RetryOf`、规范化 `operation_key`（含兼容键）、目标路径、持久 `conflict_version`、工具身份与版本及工作区身份与原记录一致，并将该 `conflict_version` 作为 `retryVersion` 传入工具写入前版本复核；重试时版本再次漂移的，重试子项落为新的 `failed` 写前冲突记录，原授权视为已消费，后续按普通写冲突恢复，禁止让原授权再次阻塞目标写入。高风险未知/未生效重试仍要求原记录与本次注册均为 `review_required=true` 且按既有核验策略逐项匹配。未消费的写冲突 `retry_authorized` 仍保持 `Blocker` 非空、`DispatchBlocked=false`，进程重启恢复时按既有规则退回 `failed` 重新进入写冲突核对。Run 启动后才产生、快照 map 未覆盖的**写冲突**授权（`review_required=false` 且带非空 `conflict_version`），或调用方未显式传 `RetryOf`（`input.RetryOf == ""`）但同键最新行为这类未消费写冲突 `retry_authorized` 时，允许并要求在 `BeginOperation` 同一事务内自动绑定该最新行 `priorID` 作为 `input.RetryOf`，随后照常执行完整版本/键/路径/工具/工作区复核与单次消费（避免快照陈旧导致授权永远无法消费）；**高风险 `review_required` 授权不得隐式自动绑定**，仍要求调用方显式传入匹配的 `RetryOf`（未传时按 `ErrTaskOperationDuplicate` 未执行交模型）；非空但已消费的 `RetryOf` 不自动改写，仍返回 `ErrTaskOperationDuplicate`；未消费授权的 `RetryOf` 若版本、路径、键或工作区前提与本次不匹配返回 `ErrTaskRetryInvalid`。同键最新行为 `pending`（在途未收尾）时返回可单独判定的 `ErrTaskOperationInFlight`（或等价区分机制）且不插新行，供上层向模型说明「相同操作正在执行中」。
- `conflict_version = 'unverified'` 的真实写冲突裁决必须前后端一致闭环：该操作不得自动结算、不得授权覆盖重试，`OperationResolutions` 只返回 `["accepted_failure"]`（「接受本次失败」），**禁止**提供 `retry_authorized`（防盲写底线）；同时 `DecideTaskOperation` 对该 `accepted_failure` 必须放行并允许真实落库（`accepted_failure=1`、保留 `unverified` 审计原值、解除冲突完成阻塞并使任务恢复可继续），不得出现「前端给按钮、领域层/仓储层一律拒绝」的假出口死锁。领域层必须满足不变量：`OperationResolutions(op)` 输出的每一个 decision 经 `DecideTaskOperation` 判定均为 `Allowed=true`（须有纯函数不变量测试与真实 SQLite 落库测试双重锁定）。`accepted_failure` 的落库入口资格判定与冲突状态迁移规则由同一领域函数裁定，仓储层不得另写一套相互矛盾的拦截条件。
- Run 终态事务必须显式接收执行失败码、失败阶段、Run 状态和停因，不得从停因文本或界面提示反推。执行失败与终态保存失败分别记录：`task_state_conflict` 或终态同步失败只有在存在 `run_finalizations` 持久记录（或 `rf.failure_code` 已记录真实同步失败）时才投影为 `retry_finalization`，只能重试原执行意图，不得再次调用模型或工具；`run_finalizations` 刚写入、尚未发生任何同步失败的暂存行（`failure_code=''`）不得把消息状态或任务恢复投影成 `terminal_persistence` 错误或 `retry_finalization`；执行中操作回执提交遇到任务状态冲突而未留下终态同步意图时，Run 落 `failed`/`task_state_conflict` 后普通可续任务投影为 `continue_work`（允许基于当前任务事实开启新 Run 继续），禁止形成无 `run_finalizations` 支撑的永久 `retry_finalization` 卡死。业务终态按以下优先级判定：工作区身份失效（`workspace_changed`）或高风险未知进入待核验；写冲突只阻塞受影响目标，Run 继续执行其他工作，未解决冲突阻止完成并在终态统一投影为核对入口；用户停止、停机、撤权和未完成中断不提交完成（`Run` 状态非 `done`/`failed` 时不得确认完成）；当前最新 Run 的未解决熔断、写冲突完成阻塞、未消费重试、`review_required` 未决未知或核验后未完成后续决策、未收尾 `pending` 及交付证据失效阻止完成，已被后续可核实进展或有效结算解除的熔断及非当前 Run 的历史同键熔断不再单独阻塞完成；**普通已知失败（含非写冲突的 `file_write` 写前拒绝，无论 `work_item_id` 是否为空、`NotStarted` 其它工具失败以及普通非核验 `unknown`）仅作为审计事实（`HasKnownFailures`），不设置完成 `Blocker`、不单独把操作判为未结算而阻塞 `TaskComplete`/终态自动完成，也不得在恢复投影中越过 `ReasonCode` 分支强行覆盖为 `verify_write` 而掩盖 `provider_auth`、`internal`、`operation_evidence` 等真实停因**（`verify_write` 常量仅为历史兼容保留）；上下文窗口不足（`context_window_exceeded`）、上下文整理失败（`context_compression_failed`）、迭代上限（`iteration_limit`）和重复批次无进展（`no_progress`）默认暂停，仅在 Run 状态为 `done` 或 `failed`、完成候选仍有效、工作项全部完成且无 `needs_review`、无当前熔断及其他操作完成阻塞（含写冲突、未消费重试）且交付证据通过终态复核时，与原临时 provider 可恢复码（`provider_rate_limit`、`provider_timeout`、`provider_network`、`provider_server`）一并作为穷尽式收尾白名单允许确认完成；上述白名单以外的非空 `failure_code`（包括 `internal`、`operation_evidence`、`usage_persistence`、`tool_batch_failed`、`task_state_conflict`（未同步时）、鉴权、额度、权限与工作区失效等）仍阻止完成；其余情况下，普通会话任务（`chat`/`legacy`）只有候选、工作项、操作和实际交付全部通过复核才允许自动完成，Goal、计划任务仍按各自验收条款完成，不套用该自动完成分支。模型在 `TaskComplete` 参数中填写 `acceptedFailureOperationIds`/`supersededOperationIds` 只是可选的历史关联整理手段，工具返回给模型的失败/拒绝提示不得把它们表述为完成任务的必填前提，也不得诱导对非 `file_write` 工具填写仅支持 `file_write` 的结算参数。
- 重启恢复由持锁进程执行，保留原 Run、原工作项修订和结果。先收尾遗留 Run 与授权，再按持久证据重建任务状态。启动恢复必须逐项容错推进：`RecoverInterrupted` 中单条 `run_finalizations` 重放失败、单个孤儿 Run 收尾失败或应用层某一恢复子模块（Run、Plan、Goal、会话任务）失败，都不得中断其余记录与其余模块的恢复；重放遇到确定性冲突（如 `ErrTaskConflict`）或持续无法同步终态意图的遗留 `running`/`pending` Run，必须在后续孤儿收尾中按已提交操作证据落 `interrupted`（不得确认完成）并清理其无法兑现的 `run_finalizations` 暂存记录，使任务落入可手动继续状态而不是永久卡在 `retry_finalization`。手动继续重新校验工具、工作区和当前授权。计划中断后仍须确认新版本，Goal 仍按原预算与验收处理，自动化按当次触发独立执行。历史授权与旧审批请求不赋予新执行权限，会话级完全访问仍遵守 §10.2。
- 手动继续启动复核必须区分工作区身份变化与内容变化。目录身份、项目归属、有效根或当前权限失效时返回 `workspace_changed` 并阻止执行；文件内容、Git HEAD/分支、暂存区或未跟踪状态变化属于可恢复内容变化，须在模型调用前原子记录恢复证据、标记过期回执、重建检查点并同步任务修订，然后基于当前现场继续。基线捕获超时、Git 未合并索引或暂时 I/O 失败返回 `workspace_inspection_failed` 和 `temporary_failure`，保留已验证基线并允许后续重试。**`workspace_changed` 与执行期工作区身份哨兵（`ErrWorkspaceIdentity`/`ErrOperationScope` 致命语义）仅限主工作区目录身份、项目归属、有效根或当前权限真实失效**；模型传入的相对/绝对路径越界、符号链接/Junction 拒绝、目标为非普通文件、附加只读根已撤销/失效/非普通文件导致的路径拒绝（仍按 §5.4、§10.1 拒绝访问该路径本身、绝不执行、绝不回退）以及路径参数格式/解析失败，均属于**单次工具未执行拒绝**：返回 `ErrToolRejected`/`ErrToolNotStarted` 或非致命路径拒绝原因交模型修正路径，禁止包装为 `workspace_changed`/`ErrOperationScope` 杀死整个 Run、清空任务基线或强制 `recheck_workspace`。终态检查点临时捕获失败（`TaskCheckpointUnavailable`，含 I/O 超时与未知捕获异常）不得改写 Run 的真实 `status`（尤其不得把已成功的 `done` 改成 `failed`）、`failure_code`、`stop_reason` 或清空已验证基线，也不得映射为 `workspace_changed`/`scope_changed`；基线未能确认时任务不得借旧候选凭空自动确认完成，落可继续的暂停/原停因状态即可。若 Run 本身已真实 `done` 而仅终态后检查点捕获发现主目录身份真实变化（`errTaskScopeChanged`），允许保留 Run 的 `done` 终态与空 `failure_code`，仅将任务导向 `needs_review`/`scope_changed` 复核（Run 终态与任务状态分别建模）。恢复记录只保存路径、类型和哈希等必要元数据，禁止保存文件正文或原始工具参数。内容变化不得伪装成执行失败，也不得自动重放结果未知的操作。
- 子代理与工具内子执行必须隔离工具回执与展示槽上下文。派生子 Run 或执行内部子调用时，必须从上下文剥离父工具的 `effectReceipt` 指针与工具进度槽绑定（不得复用父 `task` 工具的回执记录器），子 Run 建立自己的 `RunContext` 与进度对象。Hook 回执只在确有匹配的 Pre/Post Hook 实际进入执行链时，于**独立回执作用域**内上报；无匹配 Hook 时直接执行原工具调用且不得写 Hook 回执，也不得把「Hook 进程链已完成」写到外层业务工具（如 `task`）的 receipt 上。Hook 未启动子进程即失败或被拒时须上报 `not_started`（`ReportToolNotStarted`），不得留下 `not_started=false` 的伪未知副作用记录；Hook 执行错误默认交模型或按工具非致命结果处理。`task` 子代理工具在子 Run 启动前的参数/预设/目录预检查失败须包 `ErrToolInput` 并上报未执行（`not_started`）；子 Run 执行结束（无论成功、失败或子上下文取消）必须以摘要文本（含失败类别与公开错误说明）加 `nil` 错误返回父模型（与 `task_batch` 单项聚合一致），不得把子 Run 的内部错误对象原样冒泡为父工具错误。子代理面向模型的摘要（`modelSummary`，含 worktree 头/diff、失败原因与「不要盲目原样重放」等护栏指令）必须与面向前端的展示摘要（`uiSummary`）分离：`subagent_end` 事件的 `summary` 只携带清洗后的子任务正文与中文公开原因（失败带「子任务未完成：」前缀，成功空正文用固定中文说明），绝不包含 worktree 路径/ID/diff、模型括号指令或英文原始错误；`subagent_end` payload 必须同时携带机器可读 `status`（start 为 `running`，end 为 `done`/`failed`/`cancelled`）与非成功时的 `failureCode`，前端必须据此判定子任务成败（`failed`/`cancelled`/`error` 统一呈现为「未完成」的中性警示态，不得靠解析摘要文本猜状态、不得把失败子任务标绿为完成）。
- 旧清单保留原 ID、Run 归属及可查询历史。仅从用户明确选定且已验证归属的旧执行建立可续任务，保存来源并保证重复采用的幂等性。补录历史关联须有已有记录可证明。已应用迁移冻结，新增结构和数据变更遵守 §5.1。

### 5.8 对话进度与工具批次（MUST）

本节规定[对话进度与工具批次](../docs/conversation-progress-design.md)的存储契约。

- 对话进度归属原会话、助手消息及来源 Run。后端按模型输出单元确定可见正文片段和工具批次，并持久化稳定标识、顺序及修订。同一逻辑批次的调用按稳定标识独立更新。界面合并相邻批次时保留已提交的来源顺序。
- 正文继续复用消息片段存储和查询。上一正文片段尾部、批次位置及初始调用必须在同一事务提交。批次身份与调用归属映射必须在交由守卫处理前建立（先发起批次登记）。具备持久语义的状态通知须在相应事务提交后发布。终态事务须保存助手消息、Run 的终态及该轮最终展示修订，并遵守 §5.7 的检查点与证据契约。
- **展示进度持久化失败一律展示降级，绝不阻断或取消执行**：思考/正文片段 append、批次 `RegisterProgressBatch`、调用状态 `UpdateCall`（含 `running`、`waiting_approval`、终态更新及终态封闭后的迟到更新）、消息片段封口/段末提交、审批等待字段（`SetApprovalWaiting`）等展示层写入，凡返回数据库错误、`ErrProgressConflict`（任意 `Kind`，含 `invalid_input`、`sealed_update` 等）、`ErrConversationProgress`、`ErrNotFound` 或编码/前缀不匹配的展示一致性错误，统一记录脱敏展示降级日志并返回 `nil`（降级）：不得写入致命进度错误状态 `p.err`、不得调用 `p.stop` 取消 `modelCtx`/Run 上下文、不得向模型流（`run_stream`/`commitSegment`）或工具守卫冒泡致命错误、不得改变 `Run.status`/`failure_code`/`stop_reason` 或任务状态，严禁映射为 `operation_evidence`、`user_cancelled`、`tool_batch_failed` 或 `provider_timeout`。降级时必须继续维护内存累计正文、思考与 `turn.full`/`p.final`/`terminalTail`（保证终态 `ProgressTail` 保留完整正文不丢字），`delta` 降级时仍照常返回组装好的 `DeltaPayload` 供 `EventDelta` 实时下发前端，`completeAssistant` 降级时仍完成内存终态字段、工具调用稳定标识与批次映射的建立。批次 `RegisterProgressBatch` 写库失败时降级为已建立的内存批次映射继续执行，`UpdateCall` 对后续行不存在/冲突同样降级忽略。
- **批次归属无法核实的单次调用不执行但交模型**：模型输出中参数 JSON 非法（`!call.valid`）、调用 ID 重复或未在本批登记、调用名称与登记不符、进度已封闭（`p.closed`）后到达的调用，守卫在 `attachToolCallProgress`/`BindCall` 失败时不执行该次工具（也不创建 `BeginOperation` 账本行），返回非致命的固定安全原因文本（区分「参数 JSON 无效请修正格式」与「工具调用标识未通过批次归属核验，请重新发起该工具调用」）并令 `executed=false`、`err=nil`；该次失败不取消模型上下文、不影响同批其它合法调用继续执行、不触发 `ErrProgressCallUnavailable`/`tool_batch_failed`/`operation_evidence` 停轮。展示进度冲突（`ErrProgressConflict`）和展示中断哨兵（`ErrConversationProgress`）必须从 `fatalToolError`、`classifyTaskFailure` 致命分支、`run_stream` 致命 `fail("conversation_progress", ...)` 分支以及 `mergeToolProgressError` 的 `errors.Join` 中彻底移除；`mergeToolProgressError` 只返回非进度类业务错误本身，绝不把进度/展示错误 Join 进结果错误链。
- 工具准入、开始、取消和实际结果以工具守卫、审批服务及可核验结果为准。未执行、失败、停止和结果未知须区分。等待审批、阻塞或待核验应在折叠时可见。工具批次可持久化 `unknown` 作为实际结果，但展示记录不产生审批或人工核验资格、改变任务状态或触发操作重放。只有 `review_required=true` 的未决操作和写冲突可以在默认对话中产生要求用户裁决的执行后决策卡片；非专项裁决的核对类恢复投影的允许动作只能从查看执行（`view_run`）、普通继续（`continue`，仅限普通可续作核对，熔断时禁止）、补充信息（`supplement`）和结束（`end`）中按领域投影组合提供，逐项核对、复核与终态重试等专项动作按 §5.7 及领域投影提供，不得要求用户判断技术替代关系。纯已知失败按 §5.7 交回模型。
- 诊断轨迹默认启用并由应用统一管理，不提供用户开关。新格式的已提交正文、批次顺序和必要状态须能从持久查询恢复；轨迹缺失、过期或事件丢失不得改变业务状态。工具参数、结果、退出码、耗时与 stderr 可写入本地 `run_events` 供展开排查，但只允许替换明确凭据（API Key、Token、Authorization、密码、Cookie、私钥及 URL 凭据），不得由此洗掉命令、路径、退出码或错误正文。轨迹默认保留 90 天，启动时清理过期记录；不得上传或写入应用日志。新摘要仅保存允许公开的状态和必要证据引用，禁止存入内部推理或未脱敏凭据。详情查询沿用 §5.6、§10.1 和 §10.2 的归属要求；完全访问不得统一省略工具详情。
- `run_events` 只保存显式诊断白名单：`tool_call`、`tool_result`、`error`、`interrupt`、`subagent_start`、`subagent_end`、`model_retry`、`model_failover`、`usage`、`done`。`delta`、`thinking` 及已有业务表承载的刷新通知不得进入诊断轨迹；未知事件默认拒绝。实时 `delta/thinking` 仍按 §6 下发前端。
- 思考的常规持久事实只有序 `message_parts + message_progress_parts` 一份；有序进度可用时禁止再写 raw thinking 副本。思考重放允许“已验证重叠前缀 + 未提交后缀”，模型输出边界可从偏移 0 用完整文本补齐并 seal。持续写入失败时只写内部 `thinking_fallback`，对应 thinking part 保持未 seal；fallback 不进入模型上下文、摘要或应用日志，有序 thinking 成功 seal 后不再覆盖展示。异常终止边界也必须尝试封口或 fallback，禁止只保留内存尾部。
- 历史瞬时轨迹与精确重复 raw thinking 只能由显式维护命令清理：默认 dry-run，`--apply` 前生成一致性备份，按 keyset 小批次提交并保存可续跑 checkpoint；无法证明已备份的旧 Run 默认保护。启动迁移不得执行数百万行历史删除。retention 每批最多 500 条；`run_events(created_at,id)` 索引只能在历史瞬时事件清理完成并完成快照基准后发布。
- 新旧格式以助手消息的持久展示版本区分。旧消息保留原有片段、顺序与来源。旧诊断仅可作为独立执行摘要或详情，禁止由时间、段落或工具名称推定旧版行内位置。新增结构遵守 §5.1。

### 5.9 会话用量、上下文与输出速度（MUST）

本节规定[会话用量、上下文与输出速度](../docs/conversation-observability-design.md)的数据与展示约束。

- 在实际模型请求派发前登记唯一尝试，已有回执按同一标识幂等提交。实际再次派发使用独立尝试标识。用量持久化必须独立于诊断轨迹、前端订阅和应用入口。未上报、未确认和显式零分别保存，旧记录按可核实的事实与归属读取。
- 原 Run 保留执行归属。每条实际尝试有唯一会话计量归属。对比接力、历史消息复制和同一回执的重试不得增加累计用量。缓存与推理的归一化遵循对应供应商口径。费用使用请求时的已知费率和币种，未计价和不同币种须分开处理。
- 上下文快照绑定同一次请求的实际模型、准备输入或已上报输入以及窗口来源。可比的输出 Token 与计时须配对后汇总。会话累计、窗口占用、本轮耗时和最近响应是独立口径。展示和刷新查询不得触发模型请求或改变工具、项目和实际端点授权。
- 计量仅持久化必要数字、状态和可授权的来源标识，禁止存入凭据、完整提示词、原始工具参数、输出或内部推理。对请求和来源会话的读取须校验归属。新结构通过 §5.1 的追加迁移建立。

### 5.10 运行环境与项目上下文（MUST）

本节规定[运行环境与项目上下文地图](../docs/runtime-project-context-design.md)的常驻简报、按需地图与 Phase 3 后台探索边界。Phase 1 实现运行环境与项目简报，Phase 2 实现 `project_map`，Phase 3 实现有界后台探索、项目地图持久化与效果指标。

- GUI 与 CLI 必须共用同一构建信息源。版本、提交号、构建时间由 `scripts/build.sh` 通过 `-ldflags` 注入 `internal/app`；开发构建使用 `debug.ReadBuildInfo` 的 `Main.Version` / `vcs.revision` 回退，未取得字段省略，禁止运行时读取用户当前目录的 Git 状态冒充 walle 提交。
- 运行环境简报不超过 150 token，项目执行简报不超过 800 token，统一按 `provider.EstimateTextTokens` 保守估算；超预算按优先级裁剪完整行并显示截断，不得截断秘密或宿主路径。
- 仅非 `OmitLocalContext` 的本地 Run 注入；对比 Run 保持 `OmitLocalContext` 现状，不注入本地运行环境或项目简报。设置项 `project.contextEnhancements` 缺省开启，值 `0` 同时关闭常驻简报、`project_map` 工具与后台探索；读取失败按开启降级，不得阻断 Run。
- 项目简报只描述主工作区，使用工作区相对路径；Git 使用固定只读命令、超时和输出上限，dirty 默认只显示数量，超限显示 `N+`，不列文件名。Git 或扫描失败时省略或标记降级，不得取消 Run。
- 常驻上下文不得包含宿主绝对路径、用户目录、密钥、文件正文、远端 URL 或原始错误；只读附加根不进入主项目简报，完全访问不扩大简报范围。
- `project_map` 必须是 `RiskLow`、`EffectNone` 的只读工具，复用 `workspace.Resolver`、`tools.OpenFileToolPath`、`os.Root` 与 `ObserveWorkspaceFS`。只开放主工作区和显式只读附加根，宿主外部路径必须拒绝。完全访问不得扩大 `project_map` 的路径范围，但不得仅因当前 Run 为完全访问而隐藏该工具；是否开放由当前预设、项目上下文设置和实验组决定。
- `project_map` 默认深度 2（允许 1..4），默认预算 1200 token（允许 256..4000），只返回目录项、链接分类、项目标记和关键入口等元数据，不读取文件正文。输出必须包含生成时间、截断和降级状态，Git HEAD 可得时包含 HEAD，并标明缓存命中、实时扫描或计划观察绕过；宿主绝对路径、链接目标路径、秘密文件名与原始错误不得进入结果。
- 符号链接/Junction 默认只展示不跟随；`follow_links=true` 时只允许 `os.Root` 证明仍位于同一已授权根内、目标非忽略目录、无循环且链接深度不超过 4 的内部目录链接。外部、失效、循环及指向忽略目录的链接只显示固定分类，不展示目标路径，不改变写入、Shell、Hook 和产物边界。
- `project_map` 截断时必须区分扫描不完整、输出预算不足与分页，说明已扫描节点覆盖范围、未知部分及续查方法。扫描受限不得把已扫描数当作精确总数；分页仅作用于已扫描节点，`offset` 为非负整数，不进入扫描缓存键。无法容纳首个节点时不得给出不推进的下一页。提示与正文共用预算，遵守相同的路径和隐私约束。
- `project_map` 缓存只能存在于进程内，TTL 60 秒、最多 32 条、单次扫描超时 2 秒、最多访问 4000 项、单层最多返回 200 项。缓存键必须包含工作区身份、规范化路径、显示命名空间、深度、格式版本、Git HEAD/引用、`includeFiles` 与 `followLinks`；命中前必须复核已扫描目录的目录项指纹。目录结构、链接目标分类、Git HEAD、工作区身份或 TTL 变化必须失效，普通文件内容修改不得单独使目录地图失效。
- 计划模式固定只读集合包含 `project_map`。检测到 `WorkspaceObserver` 时必须绕过缓存实时扫描，并通过 `ObserveWorkspaceFS` 记录真实目录读取；缓存命中不得替代基线观察。附加根仍不得进入计划、对比、子 Run、Goal 或远程执行来源。
- `project_map` 失败时必须返回固定中文说明或带标记的部分结果，不得取消 Run、改变其他工具结果或泄露诊断根因。
- 后台探索必须复用 `workspace` 的有界扫描与进程内缓存，只读取目录项和元数据。首次打开项目后防抖 5 秒；同一工作区同时最多一个探索任务；单次扫描沿用 2 秒上限；项目关闭、工作区切换或应用停机必须取消任务；失败只记录脱敏诊断，不影响对话、工具或 Run。
- 项目地图默认持久化到应用数据目录。仅当设置项 `project.mapPersistToWorkspace` 值为 `1` 时，才允许额外写入主工作区 `.walle/context/project-map.json` 与 `.walle/context/project-map.md`；禁止写入普通 `docs/`、自动修改 `.gitignore` 或把地图作为权威源码。
- 项目地图 JSON 必须带 `schema_version`、稳定 `workspace_key` 哈希、生成时间、Git/扫描事实、项目标记、目录、链接分类、关键入口和截断状态；禁止保存宿主绝对路径、文件正文、秘密内容或链接目标路径。Markdown 必须由 JSON 事实渲染并带自动生成、新鲜度和截断标记。
- 项目地图写入必须先写同目录临时文件、刷新并关闭后再原子替换；任一文件失败时保留上一份有效地图并清理临时文件。项目内写入必须经 `os.Root` 核验 `.walle/context` 不是链接或逃逸路径。
- 持久化地图超过 5 分钟、目录指纹或 Git HEAD 变化时必须标记 `stale` 并触发后台刷新。常驻提示只可注入安全位置、生成时间和 `fresh/stale`，不得注入完整地图或应用数据目录绝对路径。
- 设置项 `project.mapExperiment` 缺省为 `off`；`auto` 必须按稳定工作区身份哈希分流，`treatment`/`control` 用于强制对照。实验只控制 `project_map` 工具，不改变 Phase 1 常驻简报；`control` 不得暴露地图工具，`OmitLocalContext` 的对比 Run 不进入实验。
- 效果指标必须通过追加迁移持久化，仅保存 Run 归属、实验组、工作区哈希、模型轮次、工具调用次数、`project_map` 调用/缓存命中/输出 token 和探索工具次数；禁止保存提示词、工具参数、文件路径、文件内容或原始错误。指标写入必须与 Run 终态原子提交，失败不得改变 Run 业务结果。

### 5.11 宿主机 CLI 能力探针（MUST）

本节规定[运行环境与项目上下文地图](../docs/runtime-project-context-design.md) Phase 4A 的宿主机工具探测边界。探针用于确认项目所需 CLI 是否真正可执行，不属于 `project_map` 的工作区扫描，也不向模型新增工具。

- 宿主机 CLI 探针必须放在独立 `internal/hostprobe` 包，使用固定白名单与固定版本参数；禁止通过 Shell 拼接命令、自动安装工具、启动编辑器或扫描用户磁盘。
- 探针只能使用 `exec.LookPath` 和固定版本命令，单个候选命令超时 1.5 秒、合并输出最多 4096 字节、并发最多 4 个；版本号只能保存从输出中提取的版本 token，原始输出、可执行路径、完整 PATH、宿主路径和原始错误不得进入缓存、提示、API 或日志。
- 应用启动后必须异步探测当前平台核心 CLI，不阻塞窗口或 Run；打开项目、绑定工作区和 CLI 显式指定工作区时，必须按已检测项目标记补探所需工具。探针随应用停机取消并等待收尾，失败只降级，不改变启动、Run 或工具终态。
- 探针结果只能使用 `unknown / available / unavailable / degraded` 四种状态。`available` 表示已定位且版本命令成功，`degraded` 表示已定位但版本命令失败或超时，`unavailable` 表示所有候选均未定位；未探测或取消不得写成 `unavailable`。
- 进程内缓存可用/降级结果 5 分钟、不可用结果 60 秒；手动刷新必须绕过缓存重探。Shell 执行前检查只做快速 `LookPath` 复核，不重复运行版本命令。
- 常驻运行环境简报仍不超过 150 token，只注入紧凑的核心工具状态摘要；项目执行简报仍不超过 800 token，必须标注项目所需 CLI 的已确认不可用或降级状态，不得注入版本详情、完整工具清单或宿主路径。
- `shell_exec` 对白名单内的已知可执行名称必须在启动前检查；只有确认所有候选均不可用时才拒绝，并给出安装或修正 PATH 的固定中文提示。未知命令、Shell 内建命令和项目包装脚本保持既有行为，不得仅因未收录到探针白名单而拒绝。
- 宿主机能力查询与手动刷新必须通过现有 ConfigService 提供，并按 §6.2 生成前端绑定；API 只返回工具名、显示名、分类、状态、脱敏版本号和探测时间。编辑器/GUI 程序检测与“在编辑器中打开”不属于 Phase 4A。

### 5.12 对话输入队列与立即插话（MUST）

本节规定桌面主窗口普通聊天的预 Run 输入队列与立即插话；设计细节见 [对话输入队列与立即插话](../docs/chat-input-queue-design.md)。

- 队列项是尚未物化的用户输入，在认领准备前不是 Run、不写正式消息、不调用模型或工具、不向工作区交付附件。同一会话最多一个前台普通聊天 Run，队列不得绕过 Engine 前台占用、Plan/Goal 准入、任务核验、审批或完全访问校验。
- 统一提交入口必须先按 `(conversation_id, request_id)` 和请求摘要幂等持久化，再由后端原子决定立即启动或排队；禁止依赖前端“先查忙闲、再调不同接口”实现派发。队列认领与 Run、用户消息、助手占位、任务认领、附件认领的绑定必须在同一准备事务提交，失败整体回滚；队列 worker 不得消费完全访问已消费的 Run `done` 通道，必须以 Engine 前台释放通知和持久 Run/队列查询为准。
- 普通排队输入按普通新 Run 执行，不自动绑定上一任务；立即插话绑定用户提交时的目标 Run，先精确结束该目标 Run（不触发用户停止的队列暂停），再以新 Run 按 `supplement` 续作当前普通任务（无可用任务时按普通新 Run 接续），复用检查点与工作区对账且不自动重放未知副作用。连续插话不得把同批次前序插话 Run 误当作无关目标取消。
- 用户停止当前生成时，若仍有待执行项必须先持久暂停队列再取消目标 Run；插话让位不暂停队列；队列启动的 Run 非 `done` 结束（非插话让位）或队头准入失败时，仅在仍存在其他非终态等待项时暂停自动队列并保留待执行项；无剩余等待项时不得新增失败暂停或弹出空队列托盘，也不得因此阻塞后续单条发送。手动暂停、用户停止暂停与重启暂停只阻止自动认领，不删除队列项；队列待执行项为 0 时前端不得仅因 `paused=true` 显示空队列托盘。
- 应用重启只恢复存储状态，绝不自动执行恢复的队列项：无 `run_id` 的 `starting`/`interrupting` 项退回 `queued`，非空队列落 `paused=restart`；已有 `run_id` 的 `started` 项不得重复派发。停机开始后拒绝新入队并停止认领，worker 必须在 SQLite 关闭前结束。
- 队列持有期间的新暂存附件归属必须持久化在业务表中，不属于可删除草稿：启动草稿清理、手工丢弃附件和普通发送认领均不得删除或抢走已绑定未派发队列项的附件；物化时才认领并交付，取消/删除队项只释放该项独占的未认领新附件，不影响历史消息附件。
- 队列项冻结模型、预设、推理档位、审批档位和显式 `FullAccessSessionID`；入队不撤销当前 Run 权限或触发完全访问弹窗。复用完全访问会话授权时必须逐 Run 复核并签发独立 Run grant；授权失效、撤回或进程重启后队项进入阻塞，不静默降级也不后台弹确认。
- 队列变更事件只作为携带会话队列修订与活跃 Run/消息标识的刷新通知，必须经 `eventbus` 发布且不包含正文、附件路径或授权材料、不进入诊断轨迹；前端按服务端快照和修订收敛，迟到响应不得覆盖新状态。

## 6. 事件契约（前后端宪法）

### 6.1 StreamEvent（MUST）

- `internal/events/stream_event.go` 是前后端唯一事件契约，**冻结**：字段只增不改不删；新增事件类型必须向后兼容（前端忽略未知类型）。
- 后端事件必须经 `eventbus` 发布；禁止旁路直接调前端 API。

### 6.2 绑定生成（MUST）

- 前端绑定由 `wails3 generate bindings -ts -d frontend/bindings ./...` 生成，**禁止手改** `frontend/bindings/`。
- Service 方法签名变更后必须重新生成绑定并同步前端调用方。

### 6.3 计划变更通知（MUST）

- 计划变更事件只能新增事件类型或新增 payload 字段，禁止修改或删除既有字段；前端忽略未知类型与字段。
- 计划事件必须携带来源会话、Run（存在时）、PlanID、版本和状态修订号，用于触发服务端重新查询，不得直接作为实施资格或终态事实来源。
- 事件可丢失或乱序；界面必须按持久状态和状态修订号恢复，旧细化响应不得覆盖当前计划。

### 6.4 会话任务变更通知（MUST）

- 任务事件通过兼容新增事件或 payload 字段发布，至少携带会话 ID、任务 ID、来源 Run ID（存在时）和状态修订号。
- 事件用于触发刷新。查阅旧执行、单 Run 推进资格、手动继续资格及当前状态以服务端的持久查询为准。前端须按会话、任务和修订隔离迟到事件与请求结果。

### 6.5 对话进度通知与回查（MUST）

- 沿用既有 `StreamEvent` 信封、事件总线和兼容的正文增量。可新增事件类型或 payload 字段。携带对话进度的通知须标明会话、Run、助手消息与片段或批次身份。已提交状态须携带对应修订，实时正文增量须可按片段身份和位置合并。
- 消息的持久顺序与修订以服务端一致快照为准。不得以传输序号、到达时间或诊断轨迹作为持久顺序来源。回查时按会话、消息、Run 与修订接续仍有效的更新，过滤迟到响应和重复增量。新旧消息均须通过生成的绑定访问。

### 6.6 会话指标通知与回查（MUST）

- 已提交的指标通知通过兼容新增的 `StreamEvent` 事件发布，携带计量会话、来源 Run、存在时的实际请求标识和持久修订。事件用于刷新，前端按来源与修订隔离重复、迟到和跨会话响应。
- 会话总览和历史从服务端一致快照读取。诊断事件、消息副本和前端累加不得充当用量事实或窗口占用的来源。

### 6.7 上下文压缩临时状态通知（MUST）

- 历史摘要开始时可发布兼容新增的 `context_compression_status`，payload 仅含 `status=running`，并复用 `StreamEvent` 的会话、Run 和助手消息身份。
- 该事件是纯出站临时 UI 提示，经非阻塞 `eventbus` 发布，不进入模型历史、不创建 Run 或工具调用、不作为持久事实来源；事件丢失不得影响执行。
- 前端按助手消息临时展示并纳入 `earlyEvents` 缓冲，在 `done`、`error`、取消或超时后清理。压缩结果与 Run 终态仍以持久用量快照和 Run 状态为准。

## 7. Wails 应用契约

### 7.1 服务注册与领域边界（MUST）

- 所有 Wails Service 在 `internal/app` 的共享装配入口集中注册；`main.go` 与 `cmd/walle` 只负责入口参数、资产注入和错误呈现。
- Service 只做参数校验、事务编排、领域转调与 DTO 转换；领域状态机放入既有领域包，禁止在 Service 中实现状态转换。
- 窗口、托盘、菜单和后台服务生命周期由应用层集中编排，禁止散落到 Service。

### 7.2 启动顺序（MUST）

- 规范化数据目录并取得独占执行锁 → 存储打开与迁移 → 启动恢复 → 注册表、工具与引擎装配 → 服务注册 → 窗口创建 → `app.Run()`。
- 启动恢复必须由持锁进程执行；未取得执行权的入口不得打开数据库、迁移或写入恢复状态。

### 7.3 停机顺序（MUST）

- 应用停机使用幂等的 `running → stopping → stopped` 生命周期；进入 `stopping` 后必须拒绝新的执行与应用操作。
- 关闭顺序固定为：停止接单与触发来源 → 取消在途执行和审批 → 等待 Run、任务结果与可执行工具收尾 → 排空订阅并关闭连接 → 关闭 SQLite → 释放数据目录锁。
- 停机等待接受截止时间。超时后仍有写入者时，数据库和锁必须继续归原进程所有，直至收尾完成或进程实际退出。
- 收尾落库使用独立于已取消 Run 的应用收尾上下文，并受同一停机截止时间约束。

## 8. 测试契约

### 8.1 分层（MUST）

- 纯逻辑（解析、白名单、路径校验、错误分类）用纯单元测试，不启数据库。
- 涉及持久化语义、多组件协作（审批/Hooks/记忆链路）用 E2E 测试：临时 `WALLE_DATA_DIR` + mock OpenAI 服务器 + fake 模型。

### 8.2 测试价值（MUST）

- 每个测试必须覆盖：业务规则、状态转换、契约行为、边界条件或持久化语义之一。
- 断言必须针对契约本身（事件序列、拦截结果、落库内容），禁止只断言 mock 透传。
- 禁止反射调用 private 方法；需覆盖的逻辑应抽为可测组件或经公开入口验证。
- 跨平台单测断言必须针对契约且与平台语义一致：禁止用 `filepath.VolumeName` 等在某些平台返回空串的值拼 `strings.Contains` 断言；涉及分隔符转换不得假设 `filepath.ToSlash` 在非 Windows 处理 `\`；路径大小写等价断言只在 Windows 成立，macOS/Linux 保留大小写差异。Unix 权限测试修改目录权限后必须通过 `t.Cleanup` 恢复写权限，不得留下阻断 `t.TempDir()` 清理或临时文件删除的只读目录。

### 8.3 测试命名（SHOULD）

- 名称说明验证的契约，如 `TestApprovalDenyFlow`（拒绝后模型收到拦截结果），禁止夸大覆盖范围。

### 8.4 会话任务与单 Run 推进验收（MUST）

- 涉及 §5.7 的实现须通过状态机及 SQLite/Engine 集成回归，并按 [M7 Windows 真机验收](../docs/m7-work-items.md#61-windows-真机验收) 使用原生 Windows EXE 逐项验证，保存可追溯结果。验收覆盖单 Run 多段、唯一终态、中断边界、请求重试与安全重入、副作用结果未知、并发手动继续、旧库升级、诊断轨迹缺失或过期、项目与权限变化。
- 同键熔断的窗口、进展复位、续作与完成必须共用同一政策事实：生产政策入口在同一事务快照内读取 `task.LatestRunID` 作为 `CurrentRunID`。涉及同键熔断计数、进展复位、续作准入、完成提交拦截、终态收尾白名单或执行前守卫接线的改动，除纯函数单元测试外，必须使用真实 SQLite 按测试场景经 `RunRepo.Prepare`、`WorkItemRepo.BeginOperation`/`FinishOperation`、`ConversationTaskRepo.ResolveOperation`、`WorkItemRepo.RecordCompletion`、`RunRepo.Finish` 中相关的公开方法提交持久数据（禁止只用手工拼接的 `Facts` 替代持久化验证），覆盖当前 Run 跨行与复用行尝试、非相邻同键累计与进展/结算复位、自动替代共享替代 AttemptID 的归属与去重、未解除熔断拒绝普通 `continue` 与 `TaskComplete`、空白 `supplement` 拒绝及非空 `supplement` 新 Run 不继承旧熔断、穷尽收尾白名单与硬失败码在有效/失效候选及非 `done`/`failed` Run 状态下的终态矩阵；普通会话任务段间推进停止与继续、执行前无同键封键以及 `toolLoopGuard` 批次兜底须配合 Engine / Runner 集成测试覆盖。

### 8.5 对话进度与工具批次验收（MUST）

- 涉及 §5.8 和 §6.5 的实现须覆盖分段、工具并发及乱序、实际状态判定、提交边界、事件缺失、诊断轨迹缺失或过期后的重启和旧消息兼容。按[对话进度 Windows 真机验收](../docs/conversation-progress-design.md#7-windows-真机验收)逐项验证原生 EXE，保存长任务响应测量、滚动稳定性、窄窗切换与右侧工作区交互结果。

### 8.6 会话指标验收（MUST）

- 涉及 §5.9 和 §6.6 的实现须覆盖实际派发与重复回执、诊断独立、CLI、会话及对比归属、缓存与计价、模型切换、上下文窗口、测速和重启回读，并按[会话指标验收](../docs/conversation-observability-design.md#7-验收标准)验证 Windows 原生窗口、右侧分栏和键盘入口。

### 8.7 界面改动的一致性与闭环（MUST）

- 对共享视觉或交互契约的同类元素，必须按整体系统处理，禁止为修复单点而破坏其一致性。调整范围可以小，但修改前应识别受影响的同类成员和不变约束，修改后应整体复核，不得形成无依据的混用。
- 多轮迭代应建立在已验证的基线上，每轮明确本轮变量和保持不变的内容，先验证整体效果再继续。禁止未查明原因就反复切换实现、推翻已验证部分，或用局部结果代替完整结果。
- 视觉和交互是否完成，应以目标环境的真实行为为准，不能只凭代码属性、编译通过或单元测试推断。用户反馈应追溯到契约和原因后统一修正，禁止逐条打补丁；无法验证的方面必须明确说明。

## 9. 静态检查与完成标准

### 9.1 提交前检查（MUST）

- Go：`go build ./...` + `go vet ./...` + `go test ./...` 全绿。
- 前端：`pnpm --dir frontend build` 与 `pnpm --dir frontend test` 通过；包管理器以 `frontend/package.json` 的 `packageManager` 和 pnpm 锁文件为准。
- 平台相关代码变更：必须运行 `scripts/build.sh` 并确保全部目标平台产物成功，不得以当前系统的 `go build` 替代跨平台验证；平台专用函数必须提供其他平台可编译的实现或空实现。
- 格式：`gofmt -l` 无输出；前端随构建检查。

### 9.2 变更完成标准（MUST）

- 变更必须同时满足：编译通过、相关测试通过、文档同步（涉及设计决策时更新 `docs/` 对应章节）。

### 9.3 验证证据（MUST）

- 执行验证前必须确认实际命令、工作目录和包管理器；命令不存在、目录错误或未实际执行的调用不得记为通过。
- 验证汇报必须包含实际命令、执行目录、退出码与结果摘要；无法确认的项明确标记为未验证，禁止用历史结果或无效命令替代。

### 9.4 桌面分发与运行资源（MUST）

- GUI 前端资源必须作为安装资源放置在 `resources/frontend/`，由入口按可执行文件位置解析；开发环境可回退到仓库 `frontend/dist`，但不得在正式 GUI 二进制中内嵌前端资源。
- 随包原生辅助程序统一放置在 `resources/bin/<os>-<arch>/`，源码资产位于 `assets/bin/<os>-<arch>/`；构建脚本必须从本地资产复制并生成 `resources/version.json`，不得在正常构建时实时下载。
- 安装目录只允许存放程序与只读运行资源；用户配置、数据库、日志、缓存和工作区必须存放在安装目录之外。
- `walle-cli` 属于可选组件，默认不进入桌面安装包；启用时必须与 GUI 共用资源解析和数据目录锁。
- 平台包必须生成版本清单与 SHA-256 校验文件。后续自动升级必须校验签名或校验和，采用暂存、原子替换和失败回滚，不得覆盖用户数据。

## 10. 安全红线契约

### 10.1 禁令（MUST NOT）

- 禁止提交密钥/Token 到仓库；禁止在日志、轨迹（`run_events`）中记录敏感信息。
- 诊断轨迹中的命令、路径、工具参数和结果属于本机排查数据，不因“完全访问”一律省略；必须按 §5.8 脱敏明确凭据并受保留期限制。
- 文件和命令必须经过工作区范围校验。项目外目标只允许按 §10.2 已获授权的宿主范围校验处理，仍须核验实际会话目录身份和系统访问权限。
- 桌面 GUI 中由用户通过系统原生保存对话框显式选定目标路径的导出操作（仅限对应 GUI Service 只读读取工作区内已核验文件并向所选目标流式写出，不注册为 Agent 工具、不接受模型传入目标路径），属于用户本机文件管理行为，不受前项工具写入范围限制；前端不得绕过原生保存对话框自行拼接目标路径调用。
- 符号链接和 Junction 不得被透明跟随；只有用户显式登记且通过目录身份复核的真实目录才能成为只读附加工作区，附加根不得作为写入、Shell、Hook、插件或其他执行能力绕过审批的路径。
- 禁止高风险工具绕过审批链；完全访问确认构成 §10.2 规定的执行授权，不再逐次审批，但不得因此跳过写冲突、版本保护、Hook、操作回执、完成封口、显式高风险未知核验或审计。禁止 Hook/插件执行绕过超时与输出限制。
- 工具风险分静态风险与调用级风险：静态风险是工具权限上限，计划快照、子 Run 工具上限、完全访问与 `strict` 档位仍按静态风险判定。只有应用装配的可信内置工具可以注册调用级分类策略，且只能把本次调用降到更低风险；扩展、插件与模型输入不得自报低风险。分类必须无副作用，按当前工作区与调用参数判定；解析不确定、复合命令或不在白名单时一律按静态风险处理。`strict` 档位不参与调用级降档。调用级降档只影响本次审批判断，不改变工具 Effect、操作键、验证证据、Hook 顺序与工作区校验。
- 禁止前端组件直接调用生成绑定目录之外的私有协议。

### 10.2 会话级完全访问（MUST）

- 仅允许在支持可撤回进程树的桌面平台，在当前应用进程权限下对当前会话手动发起完全访问；完全访问不主动请求提权，以提升权限启动的应用实例允许使用，Shell 与子进程继承当前进程权限。授权属于当前应用进程和当前会话，无固定到期、不设空闲超时；首次发送前确认一次，同会话后续普通发送和手动继续复用，切换会话不共享也不撤销原会话授权。命令行、后台、自动化、目标、计划、对比与远程入口不得取得或继承授权；当前桌面普通聊天派生的子智能体按本节规则继承父 Run 范围。权限档位与 Agent 预设保持独立，历史数据、重新打开会话和进程重启不得恢复授权。
- 用户界面只保留「需批准 / 自动执行 / 完全访问」三档。完全访问在首次发送时确认，授权后页头只显示「完全访问」和撤回入口，授权状态可在悬停提示中说明；不得向用户展示准备引用、Run 回执、探测重试、轮询或对账等技术概念。不可用时只显示简短原因，不要求用户理解底层探测过程。
- 确认前必须冻结消息及有序附件、会话与项目、有效目录及身份、实际模型端点与配置版本、预设、当前预设允许的全部有效工具、六类宿主工具子集、执行型 Hook 摘要和受信指令快照，并通过桌面原生确认框展示实际范围与风险。服务端可使用准备引用或等价原子机制保证重复提交幂等，但该机制属于内部实现；确认提交前禁止发起模型或工具调用，确认失败、取消或范围变化不得产生执行。
- 完全访问是审批与宿主范围覆盖层，不是工具集过滤器。当前预设在工作区、来源、工具上限和项目上下文过滤后的有效工具集必须保留；完全访问不得删除预设已开放的工具。会话授权包含上述全部有效工具的身份、版本、风险和授权范围；只有 `file_read`、`dir_list`、`grep`、`file_write`、`shell_exec`、`web_fetch` 另进入宿主 grant，其他工具不得借完全访问取得宿主路径能力。
- 完全访问确认构成执行许可，确认范围内的全部工具不再触发逐次审批；参数校验、写冲突、版本保护、Hook、操作回执、完成封口、显式高风险未知核验和审计不得因权限切换而丢失。每次工具执行必须校验会话授权、本次 Run 的活跃绑定、当前工具身份与撤回状态。
- 插件、MCP、PTC、文档、产物、记忆、知识库、项目地图、任务和 Worktree 工具按当前预设开放。确认后新增的扩展工具不得自动进入当前授权；确认工具被移除、停用或换版时从可用交集移除，其他工具继续可用，扩权需重新确认。稳定身份、版本与风险不变的重连不得仅因运行期注册修订变化而撤权；每个 Run 的守卫仍绑定当前精确修订。
- 执行型 Hook 纳入完全访问快照并受管执行，保留超时、输出限制、阻断语义和撤回能力；Hook 配置摘要进入授权证据，原始命令和输出不得进入授权证据或应用日志。PreHook 非零退出仍阻断工具，PostHook 按现有致命/非致命分类处理。
- 当前桌面普通聊天启动的子智能体可以继承父 Run 的完全访问范围，但必须绑定父会话授权、父 Run、实际工作区和工具上限，禁止递归与端点扩大；父授权撤回或 Run 结束时同步撤销子 grant 并取消子 Run、Shell、插件、Hook 和可控句柄。子 Run 不单独建立会话授权记录，审计通过父 Run 与授权回执关联。
- 宿主文件访问仍使用显式路径、有效目录与操作系统权限检查，禁止隐式切换工作目录。Shell 启动用户命令前必须纳入可撤回的受管进程树。此档位不扩大操作系统权限，也不扩大右侧工作区的文件、搜索或 Git 服务范围。主根内读取只有绑定同一打开句柄、核实目录与目标身份及规范化相对路径并完整读取成功后，才能作为任务交付证据；宿主外部路径、附加根、链接和 Junction 不得进入该证据链。
- 每次发送、模型派发和工具准入前必须重新校验会话、项目、目录身份、授权 ID 与修订、实际模型端点、配置版本、预设、工具稳定身份与风险、当前注册修订、Hook 摘要、受信指令快照、取消、停机和范围状态。配置保存、工具注册和项目关闭等变化必须即时复核；不得依赖定时轮询保证安全，查询和发送以服务端当前状态为准。无法复核时禁止新派发。
- 停止生成只结束当前 Run grant，保留会话授权。撤回、改选普通审批档、关闭或归档会话、删除会话、关闭项目、有效目录或授权范围失效、应用退出均立即停止签发并收回相关在途资源；重新打开或恢复原设置不得复活授权。撤回与准入必须通过同一并发门控。拒绝新调用，取消在途 Run 和审批，递归收回子 grant、可控句柄、请求及子进程。已提交到操作系统或外部服务的操作按实际结果保存审计状态；普通 Shell 的未核实效果不自动生成任务级人工核验，显式高风险声明仍按 §5.7 处理。回执持久化失败时不可恢复已撤回的权限。
- 完全访问的确认、签发和 grant 构造只能由桌面应用受控装配能力完成。通用 Engine 入口、公开 Service、任意 scope、校验回调、手工构造的授权输入或旧回执不得单独签发授权；`tools` 包不得依赖 `agent` 或 `services` 反向取得能力。授权与撤回必须作为业务记录；Run 回执可用于审计，但不是当前权限来源，也不要求前端展示或轮询。不得记录凭据、文件内容、原始命令或 URL 参数作为授权证据。关闭或回滚功能须先撤回空闲和在途授权并保留历史结果。不支持平台及无法验证边界的运行必须拒绝启用。
- 只读附加工作区不属于会话级完全访问，不产生宿主写入、Shell、跨会话或其他会话权限；普通聊天完全访问 Run 仍保留显式只读附加根解析，但附加根本身不扩大授权。后台、自动化、目标、计划、对比和远程入口不得取得或继承附加根访问。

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
