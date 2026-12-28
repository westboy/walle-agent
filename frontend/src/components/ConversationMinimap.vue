<template>
  <nav v-if="turns.length >= 2" ref="minimapEl" class="conversation-minimap" aria-label="对话轮次导航" @mouseleave="scheduleHide">
    <div ref="railEl" class="minimap-rail">
      <div
        v-for="(turn, index) in turns"
        :key="turn.id"
        class="minimap-item"
        :class="{ 'is-open': openTurnId === turn.id }"
      >
        <n-popover
          trigger="manual"
          placement="right-start"
          :show="openTurnId === turn.id"
          :show-arrow="false"
          :z-index="10060"
          style="padding: 0"
        >
          <template #trigger>
            <button
              :ref="(el) => setButtonRef(el, turn.id)"
              type="button"
              class="minimap-tick"
              :tabindex="focusedTurnId === turn.id ? 0 : -1"
              :aria-label="turnLabel(turn)"
              :aria-describedby="openTurnId === turn.id ? previewDomId(turn) : undefined"
              @mouseenter="scheduleShow(turn)"
              @mouseleave="onLeave(turn)"
              @focus="onFocus(turn)"
              @blur="onBlur(turn)"
              @click="jump(turn)"
              @keydown="onKeydown($event, index)"
            >
              <span class="minimap-mark" aria-hidden="true"></span>
            </button>
          </template>
          <div
            :id="previewDomId(turn)"
            class="turn-preview"
            role="tooltip"
            @mouseenter="cancelHide"
            @mouseleave="scheduleHide"
          >
            <header class="preview-head">
              <strong>第 {{ turn.index }} 轮</strong>
              <span class="preview-status" :class="turn.status">{{ statusLabel(turn.status) }}</span>
            </header>
            <section class="preview-answer">
              <span class="preview-role">{{ turn.system ? '目标进度' : '你' }}</span>
              <p>{{ turn.question }}</p>
            </section>
            <section class="preview-answer">
              <span class="preview-role">walle</span>
              <p>{{ turn.answer }}</p>
            </section>
          </div>
        </n-popover>
      </div>
    </div>
  </nav>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { useMessageJump } from '@/composables/useMessageJump'
import { messagePreviewText } from '@/composables/dialogueLabels'
import { runPauseReason, taskFailureDescription } from '@/composables/taskPresentation'

import type { MessageDTO } from '@/api'

type ConversationTurn = {
  id: string
  index: number
  anchorMessageId: string
  question: string
  answer: string
  status: 'streaming' | 'done' | 'error' | 'stopped' | 'cancelled' | 'empty'
  system: boolean
}

type MutableTurn = {
  userMessages: MessageDTO[]
  assistantMessages: MessageDTO[]
}

const props = defineProps<{ messages: MessageDTO[]; conversationId: string | null }>()
const emit = defineEmits<{ (e: 'visible-change', visible: boolean): void }>()
const { request: requestMessageJump } = useMessageJump()
const instanceId = useId()
const minimapEl = ref<HTMLElement>()
const openTurnId = ref<string | null>(null)
const focusedTurnId = ref<string | null>(null)
const buttonRefs = new Map<string, HTMLButtonElement>()
let showTimer: ReturnType<typeof setTimeout> | undefined
let hideTimer: ReturnType<typeof setTimeout> | undefined
let suppressionTimer: ReturnType<typeof setTimeout> | undefined
let suppressedTurnId: string | null = null
let resizeObserver: ResizeObserver | undefined

function normalisePreviewText(value: string): string {
  return (value ?? '')
    .replace(/[\u200B-\u200D\uFEFF]/g, '')
    .replace(/\s+/g, ' ')
    .trim()
}

function truncatePreview(value: string, limit: number): string {
  const chars = Array.from(value)
  return chars.length > limit ? `${chars.slice(0, limit).join('')}…` : value
}

function messageText(message: MessageDTO): string {
  return normalisePreviewText(messagePreviewText(message, ' ', 160))
}

function buildTurns(messages: MessageDTO[]): ConversationTurn[] {
  const groups: MutableTurn[] = []

  for (const message of messages) {
    if (message.role === 'user') {
      groups.push({ userMessages: [message], assistantMessages: [] })
    } else if (message.role === 'assistant') {
      const last = groups[groups.length - 1]
      if (last) last.assistantMessages.push(message)
      else groups.push({ userMessages: [], assistantMessages: [message] })
    }
  }

  return groups.map((group, index) => {
    const firstMessage = group.userMessages[0] ?? group.assistantMessages[0]
    const questionText = group.userMessages.map(messageText).filter(Boolean).join(' ')
    const answerText = group.assistantMessages.map(messageText).filter(Boolean).join(' ')
    const errorText = [...group.assistantMessages]
      .reverse()
      .map((message) => taskFailureDescription(message.failureCode ?? ''))
      .find(Boolean)
    const streaming = group.assistantMessages.some((message) => message.status === 'streaming')
    const stopped = group.assistantMessages.some((message) => runPauseReason(message.failureCode))
    const hasError = group.assistantMessages.some((message) => !runPauseReason(message.failureCode) &&
      (message.status === 'error' || (message.parts ?? []).some((part) => part.type === 'error')))
    const cancelled = group.assistantMessages.some((message) => message.status === 'cancelled')
    const status: ConversationTurn['status'] = streaming
      ? 'streaming'
      : hasError
        ? 'error'
        : stopped || cancelled
          ? stopped ? 'stopped' : 'cancelled'
          : answerText
            ? 'done'
            : 'empty'

    let answer = answerText
    if (streaming) answer = '正在生成回答…'
    else if (!answerText && (hasError || stopped)) answer = truncatePreview(errorText ?? '回答失败', 120)
    else if (!answerText) answer = '暂无文字回答'

    return {
      id: firstMessage.id,
      index: index + 1,
      anchorMessageId: firstMessage.id,
      question: truncatePreview(questionText || '起始助手消息', 80),
      answer: truncatePreview(answer, 120),
      status,
      system: group.userMessages.some((message) => message.goalSystemTurn),
    }
  })
}

const turns = computed(() => buildTurns(props.messages))
watch(turns, (list) => emit('visible-change', list.length >= 2), { immediate: true })

function previewDomId(turn: ConversationTurn) {
  return `${instanceId}-${turn.id}`
}

function turnLabel(turn: ConversationTurn) {
  return `跳转到第 ${turn.index} 轮：${turn.question}`
}

function statusLabel(status: ConversationTurn['status']) {
  return {
    streaming: '生成中',
    done: '已完成',
    error: '回答失败',
    stopped: '已停止',
    cancelled: '已取消',
    empty: '暂无回答',
  }[status]
}

function setButtonRef(el: unknown, id: string) {
  if (el instanceof HTMLButtonElement) buttonRefs.set(id, el)
  else buttonRefs.delete(id)
}

function clearTimers() {
  if (showTimer) clearTimeout(showTimer)
  if (hideTimer) clearTimeout(hideTimer)
  if (suppressionTimer) clearTimeout(suppressionTimer)
  showTimer = undefined
  hideTimer = undefined
  suppressionTimer = undefined
}

function cancelHide() {
  if (hideTimer) clearTimeout(hideTimer)
  hideTimer = undefined
}

function showPreview(turn: ConversationTurn) {
  if (showTimer) clearTimeout(showTimer)
  showTimer = undefined
  openTurnId.value = turn.id
}

function scheduleShow(turn: ConversationTurn) {
  cancelHide()
  if (suppressedTurnId === turn.id) return
  if (openTurnId.value) {
    showPreview(turn)
    return
  }
  if (showTimer) clearTimeout(showTimer)
  showTimer = setTimeout(() => showPreview(turn), 150)
}

function scheduleHide() {
  cancelHide()
  const focusedId = focusedTurnId.value
  if (focusedId && document.activeElement === buttonRefs.get(focusedId)) return
  if (hideTimer) clearTimeout(hideTimer)
  hideTimer = setTimeout(() => {
    openTurnId.value = null
    hideTimer = undefined
  }, 100)
}

function hidePreview() {
  clearTimers()
  openTurnId.value = null
}

function onFocus(turn: ConversationTurn) {
  focusedTurnId.value = turn.id
  cancelHide()
  if (suppressedTurnId === turn.id) return
  showPreview(turn)
}

function releaseSuppression(turn: ConversationTurn) {
  if (suppressionTimer) clearTimeout(suppressionTimer)
  suppressionTimer = undefined
  if (suppressedTurnId === turn.id) suppressedTurnId = null
}

function onLeave(turn: ConversationTurn) {
  if (suppressedTurnId === turn.id) {
    if (suppressionTimer) clearTimeout(suppressionTimer)
    suppressionTimer = setTimeout(() => releaseSuppression(turn), 200)
  }
  scheduleHide()
}

function onBlur(turn: ConversationTurn) {
  releaseSuppression(turn)
  scheduleHide()
}

async function onKeydown(event: KeyboardEvent, index: number) {
  let nextIndex: number
  if (event.key === 'ArrowUp') nextIndex = Math.max(0, index - 1)
  else if (event.key === 'ArrowDown') nextIndex = Math.min(turns.value.length - 1, index + 1)
  else if (event.key === 'Home') nextIndex = 0
  else if (event.key === 'End') nextIndex = turns.value.length - 1
  else return

  event.preventDefault()
  const nextTurn = turns.value[nextIndex]
  focusedTurnId.value = nextTurn.id
  await nextTick()
  buttonRefs.get(nextTurn.id)?.focus()
}

function jump(turn: ConversationTurn) {
  suppressedTurnId = turn.id
  hidePreview()
  requestMessageJump(turn.anchorMessageId)
}

function onGlobalKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') hidePreview()
}

watch(turns, (list) => {
  const ids = new Set(list.map((turn) => turn.id))
  if (openTurnId.value && !ids.has(openTurnId.value)) hidePreview()
  if (!focusedTurnId.value || !ids.has(focusedTurnId.value)) {
    focusedTurnId.value = list[0]?.id ?? null
  }
})

watch(() => props.conversationId, () => {
  suppressedTurnId = null
  hidePreview()
})

onMounted(() => {
  document.addEventListener('keydown', onGlobalKeydown)
  resizeObserver = new ResizeObserver(() => {
    if (!minimapEl.value?.clientWidth) hidePreview()
  })
  if (minimapEl.value) resizeObserver.observe(minimapEl.value)
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', onGlobalKeydown)
  resizeObserver?.disconnect()
  hidePreview()
})
</script>

<style scoped>
.conversation-minimap {
  position: absolute;
  top: var(--w-space-6);
  bottom: calc(var(--composer-height, 0px) + var(--fade-height) + var(--w-space-4));
  left: var(--w-space-3);
  z-index: 3;
  width: 28px;
  display: none;
  justify-content: center;
}
.minimap-rail {
  position: relative;
  width: 28px;
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: safe center;
  overflow-y: auto;
  overflow-x: hidden;
  padding: 4px 0;
  scrollbar-width: none;
}
.minimap-rail::-webkit-scrollbar { display: none; }
.minimap-item {
  position: relative;
  z-index: 1;
  flex: 0 0 12px;
  height: 12px;
}
.minimap-tick {
  width: 28px;
  height: 12px;
  display: grid;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  cursor: pointer;
}
.minimap-mark {
  width: 20px;
  height: 2px;
  border-radius: 1px;
  background: var(--w-color-text-3);
  opacity: 0.7;
  transform: scaleX(0.5);
  transition: transform 160ms ease-out, opacity 160ms ease-out;
}
.minimap-tick:hover .minimap-mark,
.minimap-tick:focus-visible .minimap-mark,
.minimap-item.is-open .minimap-mark {
  background: var(--w-color-primary);
  opacity: 1;
  transform: scaleX(1);
}
.minimap-tick:active .minimap-mark { transform: scaleX(0.8); }
.minimap-tick:focus-visible {
  outline: 2px solid var(--w-color-primary);
  outline-offset: 1px;
}
.turn-preview {
  box-sizing: border-box;
  width: 320px;
  max-width: calc(100vw - 24px);
  padding: var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
  box-shadow: var(--w-shadow-pop);
  color: var(--w-color-text);
}
.preview-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--w-space-2);
  margin-bottom: var(--w-space-2);
  font-size: var(--w-font-size-sm);
}
.preview-head strong { font-weight: 600; }
.preview-status { color: var(--w-color-text-3); }
.preview-status.streaming { color: var(--w-color-info-text); }
.preview-status.error { color: var(--w-color-danger-text); }
.preview-status.cancelled, .preview-status.stopped { color: var(--w-color-text-3); }
.preview-answer {
  display: grid;
  grid-template-columns: 32px minmax(0, 1fr);
  align-items: start;
  gap: var(--w-space-2);
  padding: var(--w-space-1) 0;
}
.preview-role {
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
}
.preview-answer p {
  margin: 0;
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 4;
  overflow: hidden;
}
.preview-answer:first-of-type p { -webkit-line-clamp: 2; }
@container (min-width: 680px) {
  .conversation-minimap { display: flex; }
}
@media (prefers-reduced-motion: reduce) {
  .minimap-mark { transition: none; }
}
</style>
