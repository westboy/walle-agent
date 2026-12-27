# walle 前端内存治理详细实施方案

> 日期：2026-12-27
>
> 状态：计划稿，尚未实施
>
> 适用范围：前端渲染与缓存、消息查询接口、Run 状态对账、WebView2/Go 内存观测
>
> 工程约束：以 `.rule/` 为唯一权威；本方案只规划内存治理，不改变会话、任务、Plan、Goal、审批和工具执行的业务语义。

## 1. 结论

当前内存问题不是 WebView2 的正常基础开销，而是前端同时存在三类问题：

1. **缓存只增不减**：消息、进度、工具结果、Run 指标、任务、计划和会话界面状态跨会话常驻。
2. **长内容被重复持有**：同一段正文同时存在于 `MessageDTO.parts`、`MessageProgressDTO.parts`、Pinia 进度视图、Vue 计算结果、Markdown HTML 和 DOM 中。
3. **长历史全量渲染**：消息列表和单条消息内的执行进度都没有窗口化，超长会话会一次创建数千个组件和 DOM 节点。

推荐实施顺序：

1. 先收敛缓存生命周期和 Run 终态清理，解决跨会话累积与无限轮询。
2. 再做可见区域懒加载和长消息执行进度虚拟化，解决单个超长会话的 DOM/组件峰值。
3. 再增加轻量消息索引与批量详情接口，避免首次打开会话就传输和解析全部正文。
4. 实测仍超标时，再做外层消息列表虚拟化。
5. 最后才评估 WebView2 渲染进程回收和 Go 空闲 GC；它们不是首要手段。

---

## 2. 已知基线与现象

### 2.1 用户环境实测

| 指标 | 当前值 |
|---|---:|
| walle WebView2 渲染进程 | 约 645–687 MB，峰值约 744 MB |
| WebView2 整组进程 | 约 1 GB |
| 加 Go 后端后的 walle 总进程 | 约 1.15 GB |
| 同机其他 WebView2 渲染进程 | 约 3–134 MB |
| Go 后端 | 约 68 MB |
| 当前运行方式 | GoLand 启动的开发版 |
| 一个大对话 | 约 238 万字符、2,132 个进度块、2,189 次工具调用 |
| 异常状态 | 存在一条 20:50 启动但仍显示 running 的旧 Run |

开发版会增加一些开销，但不足以解释渲染进程数百 MB 的差距。

### 2.2 代码核对结果

以下问题已经在当前代码中确认：

- `frontend/src/stores/conversation.ts`
  - `messages`、`conversationDetails`、`modelRetries`、`toolCalls`、`thinking`、`subagents`、`runMetrics` 等按会话/消息/ Run 常驻。
  - `selectConversation()` 只切换 `activeId` 并加载新会话，不释放旧会话重状态。
  - `deleteConversation()` 才清理部分状态。
  - `finishMessage()` 结束后未清理 `toolCalls`、`thinking`、`subagents`、`modelRetries` 和 `runMetrics`。
  - `reconcileRun()` 使用无限递归的 2 秒 `setTimeout`，没有取消、退避、可见性判断或次数上限。
- `frontend/src/stores/messageProgress.ts`
  - `entries` 和 `views` 按消息 ID 常驻。
  - 终态只设置 `terminal=true`，不淘汰条目。
  - `forgetConversation()` 只在删除会话时调用。
- `frontend/src/stores/messageOutputs.ts`
  - 每个助手消息挂载时都会加载 Run 输出。
  - `entries` 按会话和消息累积，没有单会话上限。
- `frontend/src/components/MessageList.vue`
  - 使用 `v-for="m in messages"` 全量渲染，没有虚拟化。
- `frontend/src/components/MessageProgress.vue`
  - 对全部 `parts` 构建布局、展示项、工具索引和修订映射。
  - 即使执行块折叠，仍会创建对应的组件树和计算数据。
- `frontend/src/components/AssistantMessage.vue`
  - 每个历史助手消息都会立即调用 `outputsStore.load()`。
  - 流式工具输出保存在 `toolCalls` 中，终态后仍可能长期保留完整输出。
- `internal/services/chat_service.go`
  - `ListMessages()` 返回全部消息，并同时返回 `Parts` 与 `Progress`。
- `internal/storage/message_progress_read.go`
  - `ListByConversationWithProgress()` 一次加载会话内所有正文、思考、进度块和工具调用摘要。

---

## 3. 治理目标

### 3.1 核心目标

1. 内存占用与“曾经打开过的会话数量”解耦。
2. 单个超长会话的内存峰值受控，不随进度块数量线性膨胀到数百 MB。
3. 只有当前可见或正在执行的消息保留完整正文、工具输出和 Markdown DOM。
4. Run 终态后及时释放临时状态，轮询有明确边界。
5. 保持现有消息顺序、工具批次、审批、任务恢复、Plan/Goal 和滚动阅读行为不变。
6. 所有优化必须可观测、可灰度、可回滚。

### 3.2 建议首轮内存预算

以下数值是建议目标，Phase 0 应使用真实基线校准。

| 场景 | 渲染进程目标 | walle 总进程目标 |
|---|---:|---:|
| 冷启动、未打开大会话 | ≤ 250 MB | ≤ 350 MB |
| 普通会话 | ≤ 300 MB | ≤ 420 MB |
| 打开 238 万字符/2,132 进度块会话 | ≤ 500 MB | ≤ 700 MB |
| 切换离开大会话并空闲 60 秒 | ≤ 350 MB，或回到基线 20% 以内 | ≤ 500 MB |
| 30 分钟空闲/轻量操作 soak | 无持续单调增长，斜率 < 1 MB/分钟 | 同左 |

辅助预算：

- 消息列表 DOM 节点数 ≤ 5,000。
- 同时挂载的 `AssistantMessage` ≤ 30。
- 单条消息同时渲染的执行进度块 ≤ 120。
- 不可见历史消息不得触发 `GetRunOutputs`。
- 初始消息索引响应 ≤ 256 KB。
- 单批可见消息详情响应 ≤ 2 MB。
- 同一会话最多一个 Run 对账定时器。
- 终态后 2 秒内停止该 Run 的前台轮询。

### 3.3 非目标

- 不删除或截断持久化消息、工具记录、诊断轨迹和结果证据。
- 不改变 Run、任务、工作项、Plan、Goal 的状态机。
- 不通过外部结束 `msedgewebview2.exe` 来“释放内存”。
- 不引入频繁的强制 GC 或渲染进程重载。
- 不在第一轮重写整个聊天界面。
- 不为优化内存而丢失用户草稿、附件、展开状态和阅读位置。

---

## 4. 目标架构

### 4.1 四层缓存模型

```text
L0 轻量消息索引
  - 所有消息的 ID、角色、状态、Run、时间、flags、预览和计数
  - 用于消息顺序、迷你导航、任务/Plan 映射和最新 Run 定位
  - 不包含完整正文、思考和工具输出

L1 可见消息详情 LRU
  - 当前视口及预取范围内消息的完整详情
  - 按条目数和估算字节数双重淘汰
  - 活跃 Run 和可见消息 pin 住

L2 执行进度视图
  - 只为已 hydration 的可见消息保留
  - 终态后延迟清理或切出视口即淘汰
  - 重新进入视口时按需回查

L3 工具输出与结果证据
  - 工具详情、Run 输出、文件变更、产物按需加载
  - 只缓存当前展开或可见项
  - 历史消息不因挂载而自动请求全部结果

L4 轻量 UI 状态
  - 草稿、附件、标签、展开状态、滚动锚点
  - 与重正文分离，允许较小上限或本地持久化
```

### 4.2 生命周期规则

- **Pin**：当前会话、当前可见消息、正在流式的消息、未结束 Run、待审批项。
- **Touch**：消息进入视口、执行块展开、工具详情打开时更新 LRU。
- **Evict**：切换会话、消息离开预取范围、Run 终态、缓存超预算。
- **Invalidate**：切换会话、根目录变化、关闭标签、新请求代次变化时，使旧回包失效。
- **Preserve**：草稿、附件、用户展开状态、阅读锚点不得被内存淘汰直接删除。

### 4.3 渲染策略

- 小消息保持现有渲染路径，避免过度复杂化。
- 大消息使用独立的执行进度虚拟列表，阈值建议从 80 个布局块开始。
- 外层消息列表虚拟化作为条件阶段，只有 Phase 2/3 后仍超标才实施。
- Markdown 渲染结果使用有界 LRU，仅缓存已封存的历史文本，不缓存流式正文。
- `content-visibility: auto` 只能作为补充，不替代组件和 DOM 虚拟化。

### 4.4 Run 对账策略

将 `reconcileRun()` 改为可取消、可退避、可见性感知的对账控制器：

- 仅当前会话且页面可见时运行。
- 退避序列：2s → 4s → 8s → 15s → 30s。
- 最多 8 次或 10 分钟，到达上限后停止自动轮询。
- `done`、`error`、取消、切换会话、页面隐藏时立即停止。
- `IsGenerating=false` 但消息仍为 streaming 时，调用后端幂等核对入口；前端不自行判定失败。
- 后端证据不足时保留 running，停止轮询并提供手动同步，不能无限请求。

---

## 5. 根因与改造映射

| 根因 | 主要代码 | 改造措施 | 阶段 |
|---|---|---|---|
| 跨会话消息与详情常驻 | `conversation.ts` | 会话切换淘汰重状态，保留轻量摘要 | P1 |
| 进度条目终态不释放 | `messageProgress.ts` | 可见性驱动 hydration + LRU + 终态清理 | P1/P2 |
| 历史消息全部加载输出 | `AssistantMessage.vue`、`messageOutputs.ts` | IntersectionObserver 懒加载 + 输出缓存上限 | P1/P2 |
| 工具完整输出终态后常驻 | `conversation.ts` | 终态后清理 live tool state，历史详情按需读取 | P1 |
| 思考内容重复常驻 | `conversation.ts`、`messageProgress.ts` | 终态后释放 live thinking，只保留持久视图 | P1 |
| Run 指标无限累积 | `conversation.ts` | 每会话保留活跃 + 最近 N 条，维护最新索引 | P1 |
| 消息全量渲染 | `MessageList.vue` | 可见区域懒加载，必要时外层虚拟化 | P2/P4 |
| 单消息进度全量渲染 | `MessageProgress.vue` | 大消息执行进度虚拟化 | P2 |
| 初始接口返回重复全文 | `chat_service.go`、`message_progress_read.go` | 轻量索引 + 批量详情接口 | P3 |
| Run 无限轮询 | `conversation.ts` | 有界对账控制器 + 后端幂等核对 | P1/P5 |
| 其他 Store 逐会话累积 | `plan.ts`、`goal.ts`、`conversationTasks.ts`、`workspace.ts` | 限制缓存会话数，切换时重载 | P1 |
| Chromium 内存高水位 | WebView2 | 先减少分配和 DOM，再评估进程级手段 | P5 |

---

## 6. 分阶段实施

## Phase 0：基线、夹具与内存观测（0.5–1 人日）

### 目标

先能稳定复现和测量，再改代码。避免“感觉低了”但无法证明。

### 工作项

1. **确认实施基线**
   - 当前工作区有大量未提交改动，其中包含 `conversation.ts`、`chat_service.go` 和生成绑定。
   - 实施前由用户确认：先提交现有改动、使用独立 worktree，或明确叠加基线。
   - 内存治理提交不得混入无关改动。

2. **增加开发态内存诊断**
   - 新增 `frontend/src/composables/memoryDiagnostics.ts`。
   - 仅在 `import.meta.env.DEV` 下启用。
   - 输出以下计数，不输出任何用户内容：
     - 各 Store 条目数与估算字节数。
     - 消息、进度、输出、Run 指标的淘汰次数。
     - 当前挂载消息数、进度块数、DOM 节点数。
     - 活动定时器/轮询次数。
     - `performance.memory` 的 JS heap 数据（Chromium 可用时）。
   - 通过 `window.__WALLE_MEMORY__` 提供只读快照，供测试读取。

3. **增加大会话夹具**
   - 生成 238 万字符、2,132 个进度块、2,189 次工具调用的确定性数据。
   - 覆盖：
     - 单条超长助手消息。
     - 多条消息但总体量很大的会话。
     - 长思考、长工具输出、多个代码块。
     - 流式与终态两种状态。

4. **建立 Windows 测量脚本**
   - 新增 `scripts/measure-webview2-memory.ps1`。
   - 按进程命令行归属 walle，记录 Working Set 和 Private Memory。
   - 记录 EXE/开发版、WebView2 版本、窗口大小、DPI、数据目录和测试阶段。
   - 脚本只读进程信息，不结束进程。

5. **记录基线矩阵**
   - 冷启动 5 分钟。
   - 打开普通会话。
   - 打开超大会话。
   - A/B 会话切换 10 次。
   - 空闲 10 分钟。
   - 30 分钟 soak。

### 验收

- 能重复得到当前约 645–744 MB 的渲染进程基线。
- 能区分 JS heap、DOM/组件和 Chromium 原生内存。
- 诊断信息不含消息正文、工具参数、路径或凭据。

---

## Phase 1：缓存生命周期与 Run 终态清理（2–3 人日）

### 目标

不改变接口和主要 UI 的前提下，先解决跨会话累积、终态残留和无限轮询。这是风险最低、见效最快的一阶段。

### 1.1 建立统一内存预算工具

新增 `frontend/src/composables/memoryBudget.ts`：

- 提供有界 LRU、条目计数、估算字节数、pin/touch/evict。
- 字节估算使用增量计数，不在生产环境对完整对象执行 `JSON.stringify`。
- 所有预算集中定义，便于 Phase 0 后调整。

建议初始值：

| 缓存 | 条目上限 | 字节上限 |
|---|---:|---:|
| 会话消息详情 | 20 个会话 | 16 MiB |
| 可见消息详情 | 30 条 | 12 MiB |
| 消息进度视图 | 20 条 | 12 MiB |
| Run 输出 | 20 条 | 8 MiB |
| Run 指标 | 每会话 10 条 | 全局 100 条 |
| 通知 | 100 条 | 1 MiB |
| earlyEvents | 256 条 | 1 MiB |

### 1.2 会话切换时集中释放重状态

在 `conversation.ts` 增加 `releaseConversationCache(conversationId)`，统一清理：

- `messages`
- `modelRetries`
- `toolCalls`
- `thinking`
- `subagents`
- `contextCompressing` 及定时器
- `streaming`（仅非活跃 Run）
- `foreground`（仅已终态）
- `comparisons`（仅已结束）
- `runMetrics`
- `conversationDetails` 的重字段，保留导航所需摘要
- `messageRequests`、`titleRequests`、`recentActivity`

同时调用：

- `messageProgressStore.forgetConversation()`
- `messageOutputsStore.forgetConversation()`
- `conversationObservabilityStore.forget()`
- `conversationTasksStore.forget()` 或限量缓存
- `planStore.forget()` 或限量缓存
- `goalStore.forgetProgress()`
- `workspaceStore.releaseHeavyState()`，但不得清空草稿和附件

**保护规则**：

- 当前会话不淘汰。
- 有活跃 Run 的会话不淘汰。
- 有待审批或未完成任务的会话只释放历史重状态。
- 迟到回包必须通过现有 request generation 失效，不能重新写回已淘汰会话。

### 1.3 Run 终态清理

`finishMessage()` 和 `reconcileRun()` 终态分支统一调用 `finalizeMessageMemory()`：

- 删除 `streaming[messageId]`。
- 清理 `thinking[messageId]`；若持久进度已包含思考，则不再保留 live buffer。
- 清理 `toolCalls[messageId]` 的完整 input/output，或仅在可见消息上保留短时预览。
- 清理 `subagents[messageId]` 的临时状态；历史子任务按需从执行记录恢复。
- `modelRetries` 在消息不可见后淘汰。
- `runMetrics` 保留活跃和最近 N 条，其余删除。
- 终态后停止该 Run 的轮询、输出刷新和进度回查定时器。

**兼容要求**：

- 旧消息没有有序进度时，`ExecutionTimeline` 展开后仍能通过 `GetRunEvents` 恢复工具详情。
- 正在展开的工具详情不得因终态清理突然消失；应保留到折叠或切出视口。

### 1.4 收敛 Run 轮询

新增 `frontend/src/stores/runReconciler.ts` 或等价 composable：

- 每个会话只允许一个对账任务。
- 保存 `runId`、`attempt`、`timer`、`generation`。
- 页面隐藏、会话切换、Run 终态时取消。
- 使用 2/4/8/15/30 秒退避，最多 8 次。
- 轮询失败静默重试，不写全局错误横幅。
- 达到上限后停止，显示非阻塞的“状态同步中”或提供手动刷新。
- 移除 `conversation.ts` 中无限递归的 `setTimeout`。

### 1.5 其他有界化

- `notifications` 上限 100。
- `pendingApprovals` 仅保留活跃 Run；终态清理，超时项可手动刷新。
- `earlyEvents` 增加条数和字节上限。
- `conversationObservability.saved` 限制会话数。
- `conversationTasks.lists` 限制会话数，切换时重载。
- `plan.plans` 限制会话数，切换时重载。
- `goal.progress` 在切换会话时清理旧进度。
- `workspace.states` 拆分重预览与草稿状态；草稿和附件不得直接淘汰。

### 验收

- A/B 会话切换 10 次后，内存不随切换次数单调增长。
- Run 结束后，完整工具输出和思考 buffer 被释放。
- 同一会话最多一个 Run 对账定时器。
- 终态后 2 秒内无继续轮询。
- 页面隐藏时不发起前台对账请求。
- 旧消息工具详情仍可按需恢复。
- 草稿、附件、展开状态和阅读位置不丢失。

---

## Phase 2：可见区域懒加载与长消息进度虚拟化（3–5 人日）

### 目标

解决单个超长会话的组件和 DOM 峰值。即使后端仍返回全文，浏览器也不应一次渲染数千个执行块。

### 2.1 消息可见性驱动

新增 `frontend/src/composables/useMessageVisibility.ts`：

- 在 `MessageList.vue` 中通过 `IntersectionObserver` 维护可见消息 ID 集合。
- `rootMargin` 建议为上下各 600px，兼顾预取和内存。
- 向 `AssistantMessage` 传递 `visible` 或 `active`。
- `AssistantMessage` 仅在以下情况加载完整进度和 Run 输出：
  - 消息可见或接近可见。
  - 消息正在流式。
  - 消息是当前活动 Run。
  - 用户明确跳转到该消息。
- 不可见消息只保留轻量骨架或索引摘要。

### 2.2 大消息执行进度虚拟化

在 `MessageProgress.vue` 内增加阈值分流：

- 布局块 ≤ 80：保持现有路径。
- 布局块 > 80：使用 `VirtualProgressList.vue`。

#### 技术选型

项目当前没有虚拟列表依赖。先做 0.5–1 天技术验证：

1. 确认 Naive UI、Wails 或现有内部 composable 是否已有可复用的动态高度虚拟列表能力。
2. 若没有，优先评估 `@tanstack/vue-virtual`；引入前按工程契约完成依赖审查。
3. 若不宜引入依赖，再实现受限的动态高度窗口化组件，但必须支持：
   - 动态高度测量。
   - overscan。
   - 滚动锚点。
   - 展开/收起后的高度变化。
   - 流式尾部跟随。

#### 虚拟化要求

- 只渲染视口内和 overscan 范围内的布局块。
- 文本块、思考块、工具批次、子任务块共用同一虚拟列表。
- 展开状态从组件本地提升到有界 UI 状态 Map，避免虚拟化卸载后丢失。
- 用户正在阅读时，上方块高度变化不能拉动视口。
- 流式消息始终跟随尾部；用户上翻后停止跟随。
- 工具详情仍按现有方式懒加载，不因虚拟化提前请求。

### 2.3 Markdown 渲染缓存

新增有界 `markdownRenderCache`：

- 仅缓存已封存的历史文本。
- Key 包含 `sourceType` 和渲染器版本。
- 上限建议 200 条或 8 MiB。
- 流式正文不进入缓存。
- 应用升级时自然失效，不持久化。

### 2.4 迷你导航与跳转

- `ConversationMinimap` 继续使用轻量消息索引，不依赖完整正文。
- 跳转到未加载消息时，先 hydration，再滚动到目标块。
- 滚动恢复从单纯 `scrollTop` 升级为 `{ messageId, blockId, offset }` 锚点，`scrollTop` 作为兼容回退。

### 验收

- 2,132 个进度块的会话同时渲染块数 ≤ 120。
- 消息列表 DOM 节点 ≤ 5,000。
- 不可见历史消息不触发 `GetRunOutputs`。
- 展开/收起批次后阅读锚点不跳。
- 流式尾部跟随和用户上翻行为保持现状。
- 虚拟化卸载后重新进入，展开状态可恢复。
- 长代码块、Mermaid、工具详情和右侧工作区不回归。

---

## Phase 3：轻量消息索引与批量详情接口（4–6 人日）

### 目标

把“打开会话即传输全文”改为“先读索引，再按需读详情”，从源头降低 IPC、JSON 解析和 Go 切片分配峰值。

### 3.1 新增 DTO

建议在 `internal/services/chat_service.go` 增加：

```go
type MessageIndexEntry struct {
    ID                  string
    Role                string
    Status              string
    RunID               string
    CreatedAt           time.Time
    AutoContinuation    bool
    GoalSystemTurn      bool
    GoalTurn            int
    PlanGenerationID    string
    PlanImplementationVersion int
    FailureCode         string
    Preview             string
    TextChars           int
    PartCount           int
    ProgressPartCount   int
    ToolCallCount       int
    HasAttachments      bool
}

type MessageIndexDTO struct {
    ConversationID string
    Items          []MessageIndexEntry
}

type MessageDetailBatchRequest struct {
    ConversationID string
    MessageIDs     []string
}
```

实际字段命名和类型按现有 DTO 风格调整。

### 3.2 新增 Service API

- `ListMessageIndex(conversationID)`：返回全部轻量消息索引。
- `ListMessageDetails(conversationID, messageIDs)`：一次返回最多 50 条消息详情。
- 保留 `ListMessages()` 不变，供旧客户端、测试和回滚使用。
- 新接口必须校验会话存在、消息归属和可见性规则。
- `messageIDs` 去重、限制数量，拒绝跨会话 ID。
- 详情查询使用一个读事务和批量查询，避免 N+1。

### 3.3 存储实现

在 `internal/storage/message_progress_read.go` 或现有 MessageRepo 中增加：

- `ListMessageIndexByConversation()`：
  - 只查询消息头、flags、计数和最长 300 字符预览。
  - 不加载完整 `message_parts.content`。
  - 复用 `visibleConversationMessageSQL`。
- `ListMessageDetailsByConversation()`：
  - 按消息 ID 批量加载 parts 和 progress。
  - 复用现有 `loadConversationMessageParts` 和 `loadMessageProgressBlocks` 的批处理思路。
  - 对有序消息避免重复序列化 legacy parts；新接口可只返回 progress，旧接口行为不变。

### 3.4 前端接入

- `conversation.ts` 初始加载改为 `ListMessageIndex`。
- `messages` 维护索引顺序，详情按可见窗口批量 hydration。
- `MessageList` 只把已加载详情传给 `AssistantMessage`。
- 流式新消息通过 SendResult 和事件即时加入。
- `reloadMessages` 重构为：
  - 刷新索引。
  - 保留已加载且仍可见的详情。
  - 只重新加载活跃或可见消息。
- `ConversationMinimap`、任务映射、Plan/Goal 定位改用索引字段。
- 新接口不可用时回退到旧 `ListMessages`，保证可回滚。

### 3.5 绑定与契约

- 按工程契约 §6.2 运行 `wails3 generate bindings -ts -d frontend/bindings ./...`。
- 禁止手改 `frontend/bindings/`。
- 不修改冻结的 `StreamEvent` 契约。
- 如确需 schema 索引，只能追加迁移；本方案优先不迁移。

### 验收

- 打开超大会话时，初始索引响应 ≤ 256 KB。
- 不再一次性接收 238 万字符正文。
- 可见窗口详情响应 ≤ 2 MB。
- 详情批量查询 SQL 数量不随消息数量线性增长。
- 跨会话消息 ID 查询被拒绝。
- 旧消息、旧轨迹缺失消息、新有序消息均可显示。
- 回滚到旧 `ListMessages` 路径时功能完整。

---

## Phase 4：外层消息列表虚拟化（条件阶段，3–5 人日）

### 触发条件

Phase 2/3 完成后仍满足以下任一条件，才启动：

- 普通长会话渲染进程仍 > 500 MB。
- 消息数量 > 300 且 DOM 节点仍 > 5,000。
- 切换会话后内存不能在 60 秒内接近基线。
- 长会话滚动仍出现明显卡顿或长时间任务。

### 工作项

- 对 `MessageList.vue` 的消息行实施动态高度虚拟化。
- 保留现有 `ConversationMinimap`、任务卡、Plan 卡、底部对比区和输入区。
- 滚动恢复使用消息 ID + 偏移锚点。
- 跳转、搜索定位、任务来源定位必须先确保目标消息已加载并渲染。
- 为键盘导航和屏幕阅读器保留稳定的消息顺序与标签。
- 流式消息固定在尾部并自动跟随，用户上翻后不强制回底。

### 验收

- 同时挂载 `AssistantMessage` ≤ 30。
- 快速滚动时无白屏、错位和锚点漂移。
- 搜索跳转、任务定位、迷你导航均能打开目标消息。
- 1280×800、1600×900、100%/125% 缩放下行为一致。

---

## Phase 5：Run 修复、进程级治理与发布验收（1–2 人日）

### 5.1 后端幂等 Run 核对

新增或复用 Service 能力 `ReconcileRun(conversationID, runID)`：

- 校验会话、Run 和助手消息归属。
- 检查 Engine 是否活跃、Run 持久状态、消息状态、进度 finalized 和终态意图。
- 只修复可证明的终态，不重新执行模型或工具。
- 证据不足时返回明确状态，禁止前端自行判定失败。
- `CancelRun` 对已终态 Run 返回幂等结果，便于前端清理本地状态。
- 增加旧 running Run、终态写入失败、重启恢复和取消竞态测试。

### 5.2 WebView2 渲染进程

- 先比较 JS heap 与进程 Private Memory。
- 若 JS heap 已下降但进程内存仍高，说明主要是 Chromium 分配器高水位，继续减少 DOM 和临时大字符串分配。
- 只有在 Wails/WebView2 提供受支持且能保留 UI 状态的渲染器回收方式时才评估接入。
- 不外部杀进程，不定时重载页面。

### 5.3 Go 后端

- 当前约 68 MB 不是主要矛盾。
- 仅在实测显示 Go heap 长期不回落时，评估空闲 60 秒后执行一次 `runtime.GC()` + `debug.FreeOSMemory()`。
- 必须设置冷却时间，活跃 Run 期间禁止执行。
- 不把 GC 当常态释放手段。

### 5.4 发布验收

- 使用正式 Windows EXE，而非仅 GoLand 开发版。
- 记录 EXE SHA-256、WebView2 版本、OS Build、DPI、窗口尺寸和数据目录。
- 重复 Phase 0 基线矩阵。
- 更新 `docs/conversation-progress-design.md` 或新增内存验收记录。

---

## 7. 测试方案

### 7.1 单元测试

- LRU 条目数和字节数淘汰。
- pin/touch/evict 行为。
- 会话切换只释放允许释放的状态。
- 活跃 Run 不被淘汰。
- 终态清理工具输出、思考和临时指标。
- Run 对账退避、取消、页面隐藏和上限停止。
- Markdown 缓存上限和流式内容不缓存。
- 迟到回包不会恢复已淘汰缓存。

### 7.2 组件测试

- 2,132 个进度块只渲染窗口内块。
- 展开状态在虚拟化卸载后恢复。
- 滚动锚点保持。
- 不可见消息不调用输出接口。
- 小消息保持原渲染路径。
- 工具详情、审批、失败卡、Plan/Goal 卡不回归。

### 7.3 后端测试

- 消息索引不返回完整正文。
- 批量详情限制数量、去重并校验归属。
- 跨会话 ID 被拒绝。
- 旧消息和新有序消息兼容。
- 查询数量有界，无 N+1。
- Run 核对幂等，不重跑模型或工具。

### 7.4 Windows 真机验收

| 场景 | 操作 | 通过标准 |
|---|---|---|
| 冷启动 | 启动后空闲 5 分钟 | 渲染进程 ≤ 250 MB 或校准后基线 |
| 普通会话 | 打开普通对话并滚动 | ≤ 300 MB，交互无回归 |
| 超大会话 | 打开 238 万字符/2,132 块会话 | ≤ 500 MB，DOM ≤ 5,000 |
| 会话切换 | A/B 切换 10 次 | 无单调增长，离开大会话后明显回落 |
| 长任务 | 流式输出、工具调用、思考、审批 | 尾部跟随、阅读锚点、停止按钮正常 |
| 工具详情 | 展开/收起 30 次 | 不可见不请求，P95 首帧 ≤ 150 ms |
| 右侧工作区 | 1280×800、1600×900、100%/125% | 滚动位置和标签不串会话 |
| 30 分钟 soak | 交替打开会话、滚动、展开详情 | 内存斜率 < 1 MB/分钟 |
| 旧 Run | 注入 stale running 状态 | 轮询有界停止，可手动同步，不无限请求 |

### 7.5 提交前检查

按工程契约 §9.1 执行：

```text
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
gofmt -l
```

涉及平台代码时额外执行：

```text
scripts/build.sh
```

验证汇报必须包含实际命令、执行目录、退出码和结果摘要。

---

## 8. 灰度与回滚

### 8.1 灰度开关

建议提供开发态/配置态开关：

- `memory.cacheEviction`
- `memory.lazyHydration`
- `memory.virtualProgress`
- `memory.messageIndex`
- `memory.boundedRunReconciler`

生产默认值在验收后开启；出现回归时可单独关闭对应阶段。

### 8.2 回滚路径

- Phase 1：关闭缓存淘汰和终态清理，恢复旧 Store 行为。
- Phase 2：关闭懒加载和虚拟进度，恢复全量渲染。
- Phase 3：前端回退到 `ListMessages`；新接口保持 additive，不破坏旧客户端。
- Phase 4：关闭外层虚拟化。
- Phase 5：关闭 Run 自动核对和进程级 GC。

### 8.3 提交拆分

建议原子提交：

1. `perf(frontend): 新增内存预算与缓存诊断`
2. `perf(frontend): 收敛会话缓存与终态清理`
3. `perf(frontend): 长消息执行进度按需渲染`
4. `feat(services): 新增轻量消息索引与批量详情查询`
5. `perf(frontend): 消息详情懒加载与虚拟列表`
6. `fix(agent): 收敛 Run 对账轮询`
7. `docs(frontend): 补充内存治理验收记录`

每个提交独立验证、独立回滚，不做大混合提交。

---

## 9. 风险与缓解

| 风险 | 影响 | 缓解 |
|---|---|---|
| 缓存淘汰导致重新加载闪烁 | 用户体验下降 | 600px 预取、保留最近详情、骨架屏 |
| 虚拟化破坏滚动位置 | 阅读错位 | 消息/块 ID + 偏移锚点、动态高度测量、真机回归 |
| 终态清理丢失工具详情 | 历史不可查 | 保留持久进度，展开时按需查询；旧消息走轨迹回查 |
| 懒加载造成接口请求风暴 | CPU/IPC 增加 | 批量详情、请求合并、可见性去重、退避 |
| 新接口与旧客户端不一致 | 回滚困难 | 新接口 additive，保留 `ListMessages` |
| 误淘汰草稿/附件 | 用户数据丢失 | 重状态与 UI 状态拆分，草稿本地持久化 |
| Run 核对误判终态 | 业务状态错误 | 后端证据优先，幂等修复，不重跑执行 |
| 过度依赖 Chromium 特性 | 跨版本不稳 | 以组件虚拟化为主，CSS 特性仅补充 |
| 现有未提交改动冲突 | 覆盖用户工作 | 实施前确认基线，使用独立 worktree 或先提交 |

---

## 10. 工作量与推荐首轮交付

### 10.1 估算

| 阶段 | 估算 |
|---|---:|
| Phase 0 | 0.5–1 人日 |
| Phase 1 | 2–3 人日 |
| Phase 2 | 3–5 人日 |
| Phase 3 | 4–6 人日 |
| Phase 4（条件） | 3–5 人日 |
| Phase 5 | 1–2 人日 |
| **核心合计（不含 P4）** | **约 10.5–17 人日** |
| **完整合计（含 P4）** | **约 13.5–22 人日** |

### 10.2 推荐首轮交付

第一轮建议只交付：

- Phase 0 基线夹具和诊断。
- Phase 1 缓存淘汰、终态清理、Run 轮询收敛。
- `AssistantMessage` 可见性懒加载。
- 基础 Windows 内存验收。

这一轮不引入新依赖、不改数据库、不改事件契约，风险最低，通常能先明显改善“越用越占内存”和跨会话不回落的问题。

---

## 11. 完成清单

- [ ] 当前未提交改动已确认基线，未覆盖用户工作。
- [ ] 开发态内存诊断和大会话夹具可用。
- [ ] 会话切换会淘汰历史重状态。
- [ ] 活跃 Run、待审批和当前可见消息不被误淘汰。
- [ ] Run 终态后工具输出、思考和临时指标被清理。
- [ ] Run 对账有取消、退避、可见性和次数上限。
- [ ] 不可见历史消息不加载 Run 输出。
- [ ] 大消息执行进度实现窗口化或虚拟化。
- [ ] Markdown 历史渲染缓存有界。
- [ ] 轻量消息索引和批量详情接口完成（Phase 3）。
- [ ] 旧 `ListMessages` 回滚路径可用。
- [ ] Windows 原生 EXE 内存矩阵通过。
- [ ] `go build ./...`、`go vet ./...`、`go test ./...` 全绿。
- [ ] `pnpm --dir frontend build` 与 `pnpm --dir frontend test` 通过。
- [ ] 文档和验收记录已同步。
