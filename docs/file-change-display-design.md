# 执行过程文件变更展示设计

> 状态：已实施 · 2026-12-25。
>
> 目标：让用户在 Agent 实际修改文件后立即看到变更卡片，而不是等到整轮回答结束。方案复用现有 `run_files` 快照、逐文件 Diff、右侧变更审阅和撤销能力，不新建第二套文件结果状态机。
>
> 规则依据：[工程契约 §5.6](../.rule/engineering-contract.md#56-右侧工作区与来源审阅must)、[§5.7](../.rule/engineering-contract.md#57-会话任务单-run-推进与失败归属must)、[§5.8](../.rule/engineering-contract.md#58-对话进度与工具批次must)、[§6](../.rule/engineering-contract.md#6-事件契约前后端宪法)、[§8.7](../.rule/engineering-contract.md#87-界面改动的一致性与闭环must)、[§10](../.rule/engineering-contract.md#10-安全红线契约)。
>
> 相关设计：[工作区设计](workspace-design.md#34-文件变更与预览)、[对话进度设计](conversation-progress-design.md)、[执行概览统一设计](execution-overview-design.md)、[UI 设计规范](ui-design-spec.md)。

## 1. 结论

当前仓库已经具备较强的文件结果底座：

- `file_write` 成功后会把本轮累计差异写入 `run_files`。
- `RunResultService.GetRunOutputs` 能返回文件清单、差异状态、增删行数和撤销状态。
- `ReadRunDiff` 能按会话、Run 和路径分页读取历史快照 Diff。
- 右侧 `WorkspaceDiffPanel` 已支持本轮快照、本轮文件实时 Git 差异和全部实时变更。
- `UndoRunFiles` 已支持 Run 结束后的单文件或整轮撤销，并保留写后冲突保护。

当前主要缺口是：**这些结果主要在助手消息结束后加载**。执行过程中，用户只能看到“写入文件”工具行，无法立即知道具体改了什么。

本设计采用 additive 方案：

1. 新增一个只用于界面刷新的 `run_file_changed` 事件。
2. 文件工具在真实写入成功并尝试登记 `run_files` 后发布该事件。
3. 前端在执行过程中渲染可展开的 `FileChangeGroup` / `FileChangeCard`，同时让现有 `MessageOutputs` 实时更新。
4. Diff 正文仍然按需通过 `ReadRunDiff` 读取，事件不携带文件内容。
5. Run 结束后以 `GetRunOutputs` 做权威对账，继续复用现有撤销和右侧审阅能力。

## 2. 范围与非目标

### 2.1 本期范围

- 主工作区内 `file_write` 的新增、修改、局部替换和追加。
- `document_render` 生成的工作区文件，以“已生成”卡片展示，不伪造文本 Diff。
- 单文件重复写入的本轮累计展示。
- 执行过程中即时展示、展开 Diff、打开当前文件、跳转右侧变更审阅。
- Run 结束后的撤销入口和冲突状态。
- 事件丢失、重复、乱序、记录失败和旧版本兼容。

### 2.2 非目标

- 不推断 Shell、插件、格式化器或用户手工修改的文件归属。
- 不把实时 Git 差异冒充本轮快照。
- 不在运行中开放撤销；现有撤销服务只接受已结束 Run。
- 不自动回滚已写入文件。
- 不新增数据库表、字段、迁移或第三方 Diff 依赖。
- 不在本期实现原生 Patch 文件导出；完整审阅先复用右侧变更面板。

## 3. 用户体验

### 3.1 两层展示

#### 第一层：执行过程中的紧凑变更组

在包含成功 `file_write` 的工具批次下方显示紧凑变更；同一执行组内有多个文件时，先收成一条可展开摘要：

```text
✓ 已修改 3 个文件                         本轮累计 +42 -13
```

- 摘要默认折叠，点击后按原顺序展开单文件卡片；只有一个文件时直接显示该文件卡片，不额外增加一层摘要。
- 卡片只在该路径真实写入成功后出现，不在模型提出写入请求时出现。
- 同一路径再次写入时更新原卡片，不重复追加，也不把多次增量简单相加；该路径对应的全部工具调用归属一并保留，后续重复写入不再显示为工具行。
- 增删行数来自 `run_files` 的本轮首次基线到最新成功写入的净差异。
- 运行中不显示“撤销”，仅对已登记且存在文本差异（`added`/`modified`）的条目显示“结束后可撤销”的说明；未登记与内容未变化等无撤销资格条目不做撤销承诺。
- 摘要与逐文件卡片不重复状态：全部为新增或全部为修改时，摘要表达一次状态，展开后的卡片只保留文件名、目录、增删与可执行动作；混合状态仍逐文件保留真实标签。

#### 第二层：消息底部的本轮变更汇总

现有 `MessageOutputs` 在执行过程中开始显示，并随文件事件更新：

```text
本轮文件变更 · 3 个文件                     +42 -13
├─ src/agent/engine.go                     +18 -6
├─ frontend/src/App.vue                   +21 -5
└─ docs/design.md                          +3 -2
[查看变更]
```

- 明细在运行中、刚跑完与刷新重开历史时统一默认折叠，避免长任务刷屏；用户手动展开后不被运行状态切换收回，汇总行和“查看变更”始终可见。
- 内容未变化（`unchanged`）不计入底部变更条数也不在底部平铺（避免重写 20 个未改文件报“已写入 20 个文件”）；行内仍保留单条“内容未变化”轻量状态与“打开文件”。
- Run 结束后沿用现有完整交互，包括单文件撤销和整轮撤销。
- 汇总只在所有条目都有可靠统计时显示总增删数；任一文件缺统计时只显示文件数。

### 3.2 状态与文案

| 实际状态 | 卡片文案 | 可用动作 |
| --- | --- | --- |
| 新增 | `已新增 path` | 查看差异、打开文件、在变更中查看 |
| 修改 | `已修改 path` | 查看差异、打开文件、在变更中查看 |
| 内容未变化 | `path 内容未变化` | 打开文件 |
| 二进制 | `二进制文件，不提供文本差异` | 打开文件 |
| 超限 | `文件超过快照大小限制` | 打开文件 |
| 差异被排除 | `本轮未保存差异，可打开当前文件核对` | 打开文件 |
| 写入成功但登记失败 | 行内「文件已写入，但变更记录暂不可用」（无黄框的中性行）；消息底部唯一一条黄色降级汇总集中列出路径与一句「文件内容不受影响，本次会话暂不提供差异和撤销。」 | 打开文件；不提供 Diff、撤销或「结束后可撤销」 |
| 写入失败、未执行、结果未知 | 不生成文件变更卡 | 由工具行展示真实状态 |
| 已撤销 | `已撤销` | 历史差异仍保留 |
| 写后冲突 | 行内标签「文件已变化」，展开差异时提示「写入后文件又被修改，不能撤销。下方为当时记录的差异。」 | 查看历史差异、打开当前文件 |

行内卡的状态标题已表达含义时不追加逐字重复的副标题（`unchanged`、二进制、超限、未登记均不再配重复副标题；`diverged` 保留说明合并失败原因）。未登记的降级解释只由底部汇总展示一次（多文件也不逐个重复说明句），底部汇总在仅有未登记文件、无持久文件记录时同样渲染。

### 3.3 Diff 展开

- 默认只显示摘要，不预取 Diff 正文。
- 点击“查看差异”后复用现有 `DiffBody`、`parseDiff`、`highlightDiffLine` 和 `useDiffPage`。
- 成功 `file_write` 的工具调用展开时，直接按调用参数中的工作区相对路径读取本轮快照 Diff；实时参数可用时不等待诊断轨迹，也不再展示原始参数与写入回执。该路径是实时文件事件缺失或历史调用回退时的补充，不替代 `run_files` 事实来源。
- 首屏读取 500 行，后续按 offset 分页；版本变化时提示刷新，不拼接不同版本内容。
- 超长 Diff 在自身容器内滚动，不撑开整个消息。
- “在变更中查看”复用 `workspaceStore.openRunDiff(runId, path)`。

### 3.4 撤销

- 执行中隐藏撤销按钮，避免用户误以为可以撤回仍在继续写入的文件。
- Run 结束后复用 `UndoRunFiles` 和 `FileUndoDialog`。
- 只撤销有可信快照的 `file_write` 记录；Shell、插件和 `document_render` 不在文件撤销范围内。
- 写后文件发生变化时继续显示现有冲突原因，不把历史 Diff 当作当前文件内容。

## 4. 信息架构与组件职责

| 组件 | 职责 |
| --- | --- |
| `FileChangeCard.vue`（新增） | 单文件摘要、状态文案、按需 Diff、打开文件和跳转变更 |
| `FileChangeGroup.vue`（新增） | 同一执行组多个文件变更的默认折叠摘要与展开列表 |
| `MessageProgress.vue` | 在成功文件写入所属工具批次后插入变更组或单文件卡片，并按全部调用归属去重 |
| `ProgressToolGroup.vue` | 提供批次、调用和展开状态；普通工具保留参数/结果/错误详情，成功 `file_write` 直接按路径展示本轮快照 Diff |
| `MessageOutputs.vue` | 执行中及终态的本轮文件汇总，复用现有撤销入口 |
| `AssistantMessage.vue` | Run 开始时加载输出，终态强制对账，并向消息组件传递运行状态 |
| `useMessageOutputsStore` | 接收实时事件、按路径更新、防抖刷新、终态权威对账 |
| `WorkspaceDiffPanel.vue` | 继续承担完整历史/实时变更审阅，不改变既有范围切换 |
| `DiffBody.vue` | 继续承担统一 Diff 解析、高亮和分页展示 |

紧凑卡片和底部汇总共享同一个文件摘要模型，但展示密度不同。不得为两处分别实现状态推导。

## 5. 数据来源与事实边界

### 5.1 权威来源

按优先级从高到低：

1. `GetRunOutputs` 返回的持久 `run_files` 记录。
2. `run_file_changed` 事件中的轻量摘要，仅用于运行中即时展示和触发刷新。
3. 工具行状态，仅用于说明执行成功、失败、未执行或未知，不用于推导文件差异。

事件不是操作结果、任务完成、撤销资格或实时 Git 状态的事实来源。

### 5.2 累计差异

`run_files` 按 `run_id + workspace_path + relative_path + source` 去重，保存本轮首次写入前到末次成功写入后的净差异。因此：

- 同一路径多次写入只保留一张卡片。
- 后一次事件替换前一次摘要和增删统计。
- 不得把每次调用的 `added/removed` 累加。
- `excluded`（包括 rebase 归因）和外部格式化漂移等不能归因给本轮的差异继续排除，不把当前 Git 内容写回历史快照。

### 5.3 运行中与终态

- 运行中：事件驱动即时更新，`GetRunOutputs` 作为周期性和终态对账手段。
- 终态：必须强制重新读取 `GetRunOutputs`，以持久记录覆盖事件缓存。
- 重启后：只恢复持久记录，不恢复未登记的临时事件卡片。

## 6. 事件契约

### 6.1 新增事件

在 `internal/events/stream_event.go` 兼容新增：

```go
EventRunFileChanged EventType = "run_file_changed"
```

Payload 只包含安全摘要，不包含 Diff 正文、原文、工具参数或宿主绝对路径：

```go
type RunFileChangedPayload struct {
    Path     string `json:"path"`
    Source   string `json:"source"`     // file_write / document_render
    State    string `json:"state"`      // 现有 diffState；unrecorded 表示登记失败
    Added    int    `json:"added"`
    Removed  int    `json:"removed"`
    Recorded bool   `json:"recorded"`   // run_files 是否登记成功
    BatchID  string `json:"batchId,omitempty"`
    CallID   string `json:"callId,omitempty"`
}
```

会话、消息、Run 和段身份复用 `StreamEvent` 信封。示例：

```json
{
  "conversationId": "conversation-1",
  "messageId": "message-1",
  "runId": "run-1",
  "runSegmentId": "run-1:segment-2",
  "type": "run_file_changed",
  "seq": 82,
  "payload": {
    "path": "src/agent/engine.go",
    "source": "file_write",
    "state": "modified",
    "added": 18,
    "removed": 6,
    "recorded": true,
    "batchId": "batch-8",
    "callId": "call-12"
  }
}
```

### 6.2 发布时机

满足以下条件才发布：

1. 文件工具已返回可信的真实写入成功回执。
2. 目标位于主工作区内，使用规范化相对路径。
3. 已完成 `run_files` 登记尝试。
4. 不发布项目外宿主路径、只读附加根或原始文件内容。

登记成功时 `recorded=true`；登记失败时 `recorded=false`、`state=unrecorded`，用于显示诚实的降级提示。发布动作是展示通知，不得阻塞、重试或改变工具业务结果。

### 6.3 诊断隔离

`run_file_changed` 必须加入 diagnostics omission 列表：

- 不写入 `run_events` 或诊断轨迹。
- 不记录 Diff、原文、哈希、工具参数或宿主路径。
- 事件只经 `eventbus` 发布，遵守工程契约 §6.1。

### 6.4 丢失与兼容

- 事件可丢失、重复或乱序，前端必须按会话、消息、Run、路径和 `Seq` 隔离。
- 旧后端没有该事件时，前端忽略未知类型，Run 结束后的现有 `MessageOutputs` 仍可用。
- 新前端收到事件后仍以 `GetRunOutputs` 为最终依据。

## 7. 后端设计

### 7.1 `tools.RunContext` 增加展示回调

在现有 `RunContext` 增加仅用于展示的回调，不进入准入、审批或任务状态判断：

```go
type RunFileChange struct {
    Path     string
    Source   string
    State    string
    Added    int
    Removed  int
    Recorded bool
    BatchID  string
    CallID   string
}

// NotifyRunFileChanged 只通知界面刷新；失败不得影响文件写入结果。
NotifyRunFileChanged func(RunFileChange)
```

`Engine.configureRunContext` 完成既有上下文装配后，由 `runADK` 将回调连接到既有 `publish` 闭包。回调内只构造 `events.RunFileChangedPayload` 并发布 `EventRunFileChanged`。

### 7.2 `file_write`

在现有 `recordFile` 调用之后：

- 登记成功：发送 `recorded=true`，携带 `patch.State`、`Added`、`Removed`。
- 登记失败：发送 `recorded=false`、`state=unrecorded`，不携带不可靠统计。
- 仅主工作区相对路径发送通知；宿主外部路径不发送。
- 通过 `ProgressCallIdentityFromContext` 取得 `BatchID` 和 `CallID`，供前端定位紧凑卡片。
- 通知失败不返回错误，不改变现有工具输出。

不得在模型请求阶段、写前拒绝、已知失败或结果未知时发送“已修改”事件。

### 7.3 `document_render`

`document_render` 已在 `finishCommitted` 登记 `RunFile`。复用同一通知回调：

- 主工作区文件显示“已生成”卡片。
- 二进制 Office/PDF/PPTX 不显示文本 Diff。
- 仍沿用现有交付物打开、另存和定位能力。

### 7.4 服务与存储

本期不需要新增 Wails Service 方法或数据库迁移：

- `GetRunOutputs(conversationID, runID)`：运行中刷新和终态对账。
- `ReadRunDiff(conversationID, runID, path, offset, limit)`：展开时按需读取。
- `UndoRunFiles(conversationID, runID, paths)`：Run 结束后撤销。

`GetRunOutputs` 已能读取活动 Run；运行中 `canUndoRun` 为 false，因此不会错误开放撤销。若后续性能测量表明全量刷新过重，再增加只返回文件摘要的轻量查询，不在本期提前扩展接口。

## 8. 前端设计

### 8.1 事件入口

`conversation.ts` 在通用 `switch` 前处理 `run_file_changed`：

1. 校验会话、消息和 Run 归属。
2. 按消息维护 `lastFileEventSeq`，丢弃重复和旧事件。
3. 将安全摘要交给 `useMessageOutputsStore.applyLiveChange`。
4. 安排一次防抖刷新；不在每次事件都调用全量接口。

兼容回退：`messageProgress` 快照中出现新的 `succeeded + file_write` 调用时，也安排一次输出刷新。只按调用标识去重，不解析工具参数或输出；该路径用于补齐丢失的 `run_file_changed` 事件。

### 8.2 `useMessageOutputsStore`

新增或扩展以下能力：

- `applyLiveChange(event)`：按 `source + path` 更新运行中摘要。
- `scheduleRefresh()`：建议 150–250ms 防抖，同一消息最多一个在途请求。
- `reconcile()`：终态强制读取 `GetRunOutputs`，持久记录覆盖事件缓存。
- `unrecorded`：单独保留本次会话内的降级提示，终态不伪造为持久文件记录。
- 请求代次：切换会话、Run 或消息后，旧回包不得覆盖新状态。

`AssistantMessage.vue` 的加载时机改为：

- 进入 `streaming` 且存在 `runId` 时先加载一次。
- 收到文件变更事件后刷新。
- 收到 `done/error/cancelled` 后强制对账。

### 8.3 `FileChangeCard.vue`

建议 Props：

```ts
interface FileChangeCardProps {
  conversationId: string
  runId: string
  file: RunFileDTO | LiveRunFileSummary
  running: boolean
  hideLabel?: boolean
}
```

职责：

- 根据 `diffState` 显示新增、修改、无变化、二进制、超限或未登记文案。
- 仅有 `added/modified` 时显示“查看差异”和“在变更中查看”；`unchanged` 等无文本差异状态只保留“打开文件”。
- 展开后构造 `ReviewFile` 并复用 `DiffBody`。
- “打开文件”复用 `workspaceStore.openPrimaryFile`。
- “在变更中查看”复用 `workspaceStore.openRunDiff`。
- `running=true` 时不渲染撤销按钮，仅 `recorded && hasPatch(file)` 显示“结束后可撤销”；终态且 `undoState=available` 时复用现有撤销 store。

组件不得自行读取生成绑定、推导撤销资格或解析工具输出。

### 8.4 `FileChangeGroup.vue`

- 接收同一执行组内的 `FileChangeSummary[]`，默认折叠为一条「已新增 / 已修改 / 文件变更 / 已写入 N 个文件」摘要。
- 只有全部文件都有可靠文本差异时显示累计增删；混合状态不隐藏逐文件标签。
- 展开后复用 `FileChangeCard`，不单独实现 Diff、打开文件或撤销逻辑。
- 只有一个文件时由 `MessageProgress` 直接渲染 `FileChangeCard`，不增加无意义的摘要层。

### 8.5 执行块内定位

`MessageProgress.vue` 根据事件中的 `BatchID/CallID` 找到对应工具行：

- 单条 `file_write`：卡片放在该调用下方。
- 相邻同名调用已归并：卡片放在归并组下方，按路径去重。
- 同一路径多次写入：实时摘要保留全部调用归属，所有对应工具行统一去重，卡片保留首次展示位置并更新累计差异。
- 找不到调用归属：只在消息底部汇总中展示，不猜测插入位置。
- 文件事件缺失或历史调用没有实时状态时，成功 `file_write` 的工具详情仍按已保存参数中的相对路径读取本轮快照 Diff；普通工具详情默认从本地诊断轨迹读取，记录过期时按实际可用内容展示。
- 用户展开或收起执行块不触发 Diff 请求。

### 8.6 旧消息与诊断缺失

- 旧消息没有实时事件，保持现有终态 `MessageOutputs`。
- 诊断轨迹缺失或过期不影响文件变更卡，因为事实来自 `run_files` 和业务事件。
- 历史消息不从当前 Git 差异补造本轮快照。

## 9. 安全、隐私与降级

- 事件不携带 Diff、原文、BeforeHash、AfterHash、原始参数或宿主绝对路径。
- `.env`、`.env.*`、`*.pem`、`*.key` 继续沿用现有快照排除规则；本期不承诺自动识别任意密钥。
- 对被现有快照规则排除的秘密文件只展示路径和状态，不自动加载 Diff。若未来扩大秘密文件识别范围，需要同步修订快照规则和测试。
- 只读附加工作区不产生写入事件。
- 完全访问的项目外写入不进入行内卡片，也不进入右侧工作区。
- Diff 继续使用现有语法高亮和消毒链路，不把文件内容作为 HTML 执行。
- 展示事件、前端刷新和 Diff 读取失败均不得取消 Run、改变工具结果或阻断 PostToolHook。
- 日志只记录受控事件名、结果类别和必要诊断字段，不记录 Diff 正文、文件内容或宿主路径。

## 10. 一致性与失败矩阵

| 场景 | 展示行为 | 事实来源 |
| --- | --- | --- |
| 文件写入成功且登记成功 | 显示即时卡片，随后被持久刷新确认 | `run_files` + 事件 |
| 文件写入成功但登记失败 | 行内无黄框的“变更记录暂不可用”状态行（仅“打开文件”）+ 底部唯一一条汇总降级警告，均无 Diff/撤销 | 工具真实成功回执 |
| 写前拒绝、已知失败、未执行 | 不显示已修改卡片 | 工具行状态 |
| 结果未知 | 不显示已修改卡片，不推定成功 | 工具行未知状态 |
| 同一路径多次写入 | 更新原卡片，显示本轮累计净差异 | `run_files` |
| 事件重复或乱序 | 按消息 `Seq` 丢弃旧事件，持久刷新最终覆盖 | `StreamEvent.Seq` |
| 事件丢失 | 由成功 `file_write` 进度回查或终态 `GetRunOutputs` 补齐 | 持久查询 |
| 运行中读取 Diff | 允许读取已登记快照，不依赖 Run 结束 | `ReadRunDiff` |
| Run 结束 | 强制对账，开放符合条件的撤销 | `GetRunOutputs` |
| 写后外部修改 | 保留历史 Diff，撤销显示冲突原因 | `undo_blocker` |
| 应用重启 | 只恢复持久文件记录 | `run_files` |
| 旧后端无新事件 | 忽略事件，终态行为不变 | 现有接口 |
| Shell/插件修改文件 | 不在行内卡片中归属，只可在实时 Git 中查看 | 实时 Git |

## 11. 实施拆分

### Phase 1：事件与后端通知

1. 新增 `EventRunFileChanged` 和 payload。
2. 增加 `RunContext.NotifyRunFileChanged` 展示回调。
3. 接入 `file_write` 与 `document_render`。
4. 将事件排除出诊断轨迹。
5. 覆盖登记成功、登记失败、项目外路径不发布和重复事件测试。

### Phase 2：执行中汇总卡

1. `conversation.ts` 路由新事件。
2. `useMessageOutputsStore` 支持实时更新、防抖和终态对账。
3. `AssistantMessage.vue` 在流式阶段加载和渲染 `MessageOutputs`。
4. 复用现有 `DiffCount`、文件状态和右侧变更入口。

### Phase 3：执行块内紧凑变更组

1. 新增 `FileChangeCard.vue` 与 `FileChangeGroup.vue`。
2. 在 `MessageProgress.vue` 中按全部 `BatchID/CallID` 归属定位，同一路径重复写入只保留一张累计卡片。
3. 复用 `DiffBody` 和 `useDiffPage`。
4. 完成重复写入、归并调用、窄窗和键盘交互。

### Phase 4：验收与收尾

1. 终态对账、重启恢复、事件丢失和旧版本兼容。
2. Windows 原生窗口验证执行中展示、Diff 展开、撤销冲突和长任务性能。
3. 更新 UI 规范和工作区设计入口。

每阶段应独立可回滚，不把事件协议、前端展示和撤销语义捆绑成一次不可分的大改动。

## 12. 验收标准

1. 一轮任务成功写入文件后，用户无需等待最终回答即可看到文件变更摘要；多个文件默认折叠为一条，单文件直接展示。
2. 新增、修改、局部替换和追加显示正确状态；重复路径只出现一次。
3. 展开 Diff 使用 `ReadRunDiff`，行号、语法高亮、分页和超限提示正确。
4. 写入失败、未执行和结果未知不生成“已修改”卡片。
5. `run_files` 登记失败时显示明确且同屏唯一的一条汇总降级警告，行内只给中性状态行，不影响 Run 成功状态。
6. 事件重复、乱序、丢失和旧后端均不会产生重复卡片或错误归属。
7. Run 结束后卡片与 `GetRunOutputs` 一致；重启后只恢复持久记录。
8. 运行中不提供撤销；结束后沿用现有单文件/整轮撤销和冲突保护。
9. 事件、日志和诊断轨迹不包含 Diff 正文、原文、原始参数或宿主绝对路径。
10. 宽窗、窄窗、浅色、暗色、键盘和减少动态效果设置下均可操作。
11. 长任务中文件更新不引起整条消息重排、滚动跳动或重复 Diff 请求。
12. `go build ./...`、`go vet ./...`、`go test ./...`、`pnpm --dir frontend build`、`pnpm --dir frontend test` 通过；涉及平台行为时完成 `scripts/build.sh` 和 Windows 原生验收。

## 13. 测试建议

### 13.1 后端

- 事件 payload 只包含允许字段。
- 真实写入成功且登记成功后才发布。
- 登记失败发布 `recorded=false`，不改变工具成功回执。
- 写前拒绝、已知失败和未知结果不发布。
- 项目外路径和只读附加根不发布。
- 事件不进入诊断轨迹。
- 活动 Run 可读取 `GetRunOutputs` 和 `ReadRunDiff`，但不可撤销。

### 13.2 前端

- 按路径更新而非追加重复卡片。
- 防抖合并连续写入，最多一个在途刷新。
- 终态持久记录覆盖事件缓存。
- 切换会话后旧事件和旧回包失效。
- 二进制、超限、排除、未变化和未登记状态文案正确。
- 紧凑卡与底部汇总共享同一状态模型。
- 成功 `file_write` 的工具详情展开后直接显示本轮快照 Diff，实时路径可用时不请求诊断详情，也不展示原始参数与写入回执；历史调用从已保存参数定位路径，失败调用仍只展示错误或未执行结果。
- Diff 只在展开时请求，重复展开使用缓存，版本变化不错误拼接。

### 13.3 原生验收

- 运行中连续修改同一文件和多个文件。
- 写入后立即展开 Diff，再继续后续写入。
- 终态后撤销单文件和整轮，验证写后冲突。
- 关闭诊断轨迹后重开会话。
- 在 1280×800、1600×900、窄窗和 125% 缩放下验证布局与滚动。

## 14. 后续可选增强

- 原生“导出 Patch”能力，复用现有保存对话框和文件导出安全边界。
- 将 `BatchID/CallID` 持久化到 `run_files`，使历史消息也能恢复行内卡片位置；本期不增加迁移。
- 为秘密文件增加更完整的识别策略；需先修订快照与展示规则。
- 在实时 Git 视图中提供“仅看本工具写入”和“包含外部修改”的更清晰来源说明。

## 15. 实施结果（2026-12-25）

- 后端新增 `events.EventRunFileChanged` 与 `RunFileChangedPayload`，经 `eventbus` 发布；`file_write` 和 `document_render` 在真实提交并尝试登记 `run_files` 后通知界面。登记失败发送 `recorded=false/state=unrecorded`，不改变已成功写入的业务结果。
- 项目外完全访问路径继续保留既有审计记录，但不发布行内展示事件；只读附加根不可写入。事件不进入诊断轨迹，也不携带 Diff、原文、哈希或宿主绝对路径。
- 前端 `useMessageOutputsStore` 按会话、消息、Run 与 `Seq` 隔离实时事件，按 `source + path` 更新累计摘要，以 200ms 防抖刷新 `GetRunOutputs`；终态强制对账，未登记文件只保留本次会话警告。
- 新增 `FileChangeCard` 与 `FileChangeGroup`，在 `MessageProgress` 中按 `BatchID/CallID` 定位到工具批次或归并调用组；同一路径保留首次展示位置并累计全部调用归属，后续写入更新统计且不重复显示工具行。多个文件默认收成一条折叠摘要，展开后恢复单文件卡片；Diff 首次展开时通过现有 `ReadRunDiff` 加载，后续版本变化提示刷新，不拼接不同版本。
- `MessageOutputs` 明细在运行中、终态与历史重开时统一默认折叠，运行中隐藏撤销，终态恢复现有单文件/整轮撤销；`document_render` 继续使用独立交付物打开、另存和定位能力。
- `ProgressToolGroup` 与旧版 `ExecutionTimeline` 的成功 `file_write` 详情统一直接展示本轮快照 Diff：优先使用实时参数定位路径，历史调用回退到已保存参数；不再把原始参数和写入回执作为主视图，普通工具与失败调用保持原有详情行为。
- 自动化覆盖事件 payload 边界、真实写入/登记失败/拒绝、诊断隔离、引擎事件信封、前端去重防抖、终态对账、未登记降级、行内定位、工具详情直接展开 Diff 和按需读取。Windows 原生窗口与真机交互仍按第 13.3 节单独验收，不以单元测试替代。
