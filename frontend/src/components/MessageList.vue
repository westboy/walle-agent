/* MessageList：消息流容器。新消息/流式增量时自动滚底；
 * 滚动未到底部时在底部显示渐变遮罩，避免内容被容器硬切。 */
<template>
  <div class="message-list-wrap">
    <ConversationMinimap :messages="messages" :conversation-id="conversationId" />
    <div ref="scrollEl" class="message-list" @scroll="onScroll">
      <div ref="innerEl" class="inner">
        <div
          v-for="m in messages"
          :key="m.id"
          class="message-row"
          :class="m.role"
          :data-message-id="m.id"
        >
          <UserMessage v-if="m.role === 'user'" :message="m" />
          <AssistantMessage v-else-if="m.role === 'assistant'" :message="m" :conversation-id="conversationId" />
        </div>
        <p v-if="messages.length === 0 && !sending" class="empty-hint">
          发送第一条消息开始对话
        </p>
        <slot name="footer" />
      </div>
    </div>
    <div v-if="showBottomFade" class="bottom-fade" aria-hidden="true"></div>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch, nextTick } from 'vue'
import UserMessage from './UserMessage.vue'
import AssistantMessage from './AssistantMessage.vue'
import ConversationMinimap from './ConversationMinimap.vue'
import type { MessageDTO } from '@/api'
import { useWorkspaceStore } from '@/stores/workspace'

const props = defineProps<{ messages: MessageDTO[]; sending: boolean; conversationId: string | null }>()
const workspaceStore = useWorkspaceStore()
const scrollEl = ref<HTMLElement>()
const innerEl = ref<HTMLElement>()
const showBottomFade = ref(false)
let resizeObserver: ResizeObserver | undefined
let restoredConversation: string | null = null

function onScroll(): void {
  updateBottomFade()
  if (scrollEl.value) workspaceStore.setMessageScrollTop(scrollEl.value.scrollTop)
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
  return el.scrollTop + el.clientHeight >= el.scrollHeight - 8
}

// 新消息进入视野；已有消息落库时，只在用户原来就在底部时继续跟随。
watch(
  [
    () => props.messages.map((m) => m.id + m.parts.length).join(),
    () => workspaceStore.stateKey,
    () => props.messages.at(-1)?.id,
  ],
  async ([, , lastId], [, , previousLastId], onCleanup) => {
    if (props.messages.length === 0) return
    const el = scrollEl.value
    if (!el) return
    const follow = lastId !== previousLastId || isAtBottom(el)
    let current = true
    onCleanup(() => { current = false })
    await nextTick()
    if (!current || scrollEl.value !== el) return
    if (restoredConversation !== props.conversationId) {
      el.scrollTop = workspaceStore.state.messageScrollTop
      restoredConversation = props.conversationId
    } else if (follow) {
      el.scrollTop = el.scrollHeight
    }
    updateBottomFade()
  },
)

onMounted(async () => {
  await nextTick()
  if (props.messages.length > 0 && restoredConversation !== props.conversationId) {
    if (scrollEl.value) scrollEl.value.scrollTop = workspaceStore.state.messageScrollTop
    restoredConversation = props.conversationId
    updateBottomFade()
  }
  resizeObserver = new ResizeObserver(updateBottomFade)
  if (scrollEl.value) resizeObserver.observe(scrollEl.value)
  if (innerEl.value) resizeObserver.observe(innerEl.value)
  updateBottomFade()
})

onBeforeUnmount(() => {
  resizeObserver?.disconnect()
})
</script>

<style scoped>
.message-list-wrap {
  --fade-height: 56px;
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
}
.message-list {
  flex: 1;
  overflow-y: auto;
  scrollbar-width: thin;
  scrollbar-color: transparent transparent;
  transition: scrollbar-color 0.2s ease;
}
.message-list:hover,
.message-list:focus-within { scrollbar-color: var(--w-color-border) transparent; }
.message-list::-webkit-scrollbar { width: 6px; }
.message-list::-webkit-scrollbar-track { background: transparent; }
.message-list::-webkit-scrollbar-thumb {
  background: transparent;
  border-radius: 999px;
  transition: background 0.2s ease;
}
.message-list:hover::-webkit-scrollbar-thumb,
.message-list:focus-within::-webkit-scrollbar-thumb { background: var(--w-color-border); }
.inner {
  position: relative;
  max-width: var(--w-chat-max-width);
  margin: 0 auto;
  padding: var(--w-space-6) var(--w-space-6) calc(var(--composer-height, 0px) + var(--fade-height) + var(--w-space-4));
}
.message-row { position: relative; }
.message-list-wrap:has(.conversation-minimap) .inner {
  padding-left: calc(var(--w-space-6) + 16px);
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
.empty-hint { color: var(--w-color-text-3); text-align: center; padding: var(--w-space-8) 0; }
</style>
