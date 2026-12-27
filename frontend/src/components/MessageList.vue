/* MessageList：消息流容器。新消息/流式增量时自动滚底；
 * 滚动未到底部时在底部显示渐变遮罩，避免内容被容器硬切。 */
<template>
  <div class="message-list-wrap">
    <ConversationMinimap
      :messages="messages"
      :conversation-id="conversationId"
      @visible-change="(visible) => emit('minimap-visibility', visible)"
    />
    <div ref="scrollEl" class="message-list" @scroll="onScroll">
      <div ref="innerEl" class="inner">
        <div
          v-for="m in messages"
          :key="m.id"
          class="message-row"
          :class="m.role"
          :data-message-id="m.id"
        >
          <div v-if="m.autoContinuation" class="auto-continuation">自动续作</div>
          <div v-else-if="m.goalSystemTurn" class="auto-continuation goal-continuation">目标进度 · 第 {{ m.goalTurn }} 轮</div>
          <UserMessage v-else-if="m.role === 'user'" :message="m" :conversation-id="conversationId" />
          <AssistantMessage
            v-else-if="m.role === 'assistant'"
            :message="m"
            :plan-version="cards.versions.get(m.id)"
            :message-task="decisions.inline.get(m.id)"
            :needs-review="decisions.review.has(m.id)"
            :task-submitting="taskSubmitting"
            :conversation-id="conversationId"
            @task-action="(action, task) => emit('task-action', action, task)"
          >
            <template v-if="cards.inline.has(m.id)" #plan>
              <slot name="plan" :plan="cards.inline.get(m.id)!" />
            </template>
          </AssistantMessage>
        </div>
        <slot v-for="plan in cards.pending" :key="plan.id" name="plan" :plan="plan" />
        <details v-if="decisions.unlinked.length" :key="conversationId ?? ''" class="unlinked-tasks">
          <summary>其他待处理任务 · {{ decisions.unlinked.length }}</summary>
          <TaskDecisionCard
            v-for="task in decisions.unlinked" :key="task.id" :task="task" :submitting="taskSubmitting"
            @task-action="(action, target) => emit('task-action', action, target)"
          />
        </details>
        <slot name="footer" />
      </div>
    </div>
    <n-tooltip v-if="showBottomFade" placement="top" :show-arrow="false">
      <template #trigger>
        <button type="button" class="scroll-latest" aria-label="回到最新" @click="scrollToLatest">
          <Icon name="chevron-down" aria-hidden="true" />
        </button>
      </template>
      回到最新
    </n-tooltip>
    <div v-if="showBottomFade" class="bottom-fade" aria-hidden="true"></div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch, nextTick } from 'vue'
import UserMessage from './UserMessage.vue'
import AssistantMessage from './AssistantMessage.vue'
import TaskDecisionCard from './TaskDecisionCard.vue'
import ConversationMinimap from './ConversationMinimap.vue'
import Icon from './Icon.vue'
import type { ConversationTaskDTO, MessageDTO, PlanDTO, PlanVersionDTO } from '@/api'
import { taskNeedsDecision, type TaskAction } from '@/composables/taskPresentation'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useWorkspaceStore } from '@/stores/workspace'
import { messageAtBottom, restoreMessageScrollTop, shouldFollowMessageTail } from '@/composables/messageScroll'

const props = defineProps<{ messages: MessageDTO[]; plans: PlanDTO[]; sending: boolean; conversationId: string | null; taskSubmitting?: string }>()
const taskStore = useConversationTasksStore()
const decisions = computed(() => {
  const inline = new Map<string, ConversationTaskDTO>()
  const review = new Set<string>()
  const unlinked: ConversationTaskDTO[] = []
  const replies = new Map(props.messages.filter(m => m.role === 'assistant' && m.runId).map(m => [m.runId, m]))
  for (const task of taskStore.lists[props.conversationId ?? ''] ?? []) {
    if (task.conversationId !== props.conversationId || task.planId || task.goalId) continue
    // 续作后只在最近一次执行上提供操作。没有来源时不按消息顺序猜测。
    const reply = replies.get(task.lastRunId)
    if (reply?.status === 'streaming') continue
    if (reply && task.status === 'needs_review') review.add(reply.id)
    if (!taskNeedsDecision(task)) continue
    if (reply) inline.set(reply.id, task)
    else unlinked.push(task)
  }
  return { inline, review, unlinked }
})
const cards = computed(() => {
  const inline = new Map<string, PlanDTO>()
  const versions = new Map<string, PlanVersionDTO>()
  const pending: PlanDTO[] = []
  const generations = new Map(props.messages.filter(m => m.planGenerationId).map(m => [m.runId, m]))
  for (const plan of props.plans) {
    // 实施结束后 generationRunId 可能指向实施 Run，已发布版本仍保留真实的生成来源。
    let anchor = generations.get(plan.generationRunId)
    for (const version of plan.versions) {
      const message = generations.get(version.planningRunId)
      if (!message) continue
      if (version.version === plan.currentVersion) anchor ??= message
      versions.set(message.id, version)
    }
    if (anchor) inline.set(anchor.id, plan)
    else pending.push(plan)
  }
  return { inline, versions, pending }
})
const emit = defineEmits<{
  (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void
  (e: 'minimap-visibility', visible: boolean): void
}>()
const workspaceStore = useWorkspaceStore()
const scrollEl = ref<HTMLElement>()
const innerEl = ref<HTMLElement>()
const showBottomFade = ref(false)
let resizeObserver: ResizeObserver | undefined
let resizeFrame = 0
let scrollFrame = 0
let restoredConversation: string | null = null
let followingBottom = false
let readingAnchor: { paragraph: HTMLElement; block: HTMLElement; offset: number; blockOffset: number } | undefined

function onScroll(): void {
  const el = scrollEl.value
  if (!el) return
  followingBottom = messageAtBottom(el.scrollTop, el.clientHeight, el.scrollHeight)
  updateBottomFade()
  if (workspaceStore.activeConversationId === props.conversationId) {
    workspaceStore.setMessageScrollTop(el.scrollTop)
  }
  if (scrollFrame) return
  scrollFrame = requestAnimationFrame(() => {
    scrollFrame = 0
    rememberPosition()
  })
}

function updateBottomFade() {
  const el = scrollEl.value
  if (!el) {
    showBottomFade.value = false
    return
  }
  const overflow = el.scrollHeight > el.clientHeight + 2
  showBottomFade.value = overflow && !isAtBottom(el)
}

function isAtBottom(el: HTMLElement): boolean {
  return messageAtBottom(el.scrollTop, el.clientHeight, el.scrollHeight)
}

function scrollToLatest(): void {
  const el = scrollEl.value
  if (!el) return
  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  followingBottom = true
  el.scrollTo({ top: el.scrollHeight, behavior: reducedMotion ? 'auto' : 'smooth' })
}

function rememberPosition(): void {
  const el = scrollEl.value
  const inner = innerEl.value
  if (!el || !inner || !el.clientHeight) return
  followingBottom = isAtBottom(el)
  readingAnchor = undefined
  if (followingBottom || typeof document.elementsFromPoint !== 'function') return
  const viewport = el.getBoundingClientRect()
  const hit = document.elementsFromPoint(viewport.left + viewport.width / 2, viewport.top + 12)
    .find((node) => node !== inner && inner.contains(node))
  const block = hit?.closest<HTMLElement>('[data-progress-anchor], .message-row')
  if (!block) return
  const paragraph = hit?.closest<HTMLElement>('p, pre, li, h1, h2, h3, h4') ?? block
  readingAnchor = {
    paragraph, block,
    offset: paragraph.getBoundingClientRect().top - viewport.top,
    blockOffset: block.getBoundingClientRect().top - viewport.top,
  }
}

function scheduleKeepPositionOnResize(): void {
  if (resizeFrame) return
  resizeFrame = requestAnimationFrame(() => {
    resizeFrame = 0
    keepPositionOnResize()
  })
}

function keepPositionOnResize(): void {
  const el = scrollEl.value
  if (el && el.clientHeight && restoredConversation === props.conversationId &&
      workspaceStore.activeConversationId === props.conversationId) {
    if (followingBottom) {
      el.scrollTop = el.scrollHeight
    } else if (readingAnchor?.block.isConnected && innerEl.value?.contains(readingAnchor.block)) {
      const { paragraph, block, offset, blockOffset } = readingAnchor
      const paragraphStillExists = paragraph.isConnected && block.contains(paragraph)
      const top = (paragraphStillExists ? paragraph : block).getBoundingClientRect().top
      const delta = top - el.getBoundingClientRect().top - (paragraphStillExists ? offset : blockOffset)
      if (Math.abs(delta) >= 1) el.scrollTop += delta
    }
  }
  updateBottomFade()
}

function restoreConversationPosition(): void {
  const el = scrollEl.value
  if (!el) return
  el.scrollTop = restoreMessageScrollTop(workspaceStore.state.messageScrollTop, el.scrollHeight, el.clientHeight)
  restoredConversation = props.conversationId
  followingBottom = isAtBottom(el)
  readingAnchor = undefined
  updateBottomFade()
}

// 只观察 O(1) 的结构信号；正文高度变化由 ResizeObserver 处理，避免长列表逐增量遍历。
watch(
  [
    () => props.conversationId,
    () => props.messages.length,
    () => props.messages.at(-1)?.id,
    () => props.messages.at(-1)?.parts.length,
    () => workspaceStore.stateKey,
  ],
  async ([conversationId, , lastId], [previousConversationId, , previousLastId], onCleanup) => {
    if (props.messages.length === 0) {
      restoredConversation = conversationId
      return
    }
    const el = scrollEl.value
    if (!el) return
    const conversationChanged = conversationId !== previousConversationId || restoredConversation !== conversationId
    let current = true
    onCleanup(() => { current = false })
    await nextTick()
    if (!current || scrollEl.value !== el) return
    if (conversationChanged) {
      restoreConversationPosition()
    } else if (shouldFollowMessageTail(false, lastId !== previousLastId, isAtBottom(el))) {
      el.scrollTop = el.scrollHeight
      followingBottom = true
    }
    rememberPosition()
    updateBottomFade()
  },
)

onMounted(async () => {
  await nextTick()
  if (restoredConversation !== props.conversationId) {
    if (props.messages.length > 0) restoreConversationPosition()
    else restoredConversation = props.conversationId
  }
  rememberPosition()
  resizeObserver = new ResizeObserver(scheduleKeepPositionOnResize)
  if (scrollEl.value) resizeObserver.observe(scrollEl.value)
  if (innerEl.value) resizeObserver.observe(innerEl.value)
  updateBottomFade()
})

onBeforeUnmount(() => {
  resizeObserver?.disconnect()
  if (resizeFrame) cancelAnimationFrame(resizeFrame)
  if (scrollFrame) cancelAnimationFrame(scrollFrame)
})
</script>

<style scoped>
.message-list-wrap {
  --fade-height: 56px;
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  container-type: inline-size;
}
.message-list {
  --message-scroll-thumb: transparent;
  flex: 1;
  overflow-y: auto;
  overflow-anchor: none;
  overscroll-behavior: contain;
  scrollbar-width: thin;
  scrollbar-gutter: stable;
  scrollbar-color: var(--message-scroll-thumb) transparent;
  transition: scrollbar-color 0.2s ease;
}
.message-list:is(:hover, :focus-within, :active) { --message-scroll-thumb: var(--w-scrollbar-thumb); }
.message-list::-webkit-scrollbar { width: var(--w-scrollbar-size); }
.message-list::-webkit-scrollbar-track { background: transparent; }
.message-list::-webkit-scrollbar-button {
  display: none;
  width: 0;
  height: 0;
}
.message-list::-webkit-scrollbar-thumb {
  background: var(--message-scroll-thumb);
  border-radius: 999px;
  transition: background 0.2s ease;
}
.message-list:hover::-webkit-scrollbar-thumb,
.message-list:focus-within::-webkit-scrollbar-thumb,
.message-list:active::-webkit-scrollbar-thumb { background: var(--w-scrollbar-thumb); }
.inner {
  position: relative;
  width: min(100%, var(--w-chat-column-outer-width));
  margin: 0 auto;
  padding: var(--w-space-6) var(--w-chat-gutter) calc(var(--composer-height, 0px) + var(--fade-height) + var(--w-space-4)) calc(var(--w-chat-gutter) + var(--w-chat-track-space));
}
.message-row { position: relative; }
.auto-continuation { display: flex; align-items: center; gap: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.auto-continuation::before, .auto-continuation::after { content: ''; height: 1px; background: var(--w-color-border); flex: 1; }
.unlinked-tasks { margin-bottom: var(--w-space-3); }
.unlinked-tasks summary { cursor: pointer; font-size: var(--w-font-size-sm); color: var(--w-color-text-2); }
.scroll-latest {
  position: absolute;
  left: calc(50% - var(--w-chat-track-space) / 2 - 3px);
  right: auto;
  margin-inline: 0;
  transform: translateX(-50%);
  /* 输入区高度已包含状态行和顶部的 12px 留白。 */
  bottom: var(--composer-height, var(--w-space-3));
  z-index: 4;
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: 1px solid var(--w-color-border);
  border-radius: 999px;
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  box-shadow: var(--w-shadow-pop);
  cursor: pointer;
  animation: latest-fade-in 150ms ease;
  transition: color 150ms ease, background-color 150ms ease, border-color 150ms ease;
}
@keyframes latest-fade-in { from { opacity: 0; } }
.scroll-latest:hover {
  background: var(--w-color-surface);
  border-color: var(--w-color-primary);
  color: var(--w-color-selected-text);
}
.scroll-latest:focus-visible {
  outline: 2px solid var(--w-color-primary);
  outline-offset: 2px;
}
.scroll-latest .w-icon { width: var(--w-icon-size); height: var(--w-icon-size); }
@media (prefers-reduced-motion: reduce) {
  .scroll-latest { animation: none; transition: none; }
}
.bottom-fade {
  position: absolute;
  left: 0;
  right: 8px;
  bottom: 0;
  height: calc(var(--composer-height, 0px) + var(--fade-height));
  z-index: 2;
  pointer-events: none;
  /* 上方渐变，输入卡后方一直到窗口底部不透明，避免消息透出 */
  background: linear-gradient(
    to bottom,
    transparent 0,
    var(--w-chat-bg) var(--fade-height),
    var(--w-chat-bg) 100%
  );
}
</style>
