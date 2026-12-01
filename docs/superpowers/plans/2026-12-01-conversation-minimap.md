# Conversation Minimap Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** 在当前会话消息区左侧实现按轮次排列的缩略导航，悬停或键盘聚焦时预览问答，点击后定位原消息。

**Architecture:** 新增独立 `ConversationMinimap.vue`，从现有 `MessageDTO[]` 派生轮次视图模型；使用 Naive UI `NPopover` 显示纯文本预览；通过既有 `useMessageJump` 请求定位。`MessageList` 只负责挂载和留白，`ChatView` 负责执行滚动定位。

**Tech Stack:** Vue 3、TypeScript、Vite、Naive UI、Pinia（既有 store，不新增状态）。

## Global Constraints

- 只修改前端和设计文档；不修改 `internal/`、`frontend/bindings/`、事件契约、数据库或依赖。
- 一轮对话从用户消息开始，包含其后到下一条用户消息之前的所有助手消息；起始助手消息单独成轮。
- 至少两轮时显示导航；空会话和单轮会话不显示。
- 摘要仅使用 `text` parts，纯文本输出，禁止 `v-html`；提问最多 80 字，回答最多 120 字。
- 刻度点击区域至少 24×24px；支持 hover、focus、方向键、Home/End、Enter/Space 和 Escape。
- 同一时刻只显示一个预览；切换会话、跳转或卸载时清理预览和计时器。
- 不引入前端测试框架；使用基线/变更后的构建和真实交互验收。
- 不自动提交 Git；保留工作区中已有改动。

---

### Task 1: 会话轮次模型与导航组件

**Files:**
- Create: `frontend/src/components/ConversationMinimap.vue`

**Interfaces:**
- Consumes: `MessageDTO[]`、`conversationId: string | null`、`useMessageJump().request(messageId: string): void`
- Produces: 独立导航组件；内部导出无需对外暴露的类型和函数。

- [x] **Step 1: 记录基线行为**

运行 `npm run build`，确认当前前端可构建，并记录当前消息区没有会话缩略导航。这是本任务的失败基线。

- [x] **Step 2: 创建轮次视图模型**

在组件 `<script setup lang="ts">` 中定义：

```ts
type ConversationTurn = {
  id: string
  index: number
  anchorMessageId: string
  question: string
  answer: string
  status: 'streaming' | 'done' | 'error' | 'cancelled' | 'empty'
}

type MutableTurn = {
  userMessages: MessageDTO[]
  assistantMessages: MessageDTO[]
}
```

实现 `normalisePreviewText(value: string): string`：移除零宽字符、合并连续空白并 trim。实现 `truncatePreview(value: string, limit: number): string`：超长时追加 `…`。实现 `messageText(message: MessageDTO): string`：仅拼接 `type === 'text'` 的 parts 并规范化。

实现 `buildTurns(messages: MessageDTO[]): ConversationTurn[]`：

1. 遇到用户消息时新建 `MutableTurn` 并推入数组。
2. 遇到助手消息时追加到最后一轮；没有轮次时新建仅含助手消息的起始轮。
3. 忽略其他 role。
4. 每轮以首条消息 ID 作为 `id` 和 `anchorMessageId`。
5. 提问来自用户消息，回答来自助手消息；没有提问时使用“起始助手消息”。
6. 状态优先级为 `streaming > error > cancelled > empty/done`。
7. 流式回答显示“正在生成回答…”；无文字但有错误时显示最新 error part；无文字且无错误时显示“暂无文字回答”；其他无错误兜底为“回答失败”。

- [x] **Step 3: 创建导航与预览模板**

模板使用 `nav[aria-label="对话轮次导航"]`，内部为可滚动刻度轨道。每个刻度是原生 `button`，包含一个仅负责视觉的 `span.minimap-mark`。每个刻度配一个受控 `<n-popover trigger="manual" placement="right-start" :show-arrow="false">`，浮层内显示“第 N 轮”、状态、用户提问和助手回答。浮层内容节点使用 `role="tooltip"`，ID 由 Vue `useId()` 与轮次 ID 组合生成。

刻度事件：

- `@mouseenter="scheduleShow(turn)"`：150ms 后打开；已有预览时立即替换。
- `@mouseleave="scheduleHide"`：100ms 后关闭。
- `@focus="onFocus(turn)"`：立即打开并更新 roving tabindex。
- `@blur="scheduleHide"`。
- `@click="jump(turn)"`：关闭预览并调用 `useMessageJump().request(turn.anchorMessageId)`。
- `@keydown="onKeydown($event, index)"`：处理 ArrowUp、ArrowDown、Home、End，移动焦点后由 focus 事件打开预览。

轨道只保留一个 `tabindex="0"` 按钮，其余为 `-1`。组件卸载时移除 Escape 监听和全部计时器；`document` 的 Escape 监听只关闭预览，不移动焦点。

- [x] **Step 4: 创建导航样式**

`.conversation-minimap` 使用 `position: absolute`，固定在消息可视区左侧，`z-index: 3`，底部使用 `calc(var(--composer-height, 0px) + var(--fade-height) + var(--w-space-4))` 避开输入卡和渐变。轨道 `overflow-y: auto` 且隐藏滚动条，不绘制竖线，刻度组通过 `justify-content: safe center` 在可用高度内垂直居中。按钮点击区域 24×24px，可见刻度 10×1px；hover/active 时扩大到约 16×2px；`:focus-visible` 使用 2px 主色轮廓。所有颜色、圆角和阴影引用现有 `--w-*` 令牌。

- [x] **Step 5: 验证组件可构建**

运行 `npm run build`。预期 TypeScript 和 Vue 模板编译通过；若组件尚未接入，页面行为不变。

---

### Task 2: 接入消息列表与定位

**Files:**
- Modify: `frontend/src/components/MessageList.vue`
- Modify: `frontend/src/views/ChatView.vue`

**Interfaces:**
- Consumes: Task 1 的 `ConversationMinimap`。
- Produces: `MessageList` 新增必需 `conversationId: string | null` prop；`ChatView` 传入 `activeId`。

- [x] **Step 1: 在 MessageList 挂载导航**

在模板顶部引入：

```vue
<div class="message-list-wrap">
  <ConversationMinimap :messages="messages" :conversation-id="conversationId" />
  <div ref="scrollEl" class="message-list" @scroll="updateBottomFade">
```

在脚本中导入：

```ts
import ConversationMinimap from './ConversationMinimap.vue'
```

将 props 扩展为：

```ts
const props = defineProps<{ messages: MessageDTO[]; sending: boolean; conversationId: string | null }>()
```

导航组件内部在轮次不足两个时不渲染，父容器无需重复计算轮次。

- [x] **Step 2: 为轨道预留正文空间**

在 `.message-row { position: relative; }` 后增加：

```css
.message-list-wrap:has(.conversation-minimap) .inner {
  padding-left: calc(var(--w-space-6) + 32px);
}
```

保持现有 `max-width`、右侧 padding 和底部遮罩规则不变；导航覆盖层不参与文档流，不改变消息 key 和顺序。

- [x] **Step 3: 传入会话 ID**

在 `frontend/src/views/ChatView.vue` 将现有消息列表改为：

```vue
<MessageList :messages="currentMessages" :sending="sending" :conversation-id="activeId">
```

保留 footer slot 与多模型对比区域不变。

- [x] **Step 4: 让定位尊重减少动态效果**

将现有定位 watcher 中的 `scrollIntoView` 调用改为：

```ts
const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
document.querySelector<HTMLElement>(`[data-message-id="${messageId}"]`)?.scrollIntoView({
  behavior: reducedMotion ? 'auto' : 'smooth',
  block: 'center',
})
```

`nextTick()`、`consumeMessageJump()` 和跳转请求协议保持不变。

- [x] **Step 5: 构建验证**

运行 `npm run build`。预期构建通过，消息列表无新增类型错误。

---

### Task 3: 文档同步与完整验收

**Files:**
- Modify: `docs/ui-design-spec.md`
- Modify: `docs/superpowers/specs/2026-12-01-conversation-minimap-design.md`
- Modify: `docs/superpowers/plans/2026-12-01-conversation-minimap.md`

- [x] **Step 1: 更新 UI 设计规范**

在 `docs/ui-design-spec.md` 的执行步骤时间线章节后增加“会话缩略导航”章节，记录：独立左侧轨道、按轮次分组、纯文本问答预览、点击定位、键盘操作、与执行时间线的区别。将后续“全局命令面板”章节编号顺延。

- [x] **Step 2: 更新设计状态**

将设计文档状态从“待评审，未实施”改为“已批准，已实施”，日期保持不变；如果实施中发现偏差，先修订设计再修改代码。

- [x] **Step 3: 运行工程契约检查**

依次执行并确认通过：

```bash
go build ./...
go vet ./...
go test ./internal/...
gofmt -l
```

在 `frontend/` 执行：

```bash
npm run build
```

预期：所有命令成功，`gofmt -l` 无输出。

- [x] **Step 4: 真实交互验收**

在可运行的 walle 桌面界面中使用包含多轮对话的会话验证：

1. 导航刻度数量与轮次规则一致，单轮会话不显示导航。
2. hover 显示正确问答摘要，指针可移入浮层，Escape 可关闭。
3. 点击刻度定位到对应用户消息；起始助手轮定位到助手消息。
4. Tab 进入轨道后可用方向键、Home/End 浏览，Enter/Space 可跳转，焦点可见。
5. 长文本截断、空回答、错误回答、流式生成、明暗主题、最小窗口和浮层边缘翻转符合设计。
6. 切换会话后无旧预览或计时器；现有消息发送、自动滚底和输入卡不被破坏。

- [x] **Step 5: 复核工作区**

运行 `git status --short`，确认只保留本任务需要的源码、文档和构建产物策略允许的文件；删除临时验证文件，不提交 Git。
