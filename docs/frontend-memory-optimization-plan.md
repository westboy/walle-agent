# walle 前端内存治理详细实施方案

> 日期：2026-12-27
>
> 状态：Phase 0/1/2 核心已实施；2026-12-28 工作态增长修补已实施；Phase 3+ 待后续基线校准后推进
>
> 适用范围：前端渲染与缓存、消息查询接口、Run 状态对账、WebView2/Go 内存观测
>
> 工程约束：以 `.rule/` 为唯一权威；本方案只规划内存治理，不改变会话、任务、Plan、Goal、审批和工具执行的业务语义。
>
> 实施记录（2026-12-27）：已落地开发态内存诊断、大会话夹具生成器、Windows 内存测量脚本、有界 LRU、会话切换重状态释放、Run 终态清理、2/4/8/15/30 秒最多 8 次对账、消息可见性懒加载、历史 Markdown 有界缓存，以及超过 80 个布局块的长消息执行进度虚拟化。尚未实施 Phase 3 轻量消息索引/批量详情、Phase 4 外层消息虚拟化和 Phase 5 进程级治理；Windows 原生 EXE 内存矩阵仍需真机验收。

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

- [x] 当前未提交改动已确认基线，未覆盖用户工作。
- [x] 开发态内存诊断和大会话夹具可用。
- [x] 会话切换会淘汰历史重状态。
- [x] 活跃 Run、待审批和当前可见消息不被误淘汰。
- [x] Run 终态后工具输出、思考和临时指标被清理。
- [x] Run 对账有取消、退避、可见性和次数上限。
- [x] 不可见历史消息不加载 Run 输出。
- [x] 大消息执行进度实现窗口化或虚拟化。
- [x] Markdown 历史渲染缓存有界。
- [ ] 轻量消息索引和批量详情接口完成（Phase 3）。
- [x] 旧 `ListMessages` 回滚路径可用。
- [ ] Windows 原生 EXE 内存矩阵通过。
- [x] `go build ./...`、`go vet ./...`、`go test ./...` 全绿。
- [x] `pnpm --dir frontend build` 与 `pnpm --dir frontend test` 通过。
- [x] 文档和验收记录已同步。

---

## 12. 本轮实施与验收入口

- 开发态诊断：启动 `pnpm --dir frontend dev` 后，在 WebView2 调试工具读取 `window.__WALLE_MEMORY__`。快照只包含条目数、估算字节、DOM/组件计数和定时器数量，不包含消息正文、工具参数或路径。
- 大会话夹具：执行 `pnpm --dir frontend fixture:memory`，默认生成 `.cache/frontend-memory-fixture.json`；可用 `--out`、`--text-chars`、`--blocks`、`--calls` 覆盖默认的 238 万字符、2,132 个进度块和 2,189 次工具调用。
- Windows 进程测量：执行 `powershell -ExecutionPolicy Bypass -File scripts/measure-webview2-memory.ps1 -Phase before-open`；脚本只读 walle 及其子进程的 Working Set/Private Memory，不结束进程。开发版（如 GoLand 临时构建）进程名不是 `walle.exe`，用 `-ProcessNames <实际进程名>` 指定；每次采样轮次共用一个时间戳。
- 自动化回归：`pnpm --dir frontend test` 覆盖 LRU 条目/字节预算、pin/touch/evict、会话切换保护、终态清理、Run 对账上限、可见性预取、Markdown 缓存和 2,132 个执行块的虚拟窗口。
- 尚待真机验收：正式 Windows EXE 的冷启动、普通会话、超大会话、A/B 切换、30 分钟 soak 与旧 Run 注入矩阵。未完成这些测量前，不把代码预算当作实际内存达标结论。
### 12.1 自动化验证证据（2026-12-27）

| 命令 | 执行目录 | 结果 |
|---|---|---|
| `go build ./...` | 仓库根 | 退出码 0 |
| `go vet ./...` | 仓库根 | 退出码 0 |
| `set WALLE_INSECURE_MEM_KEYRING=1&& go test ./...` | 仓库根 | 退出码 0；Windows 无桌面测试使用既有内存 Keychain 回退 |
| `gofmt -l` | 仓库根 | 退出码 0，无输出 |
| `pnpm --dir frontend build` | 仓库根 | 退出码 0，类型检查与生产构建通过 |
| `pnpm --dir frontend test` | 仓库根 | 退出码 0，119 个 Vitest 文件/792 项及 23 项 Node 测试通过 |
| `pnpm --dir frontend fixture:memory` | 仓库根 | 生成 2,380,000 字符、2,132 个进度块、2,189 次工具调用 |
| PowerShell `scriptblock.Create` 语法检查 | 仓库根 | 退出码 0 |

### 12.2 重启后真机观测（2026-12-27）

- 运行实例：GoLand 开发版 `___7go_build_walle_agent.exe`（PID 16448），23:16:05 启动；前端产物 23:15:59 构建（`index-C1pxdw4W.js`），bundle 内含 `VirtualProgress` 相关代码，确认加载的是含内存治理修复的构建。
- 采样命令：`powershell -NoProfile -ExecutionPolicy Bypass -File scripts/measure-webview2-memory.ps1 -DurationSeconds 90 -IntervalSeconds 5 -Phase after-restart -ProcessNames ___7go_build_walle_agent.exe`，18 轮，23:20:35–23:22:04，WebView2 159.0.4402.55。
- 观测结果（当前会话 + 活动 Run）：
  - 渲染进程（PID 27684）：206.0–258.7 MB Working Set，末轮 209.6 MB / Private 144.1 MB；基线 645–687 MB（峰值 744 MB），约为基线的 1/3。
  - walle + WebView2 整组：642.4–695.2 MB Working Set，481–533 MB Private；基线约 1.15 GB。
  - 90 秒内无单调增长；23:20:50 出现一次 258.7 → 206.0 MB 回落（该时段无日志事件，判断为渲染进程 GC 回收），之后稳定在约 210 MB。本轮继续对话（活动 Run）时回升到约 253 MB（整组约 701 MB），仍远低于基线。
  - 启动后日志仅 1 条 WARN：`trajectory.purge_failed`（5 秒超时，`walle.db` 约 1.78 GB，属既有问题，与前端内存无关）。
- 尚未覆盖：冷启动 5 分钟、238 万字符/2,132 块大会话、A/B 切换 10 次、30 分钟 soak、旧 Run 注入；且为 GoLand 开发版而非正式 EXE 包。完成清单中“Windows 原生 EXE 内存矩阵通过”保持未勾选。

### 12.3 运行 7.5 小时后复核（2026-12-28）

- 运行实例未重启：仍是 PID 16448（23:16:05 启动），渲染进程 PID 27684，WebView2 159.0.4402.55；前端产物仍为 `index-C1pxdw4W.js`（懒加载 chunk `ChatView-DDxPC4mT.js` 含 `VirtualProgressList`）。
- 采样命令（均 `-ProcessNames ___7go_build_walle_agent.exe`，间隔 5 秒）：
  - `-DurationSeconds 90 -Phase restart-recheck`：06:42:15–06:43:45，18 轮。
  - `-DurationSeconds 180 -Phase active-run-watch`：06:46:29–06:49:29，35 轮。
  - `-DurationSeconds 180 -Phase post-run-watch`：06:50:58–06:53:58，35 轮。
- 采样期间应用处于活跃状态：会话 `3c324a81`（内存治理会话）自 06:42:03 起有 `run-1f2c2fa2…` 持续流式执行，06:42–06:50 窗口内日志含 740 次 `model.attempt`、287 次 `tool.finished`，另有会话 `14a77b3d` 的 Run 起停。
- 观测结果：

  | 窗口 | 渲染进程 WS | 渲染进程 Private | walle 整组 WS |
  |---|---|---|---|
  | restart-recheck | 452–553，均值 484 | 395–496 | 1,069–1,171，均值 1,108 |
  | active-run-watch | 499–615，均值 539 | 443–560 | 1,116–1,260，均值 1,180 |
  | post-run-watch | 524–592，均值 551 | 468–537 | 1,157–1,234，均值 1,186 |

  注：12.3 的“walle 整组”含 shell 子进程；同口径（仅 walle + WebView2）重算为 931–1,132 MB。

- 形态：锯齿状波动（06:46:45 的 602 → 06:46:56 的 499；06:48:52 的 615 → 06:49:02 的 500），为渲染进程 GC 回收，未见单调整爬升。三个窗口合并 11.7 分钟、88 个采样点，线性斜率 +6.1 MB/min，最低 452 MB、最高 615 MB。
- 对照：低于修复前基线（渲染进程 645–687 MB、峰值 744 MB），但明显高于 12.2 重启后的 206–259 MB；整组 1.07–1.26 GB 与基线约 1.15 GB 持平，仍高于 §3.2 的“超大会话 ≤ 500 MB / ≤ 700 MB”。本次采样全程有长 Run 流式输出，不构成 30 分钟空闲 soak，斜率不能作为 soak 结论。
- 未覆盖项不变：冷启动 5 分钟、238 万字符/2,132 块大会话、A/B 切换 10 次、30 分钟 soak、旧 Run 注入。

### 12.4 再次重启后复核（2026-12-28 08:51–08:56）

- 运行实例：GoLand 开发版 `___7go_build_walle_agent.exe`（PID 35424），08:06:03 启动，exe 构建时间同为 08:06:03；WebView2 159.0.4402.55；渲染进程 PID 9028。
- 构建差异：`frontend/src` 在 08:43–08:45 有另一批改动（会话完成提示：`conversationCompletion.ts`、`ConversationSidebar.vue`、`conversation.ts`），`frontend/dist` 于 08:45:54 重建（`index-BGiNR8QQ.js`），晚于本次启动，故运行实例仍是 08:06 构建。
- 采样命令（`-ProcessNames ___7go_build_walle_agent.exe`，间隔 5 秒）：
  - `-DurationSeconds 180 -Phase post-restart-idle-check`：08:51:10–08:54:10，35 轮。
  - `-DurationSeconds 90 -Phase post-run-recheck`：08:55:03–08:56:33，18 轮。
- 活动：08:06–08:51 日志 134 次 `model.attempt`、218 次 `tool.finished`、6 次 `run.started`，其中 `run-d4b8ea75`（会话 `87805723`）08:08:07–08:40:46 运行 32 分钟；采样窗口内另有 40 次 `model.attempt`、114 次 `tool.finished`。08:53:42 起仅本会话的 Run 仍在执行。
- 观测（“整组” = walle 主进程 + `msedgewebview2.exe` 子进程，不含 shell 子进程）：

  | 窗口 | 渲染进程 WS | 渲染进程 Private | walle+WebView2 整组 WS |
  |---|---|---|---|
  | post-restart-idle-check | 482.1–573.5，均值 522.3 | 421.9–515.3，均值 462.8 | 967.0–1,058.6，均值 1,008.3 |
  | post-run-recheck | 514.0–544.2，均值 531.8 | 455.7–485.8，均值 473.7 | 975.4–1,001.8，均值 990.7 |

- 对照（同口径重算 12.3 的原始采样）：12.2 重启后渲染进程 206–259、整组 642–695；12.3 三段渲染进程 452–615、整组 931–1,132；本次 482–573、整组 967–1,059，与 12.3 同处一档。
- 结论：08:06 重启后约 45 分钟、经历 6 次 Run（含一次 32 分钟长 Run）后，渲染进程已回到约 520 MB；其余 Run 结束后未见回落（514–544 MB）。12.2 的 206–259 MB 只是重启后的短暂低位，不是稳定水平；仍高于 §3.2 的“超大会话 ≤ 500 MB / 整组 ≤ 700 MB”。
- 未覆盖项不变：冷启动 5 分钟、238 万字符/2,132 块大会话、A/B 切换 10 次、30 分钟 soak、旧 Run 注入。

### 12.5 空闲后复核（2026-12-28 09:14–09:17）

- 运行实例未重启：仍是 PID 35424（08:06:03 启动），渲染进程 PID 9028，WebView2 159.0.4402.55。
- 空闲窗口：08:52:13 之后到 09:12:27 之间无新 Run（约 19 分钟）；09:12:33 单点读数渲染进程 590.1 MB Working Set / 537.9 MB Private，未回落（12.4 末轮为 514–544 MB）。
- 采样命令：`-DurationSeconds 180 -IntervalSeconds 5 -Phase post-restart-check -ProcessNames ___7go_build_walle_agent.exe`，35 轮，09:14:32–09:17:30，原始数据 `.cache/webview2-memory-0914.json`。
- 观测（“整组” = walle 主进程 + `msedgewebview2.exe` 子进程，不含 shell 子进程）：

  | 窗口 | 渲染进程 WS | 渲染进程 Private | walle+WebView2 整组 WS |
  |---|---|---|---|
  | post-restart-check | 504.6–598.3，均值 517.6 | 464.0–557.7 | 913.9–1,029.9，均值 934.8 |

- 形态：09:15:24–09:16:43 连续 16 轮（约 85 秒）稳定在 504.6 MB，无增长；09:17:04–09:17:09 升到 598.3 MB，对应会话 `87805723` 的 `run-7acf60c5`（09:16:58 启动、09:17:09 被用户取消），09:17:15 回落至 518.6 MB。
- 对照：12.4 渲染进程 482–573 均值 522.3、整组 967–1,059 均值 1,008.3；本次均值 517.6 / 934.8，处于同一水平（差异在采样波动内）。未回落到 12.2 的 206–259 MB，也仍高于 §3.2 的“超大会话 ≤ 500 MB / 整组 ≤ 700 MB”。
- 构建差异：`frontend/dist` 于 09:03:41 重建（`index-D-mK3rr9.js`、`ChatView-CkjdNHTS.js`），源码在 09:02–09:03 有改动（会话分页、完成提示）；运行实例仍是 08:06 构建，未包含这些改动。
- 未覆盖项不变：冷启动 5 分钟、238 万字符/2,132 块大会话、A/B 切换 10 次、30 分钟 soak、旧 Run 注入。

### 12.6 工作态内存增长修补（2026-12-28）

用户反馈“只要工作就会涨”，且 12.3–12.5 显示 Run 结束后渲染进程稳定在约 500–600 MB。本轮重新沿流式事件、缓存生命周期、组件派生计算和可见性链路核对，确认 Phase 0/1/2 后仍存在以下工作态放大路径：

1. **终态缺少统一墓碑**：迟到的 `tool_call`、`tool_result`、`run_file_changed`、`conversation_progress_changed` 会重新创建已清理的重状态；文件输出还可能被重新置为 `running`。
2. **流式进度每帧全量扫描**：`messageProgress.publish()` 每次 rAF 都遍历全部 `parts`、排序全部 chunk，并反复拼接正文；字节估算也随条目全量重算，形成明显 GC 压力。
3. **增量累计边界不完整**：chunk 消费后缺少“快照修订落后于已展示尾帧”的保留逻辑，首段持久化前连续增量可能回退；终态短快照也可能覆盖已展示内容。
4. **消息与进度双持**：`ListMessages` 返回的 `MessageDTO.progress` 在 ingest 后仍被消息表引用，和 `messageProgress` 形成第二份正文/工具元数据。
5. **虚拟化只限制 DOM**：`MessageProgress` 仍为全部块构建 `displayItems`、`blockRevisions`、调用索引和文件变更 Map；`VirtualProgressList` 每次滚动都重建全部前缀偏移。
6. **不可见历史仍挂载重子树**：`AssistantMessage` 的 `v-show` 不阻止 Markdown、执行时间线和工具详情组件创建。
7. **异步与生命周期边界**：输出请求淘汰后存在旧回包覆盖新请求的风险；切回会话不会恢复丢失终态事件后的对账；后台 Run 终态后缓存未及时释放；跨会话消息重载会误删其他会话的实时思考；可见性观察器重连和虚拟列表容器观察器重连存在状态丢失。

本轮修复：

- 为会话消息、消息进度和 Run 输出增加有界终态墓碑；实时文件事件仅当前/前台会话接收，迟到事件不再复活重状态。
- `messageProgress` 改为按脏片段局部发布，增量维护字节估算和已发布 UTF-8 长度；快照重建前保留未落库尾帧，终态短快照不再覆盖可见内容。
- 增加 `loaded` / `terminalSnapshotLoaded` 状态；首屏增量或缺口场景会按需回查 `GetMessageProgress`，已完整加载的终态不重复请求。
- `reloadMessages` ingest 后剥离 `MessageDTO.progress`，历史详情进入视口时再回查，消除消息表与进度 Store 的双持。
- `MessageProgress` 的展示行和内容修订改为按块对象缓存，只为实际渲染块计算；文件变更按调用键建索引，避免 `O(组数 × 变更数)`。
- 布局身份对账增加稳定事件 ID 索引，工具/正文块走快速路径，仅实时思考保留模糊对账。
- `VirtualProgressList` 使用 Fenwick 树维护动态高度，滚动查询不再重建全部偏移；高度变化和容器观察器重连均会更新窗口。
- `AssistantMessage` 不可见时只挂载轻量占位；首次 IntersectionObserver 回调前保持全部可见，重连时仅新 ID 等待首次观察，既有离屏消息保持卸载，避免占位布局污染滚动恢复或反复全量 hydration；SSR 保持原内容输出。
- Run 输出请求改用对象令牌，淘汰后的旧回包不能覆盖新请求；保留完整文件变更调用归属，避免截断 `callRefs` 破坏工具行去重。
- 切回会话时恢复 foreground/活跃任务对账，并在重载失败时也尝试收敛；后台 Run 终态后释放重缓存；思考清理限定在本次会话消息范围；后台子任务轻量摘要保持原有契约。
- Markdown 缓存字节估算同时计入原文和 HTML，超大原文不再绕过 8 MB 预算。

验证证据：

| 命令 | 执行目录 | 结果 |
|---|---|---|
| `pnpm --dir frontend build` | 仓库根 | 退出码 0，类型检查与生产构建通过 |
| `pnpm --dir frontend test` | 仓库根 | 退出码 0，119 个 Vitest 文件/830 项及 23 项 Node 测试通过 |
| `go build ./...` | 仓库根 | 退出码 0 |
| `go vet ./...` | 仓库根 | 退出码 0 |
| `set WALLE_INSECURE_MEM_KEYRING=1&& go test -p 1 ./...` | 仓库根 | 退出码 0；并行全量运行时仅日志测试出现一次环境性失败，单独复跑与串行全量均通过 |
| `gofmt -l internal/services/chat_service.go internal/storage/conversation_repo.go internal/workspace/workspace.go` | 仓库根 | 退出码 0，无输出 |

真机说明：本轮构建已生成新的 `frontend/dist`，但当前运行中的 WebView2 实例仍是重启前加载的旧产物，因此**尚未取得修补后的 Windows 进程内存数据**。需重启 walle 后重跑冷启动、活动 Run、A/B 切换和 30 分钟 soak；Phase 3 轻量消息索引、Phase 4 外层消息虚拟化和 Phase 5 进程级治理仍未实施。
### 12.7 可见性懒加载后的滚动回归修复（2026-12-28）

用户反馈重启后出现“打开会话停在中间”和“回到最新无效”。本轮确认回归发生在 `MessageList` 的滚动状态机，而不是 WebView2 进程管理：

1. 首次挂载完成前的早期 `scroll` 会写入尚未恢复的 `messageScrollTop`，覆盖 `null` 或原阅读位置。
2. 原“回到最新”使用平滑滚动，途中每次 `scroll` 都把跟随意图改为 `false`；随后懒加载或虚拟列表改变高度，`ResizeObserver` 按旧阅读锚点把视图拉回中间。
3. 仅内容高度变化、`scrollTop` 未动的布局更新被误判为普通滚动，导致新会话定位到底部后仍可能停在中间。
4. 保存位置超出当前占位高度可到达范围时，临时截断值被立即持久化，后续 hydration 把临时末尾当成用户选择。
5. 滚动恢复与持久化只按 `conversationId` 判断，没有按 `workspace.stateKey` 隔离，切换同一会话的工作区状态时可能串用阅读位置。

修复措施：

- 恢复完成前不持久化滚动位置；保存位置超出占位高度时进入 `pendingRestore`，等待真实 hydration 后再恢复，期间不覆盖原锚点。
- 区分用户滚动、外部跳转和纯高度变化：用户滚动优先；`scrollTop` 实际变化时退出尾部跟随；仅高度变化且位置未动时保留跟随。
- “回到最新”改为即时定位，避免平滑动画与迷你导航、任务定位等外部跳转竞争；`scrollend` 统一按真实位置收敛状态。
- 普通内容点击和按钮空格键不再取消阅读位置恢复；只把滚轮、触摸、滚动条拖动和实际滚动键视为用户滚动意图。
- 滚动恢复与持久化增加 `workspace.stateKey` 守卫，切换工作区状态时恢复对应阅读位置。

回归测试：新增 `frontend/src/components/MessageList.scroll.test.ts`，覆盖早期滚动、即时回底、懒加载增高、用户上翻与高度变化同帧、超范围阅读位置、普通点击、外部跳转、pendingRestore 期间导航和 stateKey 切换，共 10 项。

验证证据：

| 命令 | 执行目录 | 结果 |
|---|---|---|
| `pnpm --dir frontend build` | 仓库根 | 退出码 0，类型检查与生产构建通过 |
| `pnpm --dir frontend test` | 仓库根 | 退出码 0，121 个 Vitest 文件/853 项及 23 项 Node 测试通过 |
| `go build ./...` | 仓库根 | 退出码 0 |
| `go vet ./...` | 仓库根 | 退出码 0 |
| `set WALLE_INSECURE_MEM_KEYRING=1&& go test -p 1 ./...` | 仓库根 | 退出码 0；首次运行在 300 秒工具上限处终止，已完成包进入缓存，重跑全量通过 |

真机说明：本轮已重新生成 `frontend/dist`。仍需重启 walle 后在目标大会话上复核“首次打开定位、回到最新、用户上翻后流式追加、迷你导航/任务定位、右侧工作区开合”五项滚动行为；自动测试不能替代 Windows 原生 WebView2 验收。

### 12.8 流式输出时拖拽滚动条闪动修复（2026-12-28）

用户反馈“对话输出的时候向上拉滚动条，页面会闪动”。本轮定位到 `MessageList` 的阅读锚点补偿与用户拖拽互相争抢：

1. `rememberPosition` 用 `elementsFromPoint` 记录视口顶部段落的 `offset`，但锚点没有记录捕获时的 `scrollTop`。
2. 流式输出每帧都会让 `inner` 增高，`ResizeObserver` 调度 `keepPositionOnResize`；该回调比本帧 `scroll` 事件注册的 `rememberPosition` 更早入队，因此它总是拿“上一帧”的锚点计算 `delta`。
3. 用户拖拽滚动条时，`scrollTop` 已经在本帧移动，`delta` 恰为负的位移量，`el.scrollTop += delta` 把视图拉回上一帧的位置；下一次指针移动又把位置推回指针处，如此每帧往复，表现为页面和滚动条滑块闪动、拖拽粘滞。
4. 空闲时没有 `ResizeObserver` 触发，所以该问题只在流式输出（或任何内容持续增高）时出现，与反馈完全一致。

修复措施：

- `readingAnchor` 增加 `scrollTop` 字段，新增 `captureReadingAnchor(el)` 统一捕获段落/块偏移与捕获位置。
- `keepPositionOnResize` 中先比较 `el.scrollTop` 与锚点记录的 `scrollTop`：位置已被用户拖拽或外部导航改变时丢弃过期锚点、按当前视口重建，**不执行补偿**；只有位置未变（纯内容增高）时才按锚点补偿，并在补偿后同步锚点位置。
- 补偿被边界截断时同样以真实 `el.scrollTop` 回写锚点，避免下一帧误判。

回归测试：`frontend/src/components/MessageList.scroll.test.ts` 新增 3 项（共 13 项）：

- `拖拽滚动条时过期的阅读锚点不会把视图拉回`：修复前断言 4000 实得 5000。
- `连续拖拽多帧时位置单调跟随指针，不来回抖动`：修复前第一帧即被拉回 5000。
- `内容在视口上方增长且用户未移动时仍按锚点补偿`：确认正常锚点补偿未被削弱。

验证证据：

| 命令 | 执行目录 | 结果 |
|---|---|---|
| `pnpm --dir frontend build` | 仓库根 | 退出码 0，`vue-tsc --noEmit` 与生产构建通过 |
| `pnpm --dir frontend test` | 仓库根 | 退出码 0，124 个 Vitest 文件/873 项及 23 项 Node 测试通过 |

真机说明：本轮已重新生成 `frontend/dist`，需重启 walle 后在流式输出过程中拖拽滚动条复核（上拉、下拉、停住后再继续、拖回底部恢复跟随）。

### 12.9 流式滚动抖动的二次修复（2026-12-28）

用户反馈 12.8 后“还是抖动”。本轮确认上一轮只处理了 `MessageList` 的旧阅读锚点，没有覆盖真实 WebView2 的原生滚动条事件路径，且虚拟列表仍保留独立的程序化补偿。

根因：

1. WebView2 拖拽原生滚动条时可能只派发 `scroll`，不保证先派发可识别的 `pointerdown`/`wheel`；原逻辑无法可靠进入“用户滚动中”状态。
2. `VirtualProgressList.onParentScroll` 只在下一帧更新 `followingBottom`，流式高度变化触发的 `ResizeObserver` 可能先读到旧的“跟随底部”状态，把视图拉回尾部。
3. 虚拟列表把新进入窗口块的首次高度测量也当作锚点修正；这类测量是导航结果，不是内容增长，会在拖拽时回跳。
4. 虚拟列表原补偿取 `offsetAt(index)`（块起点），高度变化前后差值始终为 0，实际补偿未生效；应为 `offsetAt(index + 1)`（块终点）。
5. 新末条消息会无条件触发贴底，即使用户正在上翻。
6. 首次 `IntersectionObserver` 回调前按完整正文恢复位置，随后离屏消息卸载、高度收缩，可能把保存位置钳制到中间或底部；缓存会话切换也不会重新等待当前观察批次稳定。

修复措施：

- 新增 `useMessageScrollInteraction` 共享状态，记录用户滚动中与组件自身程序化滚动的预期 `scrollTop`；只有非预期的 `scrollTop` 变化才判定为用户/原生滚动。
- `MessageList` 在滚轮、触摸、键盘、滚动条拖拽及原生 `scroll` 期间冻结阅读锚点和尾部补偿；停止后重新捕获锚点。程序化恢复、回底和锚点补偿均登记预期位置，避免被误判为用户滚动。
- `VirtualProgressList` 在 `scroll` 事件中同步更新底部状态；用户滚动期间不写父容器 `scrollTop`，首次测量不做位置修正，空闲时真实高度变化按块终点偏移补偿。
- 新消息只在用户没有滚动且允许跟随时贴底。
- `useMessageVisibility` 分离 `initialized`（是否已完成首次可见性回调）与 `settled`（当前观察批次是否稳定）；消息列表按当前批次延迟恢复，用户提前滚动或点击“回到最新”会取消延迟恢复。
- 虚拟列表观察器改为观察渲染 ID 签名，仅在窗口条目变化时重绑，避免每次滚动都断开并重连观察器、重复测量全部渲染项。
- 虚拟列表异步测量增加卸载守卫，避免卸载后的回调继续修改滚动位置。

回归测试：

- `MessageList.scroll.test.ts` 增至 16 项，新增首次可见性稳定前延迟恢复、用户提前滚动取消恢复、持续拖拽期间不补偿等用例。
- 新增 `VirtualProgressList.scroll.test.ts` 4 项，覆盖首次测量不修正、用户滚动期间不修正、空闲时真实高度变化补偿、仅收到原生 `scroll` 时立即退出尾部跟随。
- `useMessageVisibility.test.ts` 锁定 `settled` 在观察批次开始与回调完成后的状态转换。

验证证据：

| 命令 | 执行目录 | 结果 |
|---|---|---|
| `pnpm --dir frontend build` | 仓库根 | 退出码 0，类型检查与生产构建通过 |
| `pnpm --dir frontend test` | 仓库根 | 退出码 0，125 个 Vitest 文件/880 项及 23 项 Node 测试通过 |
| `go build ./...` | 仓库根 | 退出码 0 |
| `go vet ./...` | 仓库根 | 退出码 0 |
| `set WALLE_INSECURE_MEM_KEYRING=1&& go test -p 1 -timeout 240s ./internal/agent` | 仓库根 | 退出码 0，234.641s |
| `set WALLE_INSECURE_MEM_KEYRING=1&& go test -p 1 ./internal/services` | 仓库根 | 退出码 0，49.957s |
| `set WALLE_INSECURE_MEM_KEYRING=1&& go test -p 1`（其余内部包与 `scripts` 分组） | 仓库根 | 退出码 0；其余包通过或命中缓存 |
| `gofmt -l internal` | 仓库根 | 报告既有 `internal/tools/call_admission_test.go` 未格式化；本轮未改 Go 文件 |
| `git diff --check` | 仓库根 | 报告既有 `frontend/src/components/ThinkingDisclosure.test.ts:107` 文件末尾空行；本轮未改该文件 |

真机说明：本轮已重新生成 `frontend/dist`。仍需重启 walle，在长消息流式输出时复核“原生滚动条上拉/下拉、停住后继续、滚轮上拉、拖回底部恢复跟随、回到最新、缓存会话切换”。自动测试不能替代 Windows 原生 WebView2 验收。

### 12.10 滚轮阅读历史消息卡顿与闪动修复（2026-12-28）

用户反馈 12.9 后“上下滑动鼠标看历史消息还是卡顿闪动”。本轮重新审查滚轮、懒加载 hydration、虚拟进度测量和阅读锚点，确认问题不是 WebView2 进程开销，也不是单一补偿函数，而是以下链路叠加。

根因：

1. `MessageList` 在 12.9 把滚轮、惯性滚动和原生滚动条拖拽统一当作“用户滚动中”，并在该状态下冻结全部阅读锚点补偿。滚轮经过正在 hydration 的历史消息时，占位高度变为真实高度，视口内容会被直接推走，表现为闪动。
2. `AssistantMessage` 的离屏占位高度只按字符数估算并封顶 1200px，与真实 Markdown、执行进度高度差异很大；每次进入/离开预取窗口都会撑开或收缩整条消息。
3. `VirtualProgressList` 随重子树卸载后丢失已测高度，重新挂载又退回 48px/160px 的固定估值；高度再次变化会推动外层滚动位置。
4. 虚拟列表对“新进入窗口且位于视口上方的块”跳过首次测量补偿。高度从估值修正为真实值时，下方可见块会整体位移。
5. 虚拟列表每个高度测量分别安排 `nextTick` 补偿，同一块同一帧多次测量时，多个回调都读取最终几何数据，可能重复应用净高度变化。
6. `useMessageVisibility` 的消息 ID watcher 每次返回新数组，流式输出替换消息对象时会断开并重建 `IntersectionObserver`，造成额外的可见性回调和 hydration 抖动。

修复措施：

- `MessageList` 区分滚轮/惯性滚动与原生滚动条拖拽；仅拖拽冻结程序化补偿，滚轮期间仍按阅读锚点补偿布局位移。
- 阅读锚点同步记录用户滚动位移，只补偿随后发生的布局变化，不再把用户的滚轮位移当作过期锚点拉回。
- `AssistantMessage` 在重子树卸载前捕获真实高度，离屏占位复用该高度；首次无测量值时才使用原估算回退。
- 消息组件保留虚拟进度已测高度 Map，重新进入视口时沿用真实几何，不再从估值重新撑开。
- 虚拟列表对视口上方块的首次测量和真实高度变化统一补偿；同一帧的多次测量合并为一次净高度补偿。
- `useMessageVisibility` 改为观察消息 ID 结构签名；正文对象变化但 ID 不变时不再重建观察器。

回归测试：

- 新增观察器“内容变化但 ID 不变不重建”用例。
- 新增离屏占位复用真实高度用例。
- 新增滚轮期间上方内容增长补偿、滚轮位移与布局增长同帧、底部向上滚轮在 `scroll` 事件前退出尾部跟随用例。
- 更新虚拟列表首次测量、拖拽抑制、空闲补偿和重复测量用例，新增重新挂载高度缓存用例；`MessageProgress` 增加高度缓存透传断言。
- 修复前定向测试复现 8 个失败；修复后 4 个滚动/可见性相关测试文件共 31 项全部通过，`MessageProgress` 的 14 项亦通过。

验证证据：

| 命令 | 执行目录 | 结果 |
|---|---|---|
| `pnpm --dir frontend build` | 仓库根 | 退出码 0，类型检查与生产构建通过 |
| `pnpm --dir frontend test` | 仓库根 | 退出码 0，125 个 Vitest 文件/889 项及 23 项 Node 测试通过 |
| `go build ./... && go vet ./...` | 仓库根 | 退出码 0 |
| `set WALLE_INSECURE_MEM_KEYRING=1&& go test -p 1 -timeout 240s ./...` | 仓库根 | 退出码 0，全部 Go 包通过或命中缓存 |
| `gofmt -l .` | 仓库根 | 报告既有 `.cache/pptxgen/main.go`、`internal/tools/call_admission_test.go` 未格式化；本轮未改 Go 文件 |
| `git diff --check` | 仓库根 | 仍报告既有 `frontend/src/components/ThinkingDisclosure.test.ts:107` 文件末尾空行；本轮未改该文件 |

真机说明：本轮已重新生成 `frontend/dist`。仍需重启 walle，在长历史会话中连续滚轮上拉/下拉、停在中间、流式输出同时滚动、拖原生滚动条、滚回底部恢复跟随，并复核右侧工作区开合；自动测试不能替代 Windows 原生 WebView2 验收。

### 12.11 可见性懒加载后的加载性能回退修复（2026-12-28）

用户反馈 12.10 后“加载感觉变慢了”。本轮重新检查首屏、历史进出视口和流式更新路径，确认不是接口变慢，而是前端在加载与渲染阶段做了重复工作。

根因：

1. `useMessageVisibility` 在首次 `IntersectionObserver` 回调前把所有消息视为可见，长会话会先 hydration 全部历史助手消息，触发一轮 Markdown 渲染、进度读取和 Run 输出请求，随后再把离屏内容卸载。
2. 消息 ID 结构变化时，`IntersectionObserver` 整体断开并重新观察所有行；新增一条消息也会产生整列表观察器 churn。
3. `VirtualProgressIndex.setItems()` 每次流式布局更新都按 `O(n log n)` 重建整棵 Fenwick 树，并重新读取全部进度块估值；实际流式更新通常只追加或替换尾块。
4. `VirtualProgressList` 窗口变化时整体断开 `ResizeObserver`，再重新观察根节点、父滚动容器和全部渲染项；内联函数 ref 还会在重渲染时重复解绑/绑定已有项。
5. `buildProgressLayout()` 的 `thinkingStartsBoundary()` 对每个思考片段向后扫描，连续思考场景退化为 `O(n²)`；1,500 个思考片段的回归用例读取 `kind` 达 1,130,254 次。
6. `ConversationMinimap` 通过 `messageDisplayText()` 拼接百万字历史正文后再截断，首屏与 Run 收尾重载都会产生不必要的大字符串分配。
7. `AssistantMessage` 的 `v-show` 先求值 `hasBody`，即使当前是离屏占位，也会提前扫描完整 `parts` 正文。

修复措施：

- 首次可见性回调前只显示占位；初始化完成后新消息仍在首次回调前暂时可见，避免新行空白。SSR 与不支持 `IntersectionObserver` 的环境仍回退为全部可见。
- 可见性观察器改为增量 `observe`/`unobserve`，新增或移除消息时不再重连整个列表。
- 虚拟高度索引增加尾块追加/替换快速路径，保留已有 Fenwick 节点；一般重建改为线性建树。追加块时也不再遍历全部 ID 清理高度缓存。
- 虚拟列表 `ResizeObserver` 改为增量观察新进入窗口的条目，并使用按块 ID 缓存稳定函数 ref，避免重渲染重复解绑/绑定。
- 思考边界改为一次逆序预处理，保持原有分组语义并降为线性扫描；补充“普通工具批次截断更后面审批边界”的回归用例。
- 迷你导航改用有界 `messagePreviewText()`，命中前缀长度后停止读取，不再拼接完整历史正文。
- `AssistantMessage` 在离屏分支优先显示轻量占位，只有 hydration 后才求值完整正文与执行摘要。

回归证据：

- 修复前新增的性能契约测试共复现 8 个失败；修复后相关 9 个测试文件 82 项全部通过。
- 1,500 个连续思考片段的 `kind` 读取从 1,130,254 次降至 100,000 次以下。
- 10,000 块追加或替换尾块时，历史块估值读取从 10,000 次降至 1 次以下。
- 新增虚拟索引顺序追加、尾部替换、中段插入/删除和高度更新用例，与纯函数窗口结果逐项一致。
- 完整前端测试：125 个 Vitest 文件、902 项测试及 23 项 Node 测试通过。
- `pnpm --dir frontend build`、`go build ./...`、`go vet ./...`、`set WALLE_INSECURE_MEM_KEYRING=1&& go test -p 1 ./...` 均通过。
- `git diff --check` 通过；`gofmt -l internal cmd` 仅报告既有未格式化文件 `internal/tools/call_admission_test.go`，本轮未修改 Go 文件。

真机说明：本轮已重新生成 `frontend/dist`。仍需重启 walle，在目标长会话上复核“首次打开、回到最新、连续滚轮、流式输出同时滚动、A/B 切换”的加载耗时与滚动稳定性；自动测试不能替代 Windows 原生 WebView2 验收。
