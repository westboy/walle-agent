/* MessageList：消息流容器。新消息/流式增量时自动滚底；
 * 滚动未到底部时在底部显示渐变遮罩，避免内容被容器硬切。 */
<template>
  <div class="message-list-wrap">
    <ConversationMinimap
      :messages="messages"
      :conversation-id="conversationId"
      @visible-change="(visible) => emit('minimap-visibility', visible)"
    />
    <div
      ref="scrollEl"
      class="message-list"
      @scroll="onScroll"
      @wheel="onUserScroll"
      @touchmove="onUserScroll"
      @pointerdown="onScrollbarPointerDown"
      @keydown="onScrollKey"
      @scrollend="onScrollEnd"
    >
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
            :visible="isMessageVisible(m.id)"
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
import { useMessageVisibility } from '@/composables/useMessageVisibility'
import { useMessageScrollInteractionState } from '@/composables/useMessageScrollInteraction'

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
const scrollInteraction = useMessageScrollInteractionState(() => markUserScroll())
const userScrolling = scrollInteraction.active
const { settled: visibilitySettled, isVisible: isMessageVisible } = useMessageVisibility(scrollEl, computed(() => props.messages))
const showBottomFade = ref(false)
let resizeObserver: ResizeObserver | undefined
let resizeFrame = 0
let scrollFrame = 0
let userScrollTimer: number | undefined
let stopVisibilityRestore: (() => void) | undefined
let scrollbarDragging = false
let restoredConversation: string | null = null
let restoredStateKey = ''
let pendingRestore: { stateKey: string; savedTop: number } | undefined
let followingBottom = false
let scrollingToLatest = false
let lastScrollHeight = 0
let lastScrollTop: number | null = null
let readingAnchor: ReadingAnchor | undefined

interface ReadingAnchor {
  paragraph: HTMLElement
  block: HTMLElement
  offset: number
  blockOffset: number
  /** 捕获时的 scrollTop：位置变了说明用户拖拽或外部导航已接管，锚点不能再用于补偿。 */
  scrollTop: number
}

function persistScrollTop(): void {
  const el = scrollEl.value
  if (!el || pendingRestore || restoredConversation !== props.conversationId ||
      restoredStateKey !== workspaceStore.stateKey ||
      workspaceStore.activeConversationId !== props.conversationId) return
  workspaceStore.setMessageScrollTop(el.scrollTop)
}

function setProgrammaticScrollTop(el: HTMLElement, top: number): void {
  const maxScrollTop = Math.max(0, el.scrollHeight - el.clientHeight)
  const next = Math.max(0, Math.min(top, maxScrollTop))
  scrollInteraction.expectedScrollTop.value = next
  el.scrollTop = next
}

function consumeExpectedScrollTop(el: HTMLElement): boolean {
  const expected = scrollInteraction.expectedScrollTop.value
  if (expected === null) return false
  scrollInteraction.expectedScrollTop.value = null
  return Math.abs(el.scrollTop - expected) < 1
}

function cancelDeferredRestore(): void {
  stopVisibilityRestore?.()
  stopVisibilityRestore = undefined
  restoredConversation = props.conversationId
  restoredStateKey = workspaceStore.stateKey
}

function clearUserScrollTimer(): void {
  if (userScrollTimer !== undefined) window.clearTimeout(userScrollTimer)
  userScrollTimer = undefined
}

function armUserScrollTimer(): void {
  clearUserScrollTimer()
  userScrollTimer = window.setTimeout(finishUserScroll, 160)
}

function finishUserScroll(): void {
  if (scrollbarDragging) return
  clearUserScrollTimer()
  userScrolling.value = false
  scrollInteraction.dragging.value = false
  readingAnchor = undefined
  const el = scrollEl.value
  if (el) {
    lastScrollHeight = el.scrollHeight
    lastScrollTop = el.scrollTop
    rememberPosition()
    updateBottomFade()
  }
}

function markUserScroll(): void {
  cancelDeferredRestore()
  userScrolling.value = true
  armUserScrollTimer()
}

function cancelUserScroll(): void {
  clearUserScrollTimer()
  scrollbarDragging = false
  scrollInteraction.dragging.value = false
  userScrolling.value = false
}

function onWindowPointerEnd(): void {
  if (!scrollbarDragging) return
  scrollbarDragging = false
  finishUserScroll()
}

function readingAnchorIsCurrent(): boolean {
  return !!readingAnchor?.block.isConnected && !!innerEl.value?.contains(readingAnchor.block)
}

function shiftReadingAnchorForUserScroll(previousScrollTop: number, nextScrollTop: number): void {
  if (!readingAnchorIsCurrent()) return
  const delta = nextScrollTop - previousScrollTop
  if (!delta) return
  // 用户滚动改变的是目标视口；同步移动锚点的预期视口偏移，后续只补偿布局位移。
  readingAnchor!.offset -= delta
  readingAnchor!.blockOffset -= delta
  readingAnchor!.scrollTop = nextScrollTop
}

function onScroll(): void {
  const el = scrollEl.value
  if (!el) return
  const programmaticScroll = consumeExpectedScrollTop(el)
  if (pendingRestore && pendingRestore.stateKey !== workspaceStore.stateKey) pendingRestore = undefined
  if (pendingRestore) {
    const scrollTopChanged = lastScrollTop !== null && el.scrollTop !== lastScrollTop
    lastScrollHeight = el.scrollHeight
    lastScrollTop = el.scrollTop
    if (scrollTopChanged) {
      // 用户或外部导航已改变位置，停止等待旧锚点 hydration。
      pendingRestore = undefined
      followingBottom = isAtBottom(el)
      if (!programmaticScroll) markUserScroll()
      persistScrollTop()
    }
    updateBottomFade()
    return
  }
  const previousScrollTop = lastScrollTop
  const atBottom = isAtBottom(el)
  const heightChanged = lastScrollHeight !== 0 && el.scrollHeight !== lastScrollHeight
  const scrollTopChanged = previousScrollTop !== null && el.scrollTop !== previousScrollTop
  const scrolledUp = previousScrollTop !== null && el.scrollTop < previousScrollTop
  if (programmaticScroll) {
    if (readingAnchorIsCurrent()) readingAnchor!.scrollTop = el.scrollTop
  } else if (scrollTopChanged && previousScrollTop !== null) {
    shiftReadingAnchorForUserScroll(previousScrollTop, el.scrollTop)
  }
  if (!programmaticScroll && scrollTopChanged && !scrollingToLatest) markUserScroll()
  const maxScrollTop = Math.max(0, el.scrollHeight - el.clientHeight)
  const clampedToBottom = heightChanged && atBottom && el.scrollTop >= maxScrollTop - 0.5
  lastScrollHeight = el.scrollHeight
  lastScrollTop = el.scrollTop
  if (scrollingToLatest) {
    // 程序化定位途中的位置不是用户选择，不能据此取消尾部跟随。
    if (atBottom) {
      scrollingToLatest = false
    }
  } else if (userScrolling.value || scrollTopChanged || !heightChanged || !followingBottom) {
    // 用户滚动或外部跳转优先；仅高度变化且 scrollTop 未动时保留跟随意图。
    followingBottom = scrolledUp && !clampedToBottom ? false : atBottom
  }
  if (userScrolling.value) armUserScrollTimer()
  updateBottomFade()
  if (!scrollingToLatest && !(heightChanged && followingBottom)) persistScrollTop()
  if (scrollFrame || followingBottom || readingAnchorIsCurrent()) return
  scrollFrame = requestAnimationFrame(() => {
    scrollFrame = 0
    rememberPosition()
  })
}

function onScrollEnd(): void {
  const el = scrollEl.value
  if (!el) return
  scrollingToLatest = false
  lastScrollHeight = el.scrollHeight
  lastScrollTop = el.scrollTop
  if (!pendingRestore) followingBottom = isAtBottom(el)
  if (scrollbarDragging) {
    updateBottomFade()
    return
  }
  finishUserScroll()
  persistScrollTop()
  updateBottomFade()
}

function onUserScroll(event?: Event): void {
  const el = scrollEl.value
  if (!el) return
  pendingRestore = undefined
  scrollingToLatest = false
  markUserScroll()
  const wheelUp = event instanceof WheelEvent && event.deltaY < 0
  const keyUp = event instanceof KeyboardEvent && ['ArrowUp', 'PageUp', 'Home'].includes(event.key)
  // scroll 事件可能晚于同帧的内容增高；向上意图必须立即退出尾部跟随。
  followingBottom = wheelUp || keyUp ? false : isAtBottom(el)
}

function onScrollbarPointerDown(event: PointerEvent): void {
  const el = scrollEl.value
  if (!el || event.target !== el) return
  const rect = el.getBoundingClientRect()
  if (event.clientX >= rect.right - 16) {
    scrollbarDragging = true
    scrollInteraction.dragging.value = true
    onUserScroll()
  }
}

function onScrollKey(event: KeyboardEvent): void {
  if (!['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' ', 'Spacebar'].includes(event.key)) return
  if (event.target instanceof HTMLElement &&
      event.target.closest('button, a, input, textarea, select, [contenteditable="true"]') &&
      [' ', 'Spacebar', 'Enter'].includes(event.key)) return
  onUserScroll(event)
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
  followingBottom = true
  scrollingToLatest = true
  cancelUserScroll()
  cancelDeferredRestore()
  pendingRestore = undefined
  readingAnchor = undefined
  lastScrollHeight = el.scrollHeight
  // 即时定位避免平滑动画与迷你导航、任务定位等外部跳转互相竞争。
  el.scrollTo({ top: el.scrollHeight, behavior: 'auto' })
  scrollInteraction.expectedScrollTop.value = el.scrollTop
  lastScrollTop = el.scrollTop
}

function captureReadingAnchor(el: HTMLElement): ReadingAnchor | undefined {
  const inner = innerEl.value
  if (!inner || typeof document.elementsFromPoint !== 'function') return undefined
  const viewport = el.getBoundingClientRect()
  const hit = document.elementsFromPoint(viewport.left + viewport.width / 2, viewport.top + 12)
    .find((node) => node !== inner && inner.contains(node))
  const block = hit?.closest<HTMLElement>('[data-progress-anchor], .message-row')
  if (!block) return undefined
  const paragraph = hit?.closest<HTMLElement>('p, pre, li, h1, h2, h3, h4') ?? block
  return {
    paragraph, block,
    offset: paragraph.getBoundingClientRect().top - viewport.top,
    blockOffset: block.getBoundingClientRect().top - viewport.top,
    scrollTop: el.scrollTop,
  }
}

function rememberPosition(): void {
  const el = scrollEl.value
  if (!el || !el.clientHeight || pendingRestore) return
  readingAnchor = followingBottom ? undefined : captureReadingAnchor(el)
}

function scheduleKeepPositionOnResize(): void {
  // 稳定跟随时在绘制前贴底，避免流式换行先把状态栏推下去一帧。
  if (followingBottom && !userScrolling.value && !scrollbarDragging &&
      !scrollInteraction.dragging.value && !pendingRestore) {
    if (resizeFrame) {
      cancelAnimationFrame(resizeFrame)
      resizeFrame = 0
    }
    keepPositionOnResize()
    return
  }
  if (resizeFrame) return
  resizeFrame = requestAnimationFrame(() => {
    resizeFrame = 0
    keepPositionOnResize()
  })
}

function keepPositionOnResize(): void {
  const el = scrollEl.value
  if (!el || !el.clientHeight || restoredConversation !== props.conversationId ||
      restoredStateKey !== workspaceStore.stateKey ||
      workspaceStore.activeConversationId !== props.conversationId) return
  if (pendingRestore && pendingRestore.stateKey !== workspaceStore.stateKey) pendingRestore = undefined
  if (scrollbarDragging || scrollInteraction.dragging.value) {
    // 原生滚动条拖拽由指针直接控制坐标；滚轮/惯性滚动仍按锚点补偿布局位移。
    lastScrollHeight = el.scrollHeight
    lastScrollTop = el.scrollTop
    updateBottomFade()
    return
  }
  if (pendingRestore) {
    const maxScrollTop = Math.max(0, el.scrollHeight - el.clientHeight)
    lastScrollHeight = el.scrollHeight
    if (pendingRestore.savedTop <= maxScrollTop) {
      setProgrammaticScrollTop(el, pendingRestore.savedTop)
      pendingRestore = undefined
      followingBottom = isAtBottom(el)
      readingAnchor = undefined
      persistScrollTop()
      rememberPosition()
    } else {
      // 占位高度尚不足以恢复原阅读位置；先显示当前可到达末尾，但不能覆盖原锚点。
      setProgrammaticScrollTop(el, maxScrollTop)
      followingBottom = false
    }
    lastScrollTop = el.scrollTop
    updateBottomFade()
    return
  }
  if (followingBottom) {
    setProgrammaticScrollTop(el, el.scrollHeight)
    lastScrollHeight = el.scrollHeight
    if (scrollingToLatest && isAtBottom(el)) scrollingToLatest = false
  } else if (readingAnchor?.block.isConnected && innerEl.value?.contains(readingAnchor.block)) {
    if (Math.abs(el.scrollTop - readingAnchor.scrollTop) >= 1) {
      // 位置已被用户拖拽或外部导航改变：锚点过期，按当前视口重建，绝不把视图拉回旧位置。
      readingAnchor = captureReadingAnchor(el)
    } else {
      const { paragraph, block, offset, blockOffset } = readingAnchor
      const paragraphStillExists = paragraph.isConnected && block.contains(paragraph)
      const top = (paragraphStillExists ? paragraph : block).getBoundingClientRect().top
      const delta = top - el.getBoundingClientRect().top - (paragraphStillExists ? offset : blockOffset)
      if (Math.abs(delta) >= 1) {
        setProgrammaticScrollTop(el, el.scrollTop + delta)
        readingAnchor.scrollTop = el.scrollTop
      }
    }
  }
  lastScrollTop = el.scrollTop
  persistScrollTop()
  updateBottomFade()
}

function restoreConversationPosition(): void {
  const el = scrollEl.value
  if (!el) return
  const stateKey = workspaceStore.stateKey
  const saved = workspaceStore.state.messageScrollTop
  const maxScrollTop = Math.max(0, el.scrollHeight - el.clientHeight)
  restoredConversation = props.conversationId
  restoredStateKey = stateKey
  scrollingToLatest = false
  cancelUserScroll()
  pendingRestore = undefined
  if (saved !== null && Number.isFinite(saved) && saved > maxScrollTop) {
    // 懒加载尚未撑高原阅读位置可用的高度，等待真实布局恢复，不能把临时末尾当成用户选择。
    pendingRestore = { stateKey, savedTop: saved }
    setProgrammaticScrollTop(el, maxScrollTop)
    followingBottom = false
  } else {
    setProgrammaticScrollTop(el, restoreMessageScrollTop(saved, el.scrollHeight, el.clientHeight))
    followingBottom = isAtBottom(el)
  }
  lastScrollHeight = el.scrollHeight
  lastScrollTop = el.scrollTop
  readingAnchor = undefined
  persistScrollTop()
  updateBottomFade()
}

function ensureRestoreAfterVisibility(): void {
  if (visibilitySettled?.value !== false) return
  stopVisibilityRestore?.()
  stopVisibilityRestore = watch(visibilitySettled, async (ready) => {
    if (!ready) return
    stopVisibilityRestore?.()
    stopVisibilityRestore = undefined
    await nextTick()
    if (!scrollEl.value || restoredStateKey === workspaceStore.stateKey) return
    if (props.messages.length > 0) restoreConversationPosition()
    else restoredStateKey = workspaceStore.stateKey
    rememberPosition()
    updateBottomFade()
  }, { flush: 'post' })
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
      restoredStateKey = workspaceStore.stateKey
      pendingRestore = undefined
      scrollingToLatest = false
      cancelUserScroll()
      lastScrollHeight = 0
      lastScrollTop = null
      return
    }
    const el = scrollEl.value
    if (!el) return
    const stateKey = workspaceStore.stateKey
    const conversationChanged = conversationId !== previousConversationId || restoredStateKey !== stateKey
    if (conversationChanged) {
      pendingRestore = undefined
      scrollingToLatest = false
      cancelUserScroll()
      readingAnchor = undefined
      lastScrollHeight = 0
      lastScrollTop = null
    }
    let current = true
    onCleanup(() => { current = false })
    await nextTick()
    if (!current || scrollEl.value !== el || workspaceStore.stateKey !== stateKey) return
    if (conversationChanged) {
      if (visibilitySettled?.value === false) ensureRestoreAfterVisibility()
      else restoreConversationPosition()
    } else if (!userScrolling.value && shouldFollowMessageTail(false, lastId !== previousLastId, followingBottom || isAtBottom(el))) {
      setProgrammaticScrollTop(el, el.scrollHeight)
      lastScrollHeight = el.scrollHeight
      lastScrollTop = el.scrollTop
      followingBottom = true
      scrollingToLatest = false
      cancelUserScroll()
      persistScrollTop()
    }
    rememberPosition()
    updateBottomFade()
  },
)

onMounted(async () => {
  window.addEventListener('pointerup', onWindowPointerEnd)
  window.addEventListener('pointercancel', onWindowPointerEnd)
  window.addEventListener('blur', onWindowPointerEnd)
  await nextTick()
  if (restoredStateKey !== workspaceStore.stateKey) {
    if (visibilitySettled?.value === false) ensureRestoreAfterVisibility()
    else if (props.messages.length > 0) restoreConversationPosition()
    else restoredStateKey = workspaceStore.stateKey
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
  stopVisibilityRestore?.()
  stopVisibilityRestore = undefined
  clearUserScrollTimer()
  window.removeEventListener('pointerup', onWindowPointerEnd)
  window.removeEventListener('pointercancel', onWindowPointerEnd)
  window.removeEventListener('blur', onWindowPointerEnd)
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
  --message-scroll-thumb: var(--w-scrollbar-thumb);
  flex: 1;
  overflow-y: auto;
  overflow-anchor: none;
  overscroll-behavior: contain;
  scrollbar-width: thin;
  scrollbar-gutter: stable;
  scrollbar-color: var(--message-scroll-thumb) transparent;
  transition: scrollbar-color 0.2s ease;
}
.message-list:is(:hover, :focus-within, :active) { --message-scroll-thumb: var(--w-scrollbar-thumb-hover); }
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
.message-list:active::-webkit-scrollbar-thumb { background: var(--w-scrollbar-thumb-hover); }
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
