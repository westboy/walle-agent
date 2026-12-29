# walle 应用日志与执行故障诊断设计

> 2026-12-22 · P0 日志主链路、P1 模块迁移与级别控制已接入。规范见[工程契约](../.rule/engineering-contract.md) §4.3、§5.3、§7、§10。

**定位一次失败**　展开“技术详情”，点击“复制诊断信息”。从“设置 → 日志与诊断 → 打开日志目录”进入系统文件管理器。用完整 `run_id` 搜索 `walle.log` 或解压后的历史归档。先看 `run.failed` 或 `run.persistence_failed`，再看 `observed_at`、`cause_kind`、脱敏后的根因错误文本和调用栈。默认使用本地时间与文本格式。完全访问的终态日志也保留这些脱敏诊断，不记录组件明细、原始工具参数与结果或未脱敏宿主信息；工具详情改由默认启用的本地诊断轨迹保存。旧版本未写入的日志或轨迹无法追补。

- [日志装配](../internal/app/logging.go)与[文件滚动](../internal/app/log_file.go)归应用实例管理。
- [Run 诊断](../internal/agent/run_logging.go)记录经敏感信息清理后的根因错误文本、错误链类型、受控原因和接收异常处的调用栈。
- [技术详情](../frontend/src/components/RunDiagnostics.vue)仅展示允许公开的错误码、阶段和诊断编号。

## 1. 一次失败要留下什么

用户从错误详情复制诊断编号，开发者只用这个编号就能在本机查到**哪次执行、哪个阶段、什么异常、当时的调用栈、终态是否写入成功**。无需打开完整轨迹，也无需用户提供聊天内容或模型请求。

首期以普通会话的两类 `run_error` 为验收样本，覆盖桌面端、`walle serve` 和 `walle run` 共用的执行路径。保留现有的错误分类、重试、审批、计费和恢复决策。日志留在本机，首期不接云端采集、不做日志检索服务、不新增数据库表。

### 1.1 已复现的问题

[Engine.runADK](../internal/agent/engine.go) 在分类后只打印 `code`、`stop_reason`、`failure_code`，打印时机还早于部分错误改写和终态提交。[错误分类器](../internal/provider/errors.go) 用 `Unwrap` 保留底层原因，但用户提示本身无法区分未知异常。

在 Windows 上用 Go overlay 临时接入 `adk.WithCallbacks`，使用仓库的临时 SQLite 测试环境、模拟 ChatModel 和真实 ADK Runner。每种故障各运行 12 次，结果一致。

| 注入点 | 回调层观察 | 引擎拿到的错误 | 当前消息记录 |
|---|---|---|---|
| ChatModel 的 `Stream` 直接返回错误 | ChatModel、Graph、Chain 各报告一次错误 | 在 `adk.event` 收到 `*compose.internalError` | 一条错误片段，包含模拟原文和节点路径 |
| 先返回一段正文，随后在 `Recv` 中报错 | Graph、Chain 报错，ChatModel 未报告 | 在 `model.stream.recv` 收到 `*fmt.wrapError` | 没有错误片段 |

两组都得到 `run_error / temporary_failure / internal`，数据库中的失败原因都是“模型服务暂时无法完成请求”。[流消费逻辑](../internal/agent/run_stream.go) 对两条路径的处理不同。[会话 Store](../frontend/src/stores/conversation.ts) 在终态清除流式对象，[助手消息](../frontend/src/components/AssistantMessage.vue) 查不到错误片段时会退回“生成失败”。这解释了信息如何丢失，无法据此认定历史会话的实际故障原因。

### 1.2 三类数据各自回答的问题

| 数据 | 用途 | 权威来源与边界 |
|---|---|---|
| 业务记录 | 发生了什么，能否继续，花费多少 | `runs`、任务、消息、证据和请求计量由现有 Repo 管理。日志写入结果不参与事务或决策 |
| 诊断轨迹 | 回看一次执行中已记录的事件 | [Recorder](../internal/trajectory/recorder.go) 默认订阅 `chat:event`，只接受显式诊断白名单；`delta/thinking` 和业务刷新通知不落库，工具详情仅对明确凭据脱敏，保留 90 天 |
| 应用日志 | 在哪里失败，如何关联同一执行 | Zap 输出经敏感信息清理的结构化字段。直接在执行边界记录，不转存事件流，不依赖前端订阅 |

诊断轨迹缺失或过期后仍可记录最小运行故障信息。关闭应用文件日志、删除归档、事件丢失均不改变业务查询。完全访问场景按 §4.3 保留脱敏终态诊断，不记录组件明细；其工具参数、结果和错误由本地诊断轨迹保存。

## 2. 技术选择与落点

| 决策 | 理由 |
|---|---|
| 业务日志使用 [Zap](https://pkg.go.dev/go.uber.org/zap) | `zap.New`、`zapcore.NewTee`、`With` 和 `AtomicLevel` 已覆盖多目标、上下文与动态级别。显式配置编码器与采样，终态不采样 |
| 运行观察使用 [Eino 的单次运行回调](https://github.com/cloudwego/eino/blob/v0.9.24/adk/call_option.go) 和现有流消费点 | 回调用来定位组件，流中途失败由调用 `Recv` 的代码观察。保留现有 Eino 重试、故障转移和模型请求计量 |
| 文件按 `zapcore.WriteSyncer` 与 `io.Closer` 接入 | 文件实现可独立替换。使用标准库受控写入器，两个候选库的取舍见 §5 |
| Wails 系统日志保持独立 | [Wails 应用选项](https://pkg.go.dev/github.com/wailsapp/wails/v3@v3.1.0/pkg/application#Options) 的 `Logger` 接收 `*slog.Logger`，只处理框架消息。首期不把未知框架消息、标准库 `log` 或所有 stderr 原样接入文件 |

[包结构规则](../.rule/package-structure.md) 要求优先使用现有包。首期由 `internal/app/logging.go` 组装输出、管理级别和关闭，`internal/agent/run_logging.go` 组织 Run 字段、阶段和错误诊断。通过 `EngineDeps` 注入实例级 `*zap.Logger`，未注入的测试可使用 `zap.NewNop()`。业务包不导入 `app`，不改进程全局 logger，不另写一套 Debug/Info/Error 门面。后续如确需独立公共包，先按包结构 §5 论证并登记。

```mermaid
flowchart LR
    Entry["GUI / serve / run"] --> App["internal/app · 持有日志资源"]
    App --> Engine["Engine · 每个 Run 绑定上下文"]
    Engine --> ADK["ADK 回调 · 组件观察"]
    Engine --> Read["迭代事件与读取流"]
    ADK --> Safe["固定事件名与允许字段"]
    Read --> Finish["分类、收尾和提交结果"]
    Finish --> Safe
    Finish --> Repo["原有 Repo / 业务事务"]
    Finish --> Bus["原有事件总线"]
    Safe --> Zap["Zap Core"]
    Zap --> Console["stderr · 开发控制台"]
    Zap --> File["本地文件 · 默认文本，可选 JSON Lines"]
```

图中箭头表示运行时数据流。Logger 在装配时注入，日志侧不反向调用 Repo、事件总线或模型。

## 3. 一条 Run 的记录方式

### 3.1 归属与字段

每次进入 `runADK` 绑定一份不可变子 Logger。使用局部变量及已有的 `runStreamConfig`、工具 `RunContext`、计量观察回调向下传递。显式传给异步工作者，收尾使用独立的 `finishCtx` 时仍保留同一份归属。禁止从前端当前会话、全局变量或“最后一次模型调用”推断上下文。

| 范围 | 字段及来源 |
|---|---|
| 公共 | 文本输出本地时间、级别、模块、源码位置、事件和具名字段。JSON 保留 `ts`（UTC RFC 3339 毫秒）、`level`、`logger`、`event`、`caller` 和 `schema_version` |
| Run | `run_id`、`conversation_id`、`message_id`、`source` 与实际执行一致。全长 `run_id` 即诊断编号。启动和准入前错误无 Run 时省略 |
| 业务关联 | 有可靠来源才附 `conversation_task_id`、`plan_id`、`plan_version`、`goal_id`。子执行用 `parent_run_id`，续作用 `continuation_of_run_id`，两者不混用 |
| 模型请求 | [已有计量边界](../internal/provider/usage_transport.go) 的 `logical_request_id`、`request_id`、`purpose`。重试重新派发使用新请求 ID。按程序内置模板识别 `model`，自定义值记作 `custom`，不记录端点和自定义供应商标识 |
| 工具 | 当前 Run 下的 `call_hash`（调用 ID 的 SHA-256 前 8 字节）、受控内置工具名、`effect`、`outcome`、`elapsed_ms`。依据[工具守卫](../internal/tools/guard.go)的实际执行结果；未完成批次附 `unfinished_tool_count` 与白名单内的 `unfinished_tools` |
| 故障 | `failure_phase`、`failure_code`、`stop_reason` 复用最终业务值。新增日志专用 `observed_at` 表示代码观察点，`error_type`、`cause_kind`、`stack` 与脱敏后的 `error` 提供诊断。操作证据失败附 `operation_stage` 与存在时的 `operation_id`；SQLite 异常附 `sqlite_code` 和固定的 `sqlite_kind`。缺失字段省略 |

通过 [UsageObservation](../internal/agent/usage_observation.go) 的已提交回调关联真实请求，区分登记、派发和回执，不能将一次回调计为一次调用。Provider 无需感知会话类型。模型重试沿用 Run ID，实际派发时换请求 ID。自动续作换 Run ID，沿用会话任务 ID。

### 3.2 事件归属与级别

| 事件 | 默认级别 | 唯一记录位置与时机 |
|---|---|---|
| `app.started`、`app.stopping` | INFO | App 组装成功、停止接单时。初始化失败用 `app.start_failed`，ERROR |
| `run.started` | INFO | 已认领并真正进入执行后。幂等回读不重复记录 |
| `model.attempt`、`eino.component_error` | DEBUG | 实际请求的状态变化、可识别组件的错误观察。保留元数据与脱敏后的根因错误文本 |
| `model.retry`、`model.failover` | WARN | 已决定重试或切换时，复用[重试](../internal/agent/model_retry.go)与[故障转移](../internal/agent/failover.go)逻辑 |
| `tool.finished` | DEBUG / WARN | 普通完成或用户拒绝用 DEBUG，可恢复的工具错误用 WARN。致命错误由 Run 统一记录堆栈 |
| `tool.unknown` | WARN | Eino 将未知调用作为未执行回执交给模型时记录。包含 `reason=unknown_tool`、`action=return_to_model`。可确定时附批次大小 `batch_size` 和从 1 开始的序号 `tool_index`。不记录原名和参数，完全访问模式不输出组件明细 |
| `run.finished`、`run.cancelled` | INFO | 正常结束或用户主动停止，终态提交成功后记录 |
| `snapshot.conflict` | INFO | Run 终态提交后，按 Run 汇总与写入回执不一致或无法核验的文件数 `file_count`。浏览历史不重复记录 |
| `snapshot.undo_blocked` | INFO | 撤销因预期冲突中止，仅记 `run_id`、`reason` 和本次请求的 `file_count`。具体路径只在当前会话提示，常规冲突不触发 Wails 绑定错误 |
| `run.failed` | WARN / ERROR | 已提交失败终态。额度、限流、预算等已知业务限制用 WARN，未预期故障用 ERROR |
| `run.persistence_failed` | ERROR | 终态写入失败或现有 `persistenceFailure` 直接返回时。保留先前故障分类和写入阶段，不声称终态已提交 |

每次进入执行后，引擎只提交一次终态或收尾失败日志，实际输出受级别和写入结果影响。组件回调、服务层和前端不重复记录同一失败堆栈。准备阶段拒绝请求时，由拒绝处记录 `run.prepare_failed`。正常取消、重试后成功和预期拒绝不制造 ERROR。

## 4. 让堆栈指向有用的位置

### 4.1 保留观察点和错误链

1. **在发现错误的分支标记位置。** `ev.Err` 对应 `adk.event`，`MessageStream.Recv()` 非 EOF 错误对应 `model.stream.recv`。当前循环也会把进度提交和正文写入错误存入 `streamErr`，要在赋值处分别标记 `progress.commit`、`message.flush`，不能在最后一个 `if streamErr != nil` 统一认定为网络问题。
2. **将观察点随错误传入现有失败出口。** 通过内部 `fail` 回调传递位置参数。错误对象继续传递，补充上下文用 `%w`，用 `errors.Is/As` 识别超时、取消、已有分类或底层类型。保留脱敏后的根因错误文本、异常类别和封装链类型，未知时标为 `unknown`，不解析 Eino 报错文本猜测节点。
3. **让最终业务值决定输出。** 在 `fail`、`cancelRun`、`persistenceFailure` 与成功路径共用的 Run 作用域内收集摘要，记录前完成已有的类别改写、取消分流和提交判断。若读取模型失败后写终态也失败，主事件为 `run.persistence_failed`，`observed_at=run.finish`，用 `prior_failure_code` 和 `prior_observed_at` 保留前因。原有业务错误返回及事件时序不由日志改变。
4. **限制回调职责。** 通过 `runner.Run(runCtx, msgs, adk.WithCallbacks(handler))` 按 Run 注册。仅在 DEBUG 观察允许的组件类别与错误类型，不保存入参、出参或节点原文。错误文本进入 Logger 前必须按 §4.3 清理，不得直接输出未脱敏错误。过滤 Graph、Chain 的同源包装错误，不在回调里判定终态。无需注册全局回调、复制模型输出流或额外消费 token。[Eino 的回调说明](https://github.com/cloudwego/eino/blob/v0.9.24/callbacks/doc.go)也明确了流内错误的观察限制。

### 4.2 调用位置与故障现场

- `caller` 表示日志调用位置。终态报告跳过统一的 `finish` 函数，指向引擎内相应收尾分支。原始故障定位还需结合观察点和调用栈。
- 对未预期的内部错误、持久化失败，在最靠近故障且由 walle 控制的分支采集一次 `runtime.Callers`。使用 `runtime.CallersFrames` 输出最多 16 帧，仅含函数、裁剪后的包内源码位置和行号。仅在需要的错误路径采集，正常 token、用户取消、额度和限流无栈。
- [Zap 的自动堆栈](https://pkg.go.dev/go.uber.org/zap#AddStacktrace)取自记录日志时的调用栈。首期关闭通用自动堆栈，避免覆盖观察点、重复输出和泄露构建机路径。当前标记 `stack_kind=observer`，仅记录接收处的帧。跨 goroutine 无法从接收端补出发送端调用栈。
- 不添加逐函数 `recover`。已有框架捕获的 panic 按相同规则提取安全帧，禁止直接输出 panic 值、整段 `debug.Stack()` 或所有 goroutine。进程级崩溃转储另行设计。

为避免只得到 `*fmt.wrapError`，按可判定的原因附加少量诊断字段，并记录经敏感信息清理后的底层错误文本。例如 `errors.Is(err, io.ErrUnexpectedEOF)` 可记 `cause_kind=unexpected_eof`，可识别的 JSON 语法错误可记 `cause_kind=json_syntax` 和字节偏移，可识别的数据库异常除数值码外保留脱敏后的根因文本。错误链类型仅保留最多 6 个，兼容 `errors.Join`；错误文本必须保留最接近根因的信息，不能被外层包装类型替代。[provider.StatusCode](../internal/provider/errors.go) 从 Eino OpenAI 适配器的 `APIError.HTTPStatusCode` 或实现 `StatusCode()` 的错误提取状态。只有 400–599 进入错误日志，无法判定时不记录默认值。以上诊断字段均不参与业务分类。

操作证据错误额外保留固定阶段（如 `operation_register`、`operation_finish`）和受控操作 ID；SQLite 主错误码映射为 `sqlite_busy`、`sqlite_constraint` 等固定类别。这些字段与 `cause_kind` 独立提取，因此 `cause_kind=operation_evidence` 不会遮住底层 `sqlite_code`。工具结束日志与组件观察日志也记录同一组经清理的字段和根因错误文本，避免 Eino 包装后只剩 `*fmt.wrapErrors`。

默认控制台的输出示例。执行事件使用短文案，异常帧独立成行。

```text
2026-12-15 07:55:58.875 ERROR [agent] agent/engine.go:1139 执行失败 run=d2bbe058 elapsed=14ms failure_code=internal observed_at=adk.event http_status=422 error="upstream request rejected: status 422" error_chain=*compose.internalError -> *openai.APIError
    at agent.(*Engine).runADK.func8 engine.go:1139
    at agent.(*runStream).consume run_stream.go:176
```

下面是启用 `WALLE_LOG_FORMAT=json` 后的一条文件记录示例，标识和行号均为演示值。

```json
{"schema_version":1,"ts":"2026-12-14T10:39:00.132Z","level":"error","logger":"agent","event":"run.failed","caller":"agent/engine.go:1100","run_id":"r-demo-02","conversation_id":"c-demo","message_id":"m-demo-02","source":"chat","failure_phase":"run_error","failure_code":"internal","stop_reason":"temporary_failure","observed_at":"model.stream.recv","error":"stream read failed: unexpected EOF","error_type":"*fmt.wrapError","cause_kind":"unexpected_eof","elapsed_ms":32018,"stack_kind":"observer","stack":["agent.(*runStream).consume agent/run_stream.go:206","agent.(*Engine).runADK agent/engine.go:1274"]}
```

### 4.3 敏感数据与诊断轨迹

字段在进入 Logger 之前按来源选择。文件与控制台共用同一份经敏感信息清理的字段，DEBUG 不得绕过清理或扩大完全访问的组件明细。

| 允许 | 排除或替代 |
|---|---|
| 固定事件名、代码定义的枚举、布尔值、耗时、受控生成的业务 ID | 用户输入、会话标题、消息、提示词、思考内容、模型响应、附件名与正文 |
| 已知错误类型、允许的哨兵类别、确定的 HTTP/SQLite 状态码、脱敏后的根因错误文本和错误链 | 未清理的 `err.Error()`、直接使用 `zap.Error(err)` 记录原始错误、`zap.Any` 序列化整个对象、请求头、密钥、URL 和响应体 |
| 内置模型与工具的受控标识、受控源码位置 | 自定义模型或工具名、外部调用 ID 等自由文本默认省略或用固定类别。工作区、主目录、绝对/相对路径、命令、参数和工具输出均不进入应用日志；错误文本中包含这些内容时必须先脱敏、截断或替换为固定类别 |
| 普通 Run 的脱敏诊断 | 完全访问终态也保留脱敏根因文本、错误链、观察点、原因类别和调用栈；不记录组件明细、原始参数/结果或未脱敏宿主信息 |

`OmitDiagnostics` 是进程内轨迹标志，只用于附加根文件内容、临时 UI 通知等显式保护场景；完全访问不再设置该标志。文件日志不订阅原始事件，也不借用 DEBUG 扩大组件明细。完全访问终态仍输出脱敏根因、错误链、观察点和调用栈，供本机排障。[会话级完全访问设计](full-access-design.md)中的授权回执和撤回证据仍由原路径记录。数据目录占用等错误按工程契约 §5.3 向本机用户显示实际目录，应用日志记录脱敏后的根因文本，但不记录实际目录。

诊断轨迹与应用日志分离。Recorder 默认在本地保存通过显式白名单的事件载荷；`delta/thinking` 及已有业务表承载的刷新通知不进入轨迹，未知事件默认拒绝。工具调用可保留参数、结果、退出码、耗时与 stderr；只替换 API Key、Token、Authorization、密码、Cookie、私钥和 URL 凭据，不洗掉普通命令、路径、退出码或错误正文。轨迹保留 90 天，启动时按每批最多 500 条清理过期记录，不上传，也不写入 `walle.log`。历史瞬时轨迹与精确重复 raw thinking 只能通过显式维护命令 dry-run/备份后清理。Zap 的字段限制不会自动保护轨迹数据，因此 Recorder 必须在序列化前统一脱敏，查询旧记录时再次清理。

## 5. 文件输出和应用生命周期

### 5.1 当前配置

| 项目 | 默认值与语义 |
|---|---|
| 目录 | `db.DataDir()/logs/walle.log`。新目录和文件请求 0700 与 0600 权限，Windows 沿用数据目录的继承权限，不接受前端任意路径 |
| 文件格式 | 启动时读取 `WALLE_LOG_FORMAT`。默认 `text`，本地时间、固定事件名、完整关联标识和 `key=value` 字段，堆栈逐行输出。`json` 保持每条一行、UTC 时间与结构化数组。其他值回退到文本并发出一次 WARN |
| 级别 | 默认 DEBUG，便于本机直接定位异常。`WALLE_LOG_LEVEL` 支持 debug/info/warn/error，非法值回退 INFO，启动时只告警一次 |
| 目标 | 文件默认启用，`WALLE_LOG_FILE=0` 关闭。开发控制台和 CLI 诊断走 stderr。`walle run` 的 stdout 仅保留回答正文 |
| 滚动 | 单文件 20 MiB，最多 5 份备份，最长 7 天，gzip。按大小滚动，在轮换或重新打开时清理，未运行时不保证按时删除。容量估算不当作严格磁盘配额 |
| 运行时切换 | 设置 → 日志与诊断 → 应用日志级别。使用实例级 `zap.AtomicLevel`，仅影响当前进程后续输出，不开放 HTTP 管理端口 |

[设置页](../frontend/src/components/settings/SettingsTrajectory.vue)通过生成的 [TrajectoryService](../internal/services/trajectory_service.go) 绑定读写当前级别。打开设置时读取当前值，后端确认后再切换选项，失败时保持先前级别。应用重启时重新读环境变量，未指定时恢复 DEBUG。界面只调整日志阈值，不能开启已关闭的文件写入；执行详情由应用默认记录，不提供轨迹开关。

Eino 的组件错误在发生时检查当前级别，支持长任务中途启用 DEBUG。完全访问终态保留脱敏诊断，组件明细仍不记录。已过滤的历史事件不会补写。

[文本输出](../internal/app/log_text.go)复用 [Zap ConsoleEncoder](https://github.com/uber-go/zap/blob/v1.27.0/zapcore/console_encoder.go) 处理表头，在文本分支单独格式化附加字段。控制台把 Run ID 和请求 ID 缩为前八位有效字符，不重复会话、消息和逻辑请求标识。仅在可交互终端开启 DEBUG 时着色，非空 `NO_COLOR` 或 `TERM=dumb` 可禁用。文件及重定向输出无颜色码。业务层继续使用固定事件名与经敏感信息清理的字段。

切换文件格式时，写入器按既有日志首字节识别格式，非空且不同才先执行一次普通轮转。旧版逐行 JSON 在首次切到默认文本时也会归档。归档文件名仍使用 UTC，数量和保留策略不变。

### 5.2 装配与关闭

**启动。** [storage.Open](../internal/storage/db.go) 先取得独占锁，执行 SQLite 初始化和迁移。创建 `logs` 目录的职责已从 `openSQLite` 移到 [app.New](../internal/app/app.go) 的 `storage.Open()` 成功之后、`recoverInterrupted` 之前。之前的错误由入口接收，按现有 CLI 错误或桌面启动对话框展示。未持锁的进程不创建、轮转或清理日志文件。

**运行。** 应用实例持有一个文件写入器，子 Logger 共享。首期使用同步低频写入，不在逐 token、SQLite 写事务或持有业务锁时做文件 I/O。文件不可用时保留经清理的 stderr 输出，给当前进程记录一次降级状态。Zap 自身的 `ErrorOutput` 只触发固定的降级提示，避免递归记录；文件错误进入日志前须按 §4.3 脱敏。日志失败不重试模型、不改变 Run 结果。同步压缩可能受慢盘影响，需通过大文件与长任务测量评估延迟。

**停机。** 使用现有 `App.runShutdown`。先停止接单、取消并等待执行者，排空轨迹和事件桥。最后一条停机日志之后，在文件出口内串行完成停止接收、等待已进入的写入、`Sync`、`Close` 和归档收尾，再调用 `db.Close()` 关闭 SQLite 并释放目录锁。迟到的 Logger 引用不能重新打开文件。初始化中途失败也走同一关闭路径。外层 `Shutdown(ctx)` 等待超时只结束等待，资源继续归实际收尾者持有。已解锁后的错误仅走入口呈现。

### 5.3 滚动库选择和发布条件

最初考虑的 [Lumberjack v2](https://github.com/natefinch/lumberjack/blob/v2.2.1/lumberjack.go) 可按大小轮转，但 `Close` 只关当前文件，未等待后台压缩、清理结束。用 [zapcore.AddSync](https://pkg.go.dev/go.uber.org/zap/zapcore#AddSync) 包装缺少 `Sync` 的 Writer 也只会得到空操作。进程重开同一目录时，无法据此证明旧写入者已经退出。

另一个候选是 [Timberjack](https://github.com/DeRuina/timberjack/blob/v1.4.11/timberjack.go)。它实现 `Sync`，关闭时等待后台任务，但关闭后再次写入会临时重开文件。因此 App 只向 Zap 暴露一个具有明确关闭状态的文件出口。写入和关闭使用同一互斥边界，关闭后拒绝写入。目录锁保护进程间独占，出口负责旧引用的进程内生命周期，两者缺一不可。

最终两种候选库均未引入。Timberjack 在部分归档错误路径直接向 stderr 写入含路径的错误，无法由 Zap 统一限制。当前使用 Go 标准库 `os.Root`、`compress/gzip` 和一个受互斥锁保护的文件写入器，仅操作私有目录的固定文件名。通过 `WriteAt` 维护偏移，避免 Windows 追加句柄不能截断的问题。发布完整 gzip 后再截断活动文件，归档命名为 `walle.log.<UTC 时间戳>.gz`。启动时清理符合归档命名的未完成压缩包。异常退出若恰好发生于发布归档和截断之间，可能保留重复行，日志不能用作计量。

## 6. 用户如何提供一次可定位的故障

首期沿用[助手回复的错误框](../frontend/src/components/AssistantMessage.vue)。默认只给原因与可操作建议。展开后的示意如下。

```text
执行失败
本轮执行遇到内部错误。

▾ 技术详情
  错误代码    internal
  执行阶段    智能体执行
  诊断编号    8cf14cc3…59adc4a      [复制诊断信息]

  已暂停      已完成 1/3 项          [继续执行]
```

- 展示使用已有 [MessageDTO](../internal/services/chat_service.go) 的 `runId`、`failureCode` 和 [ErrorPayload](../internal/events/stream_event.go) 的安全提示。编号只在界面缩写，复制内容限完整 Run ID、受控错误码和已知的安全阶段。缺少 Run 的旧消息不猜编号，不显示空详情。继续入口仍由任务恢复投影决定。
- [会话 Store](../frontend/src/stores/conversation.ts) 清理流对象前把安全字段合并到匹配消息，重开会话按服务端消息重建。需要更多信息时，按需通过前端 API 调用 [GetRunDetail](../internal/services/run_result_service.go)，同时传会话和 Run ID，切换会话后丢弃迟到结果。只展示能映射为公开文案的阶段，未知阶段省略。
- 对新错误统一生成一份安全提示，供需要的错误片段、终态原因和事件使用。去掉直接复制 `ev.Err.Error()` 或持久化异常原文的路径。旧库保留原记录，消息接口对旧 `PartError` 也只返回允许公开的内容。错误框不依赖原始消息片段，不把原始 `failureReason`、堆栈或用户输入带入剪贴板。

### 6.1 打开日志目录

[日志与诊断设置](../frontend/src/components/settings/SettingsTrajectory.vue)保留应用日志级别和“日志文件”两项。点击“打开日志目录”时，前端通过生成的绑定调用 [TrajectoryService.OpenLogDirectory](../internal/services/trajectory_service.go)，无需选择会话。

- 应用装配时绑定规范化数据目录下的 `logs` 子目录。服务不接收前端路径或启动参数。只打开已有目录，缺失、被替换为文件或不可访问时提示失败，不自动创建或改变日志配置。
- 复用[系统文件管理器启动逻辑](../internal/services/file_service_open.go)，按平台打开资源管理器、Finder 或默认文件管理器。操作受应用停机门控约束。
- 文件输出关闭时，已有的日志目录仍可打开。查看文件和解压历史归档由本机工具完成。应用不向前端提供日志文件内容，不改变日志保留策略。

**排查顺序**　按完整 `run_id` 查找活动文件和归档中的终态记录。先看 `observed_at`、`cause_kind` 和脱敏后的根因错误文本，再看同一执行的模型切换、请求或工具事件。若为 `run.persistence_failed`，先核对终态是否已写入。没有日志时用已授权的 Run 详情与业务记录核实，不自动重放操作。

## 7. 实施顺序与回退

| 阶段 | 可独立交付的改动 | 完成条件 |
|---|---|---|
| P0.1 故障复现 | 把 §1.1 两个样本加入 `internal/agent` 测试。先固定错误链、现有分类和收尾语义，增加目标字段与隐私断言 | 能稳定区分两条路径，保留业务契约 |
| P0.2 统一入口 | `internal/app` 装配 Zap，接入 GUI 与 CLI。把日志目录创建移出 SQLite 初始化。验证 §5.3 后再启用文件输出 | 单进程持锁，失败可降级，CLI stdout 不受污染 |
| P0.3 Run 诊断 | 改造 `engine.go`、`run_stream.go`、模型重试和工具守卫，按 Run 接入 Eino，统一失败摘要和异常栈 | 同一失败一条终态记录，可区分来源，用户中止无噪声 |
| P0.4 技术详情 | 消息错误安全投影、终态展示和复制诊断编号，覆盖历史会话 | 原生窗口中可由编号定位相应脱敏记录 |
| P1 模块迁移 | 分批迁移 App、存储、任务、Goal、Plan、事件总线、轨迹、MCP、远程、RAG 等剩余日志。清理路径、标题、动态工具名并脱敏裸错误。接入本地级别控制 | 按模块核查输出，保留必要的启动及 CLI 提示。框架日志仅在能安全映射时接入 |

基线中 `main.go`、`cmd` 和 `internal` 的非测试 Go 文件共有 49 处 `log.Printf`，分布于 20 个文件。P1 处理了剩余 24 处直接调用和远程模块的 8 处间接调用。生产代码不再使用标准库 `log.Printf`。启动失败的本机用户提示和 CLI 命令输出保持独立，不将第三方 SDK 或框架的日志整段转存。

- 任务、计划、目标、知识库、MCP、远程和轨迹模块按实例注入 Logger。外部服务异常只记录固定事件、业务标识与类型，不输出 Webhook 地址、服务显示名、远程消息或返回正文。
- 存储只统计本次成功提交的迁移数。应用取得目录锁并装配日志后统一报告。凭据存储不记录成功消息。
- 事件总线发布时只计数，在应用收尾时汇总 `chat:event` 的丢弃投递数。慢订阅者不会让每条流事件都触发文件写入。

**回退**　排障时先降低级别或关闭文件输出。回调可单独从 Runner 选项移除，不动流消费和模型调用。版本回退无需数据迁移，保留错误转述、脱敏与数据目录锁。新增服务签名时按工程契约 §6.2 重新生成 Wails 绑定，不手工维护生成文件。

## 8. 验收与证据

### 8.1 选型阶段验证

2026-12-14，Windows amd64，Go 1.26。以下试验使用临时覆盖文件或独立 Go 模块，未修改根模块依赖。

| 试验 | 观察结果与局限 |
|---|---|
| Eino v0.9.24 的两类故障 | §1.1 共 24 次注入。两类错误都能用 `errors.Is` 找到原始原因，普通日志均相同。回调次数是该样本的实测结果，不作为 SDK 稳定契约 |
| Zap v1.27.0 + Timberjack v1.4.11 | 原始 Writer 在 5 次关闭后写入试验中均接受写入。加入文件出口关闭边界，重复 5 轮，每轮 4 个并发写入者，阈值临时降至 1 MiB，得到 2 份 gzip 归档。每轮可读回 362 条 JSON 记录，包含级别切换和重开标记。关闭后写入被拒绝 |
| 选型范围 | 此处只比较组件行为。正式实现采用独立的标准库文件写入器，以下验收记录与选型试验分开 |

### 8.2 实施回归（2026-12-14）

- [引擎测试](../internal/agent/run_logging_test.go)覆盖两种模型错误、用户取消、错误链与脱敏根因文本、完全访问脱敏终态诊断、收尾写入失败和前因保留。内部错误保留 `errors.Is` 能力，外部提示通过 `RunResult.PublicError` 转述。
- [文件测试](../internal/app/logging_test.go)在 Windows 验证 4 个并发写入者、跨归档逐行解压、100 条记录不重不漏、5 份备份和过期清理、拒绝迟到写入、关闭文件输出及目录不可用降级。
- [CLI 集成测试](../cmd/walle/logging_test.go)分别在文本与 JSON 模式下调用模拟服务，验证回答正文、401、完整 Run ID 关联与敏感标记隔离。另用模拟的 HTTP 422 确认控制台能看到错误链和多行堆栈。[格式测试](../internal/app/logging_test.go)覆盖控制台精简、输出隔离、级别着色、格式切换和旧日志轮转。
- [消息测试](../internal/services/chat_e2e_test.go)验证旧错误原文不会随会话重载返回，原库记录不改写。[前端测试](../frontend/src/components/MessageList.test.ts)覆盖无编号历史消息、暂停入口共存、复制完整编号和允许的错误码。复制操作使用模拟剪贴板。
- [日志测试](../internal/app/logging_test.go)覆盖当前进程切级、其他实例隔离、重开恢复、停机拒绝更新和慢订阅者汇总。[远程模块测试](../internal/remote/manager_test.go)通过本地模拟服务检查错误回推不携带外部内容。另有[前端设置测试](../frontend/src/composables/useSessionLogLevel.test.ts)覆盖失败重试和重复提交。
- Windows 原生隔离窗口使用本机模拟模型。展开技术详情可见错误代码、执行阶段与诊断编号，点击复制后得到成功提示。将 INFO 切到 DEBUG 并重新打开设置，仍显示 DEBUG。第一轮恢复时产生 12 条模型请求状态变化和 3 条工具记录，另一任务的继续按钮暂时禁用。切回 INFO 后恢复第二轮，没有 DEBUG 记录。两轮保留各自的原执行关联，最终均已完成。
- 2026-12-15 在 Windows 隔离实例中验证。失败回复保留错误代码、可读阶段、诊断编号与复制按钮。在“数据与轨迹”点击“打开日志目录”，资源管理器定位到包含中文与空格的自定义数据目录下的 `logs` 文件夹，目录内可见 `walle.log`。[服务测试](../internal/services/trajectory_service_test.go)覆盖实例路径固定、缺失目录、同名文件、打开失败和停机拒绝。
- 待补真实慢盘与磁盘满场景的性能和降级验证。当前环境未启用 Go 竞态检测。

### 8.3 主链路验收清单

| 场景 | 通过标准 |
|---|---|
| 模型启动失败、流半途失败、正常 EOF、进度写入失败 | 前两者可按观察点区分，保留原有错误链，EOF 不报错，进度失败不归入模型网络异常 |
| 取消、超时、重试、切换模型、未知操作结果 | 用户停止没有 ERROR 堆栈。重试后成功没有失败终态。实际请求归属可核实，工具无额外执行，核验入口不变 |
| 收尾失败与并发 | 注入 `Finish` 失败时只有收尾失败记录。并发会话、对比、子智能体与续作不串号，重复请求不重复记录启动 |
| 隐私 | 使用合成标记覆盖密钥、路径、请求头、提示词、模型错误、工具输出和附件。扫描控制台、库自身 stderr、活动文件、归档、轨迹与用户错误详情。完全访问和 DEBUG 组合下也无未脱敏原文、无秘密和宿主细节；所有 Run 均保留可定位的脱敏根因文本 |
| 文件不可写、磁盘满、轮转、重启 | 日志失败不阻断可正常工作的数据库和 Run。旧进程停止写入后才释放目录锁，第二进程未持锁时无文件副作用，关闭超时、反复初始化与失败回滚均有覆盖 |
| 诊断独立与界面 | 分别切换轨迹和文件日志。Windows 原生程序验证复制、重开、多轮错误和暂停恢复，CLI 验证 stdout 和退出码。业务用量、进度、证据和恢复资格相同 |
| 资源与性能 | 同一模拟长流对比关闭日志、INFO、DEBUG，记录首响应、总耗时、分配量及文件增长。日志量随调用和终态增长，不随 token 数增长。验证无额外流读取和后台资源泄漏 |

实施时按工程契约 §8、§9 执行相关单元、集成、Windows 原生验收与构建检查。平台相关变更补跨平台构建。验收记录区分模拟、后台与原生界面结果。
