<template>
  <section v-if="visible" class="chat-queue-bar" aria-label="待执行消息队列">
    <header class="queue-head">
      <div class="queue-summary">
        <span class="queue-title">待执行 {{ items.length }} 条</span>
        <span class="queue-mode" :class="{ 'is-paused': snapshot?.paused }">{{ modeText }}</span>
      </div>
      <div class="queue-head-actions">
        <button
          v-if="snapshot?.paused"
          type="button"
          class="queue-head-btn is-primary"
          data-queue-action="resume"
          :disabled="acting"
          @click="act(() => store.setPaused(conversationId!, false))"
        >继续队列</button>
        <button
          v-else-if="items.length"
          type="button"
          class="queue-head-btn"
          data-queue-action="pause"
          :disabled="acting"
          @click="act(() => store.setPaused(conversationId!, true))"
        >暂停队列</button>
        <template v-if="hasEditableItems">
          <button
            v-if="confirmingClear"
            type="button"
            class="queue-head-btn is-danger"
            data-queue-action="confirm-clear"
            :disabled="acting"
            @click="confirmClear"
          >确认清空</button>
          <button
            v-else
            type="button"
            class="queue-head-btn"
            data-queue-action="clear"
            :disabled="acting"
            @click="confirmingClear = true"
          >清空</button>
        </template>
      </div>
    </header>

    <p v-if="snapshot?.paused" class="queue-pause-note">{{ pauseNoteText }}</p>

    <ol class="queue-list">
      <li v-for="(item, index) in items" :key="item.id" class="queue-row" :class="{ 'is-blocked': item.state === 'blocked' }" :data-queue-item="item.id">
        <div class="queue-row-main">
          <span class="queue-index" :class="{ 'is-steer': item.delivery === 'steer' }">{{ item.delivery === 'steer' ? '插话' : index + 1 }}</span>
          <span class="queue-preview" :title="item.contentPreview">{{ item.contentPreview || '（附件消息）' }}</span>
          <span v-if="item.attachmentCount > 0" class="queue-meta">附件 {{ item.attachmentCount }}</span>
          <span v-if="stateLabel(item)" class="queue-state" :class="{ 'is-warning': item.state === 'blocked' }">{{ stateLabel(item) }}</span>
        </div>

        <div v-if="editingId === item.id" class="queue-edit">
          <textarea v-model="editingContent" class="queue-edit-input" rows="2" aria-label="编辑待执行消息" />
          <div class="queue-edit-actions">
            <button type="button" class="queue-row-btn is-primary" data-edit-action="save" :disabled="acting" @click="saveEdit">保存</button>
            <button type="button" class="queue-row-btn" data-edit-action="cancel" @click="cancelEdit">取消</button>
          </div>
        </div>

        <div v-else class="queue-row-actions">
          <button v-if="can(item, 'up')" type="button" class="queue-row-btn" :data-item-action="'up'" :aria-label="`上移第 ${index + 1} 条`" :disabled="acting" @click="act(() => store.moveItem(conversationId!, item, 'up'))">上移</button>
          <button v-if="can(item, 'down')" type="button" class="queue-row-btn" :data-item-action="'down'" :aria-label="`下移第 ${index + 1} 条`" :disabled="acting" @click="act(() => store.moveItem(conversationId!, item, 'down'))">下移</button>
          <button v-if="can(item, 'top')" type="button" class="queue-row-btn" :data-item-action="'top'" :aria-label="`置顶第 ${index + 1} 条`" title="移到普通队列最前，不打断当前运行" :disabled="acting" @click="act(() => store.moveItem(conversationId!, item, 'top'))">置顶</button>
          <button v-if="can(item, 'edit')" type="button" class="queue-row-btn" :data-item-action="'edit'" :aria-label="`编辑第 ${index + 1} 条`" :disabled="acting" @click="beginEdit(item)">编辑</button>
          <button v-if="can(item, 'delete')" type="button" class="queue-row-btn" :data-item-action="'delete'" :aria-label="`删除第 ${index + 1} 条`" :disabled="acting" @click="act(() => store.removeItem(conversationId!, item))">删除</button>
        </div>
      </li>
    </ol>

    <div v-if="feedback" class="queue-feedback" role="alert">
      <span>{{ feedback }}</span>
      <button type="button" class="queue-dismiss" aria-label="关闭队列提示" @click="store.clearFeedback(conversationId!)">×</button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { ChatQueueItemDTO } from '@/api'
import { chatQueuePauseText, chatQueueReasonText, useChatQueueStore } from '@/stores/chatQueue'

const props = defineProps<{ conversationId: string | null }>()
const store = useChatQueueStore()

const snapshot = computed(() => store.snapshotFor(props.conversationId))
const items = computed(() => snapshot.value?.items ?? [])
const feedback = computed(() => props.conversationId ? store.feedback[props.conversationId] || '' : '')
const visible = computed(() => !!props.conversationId && (items.value.length > 0 || !!feedback.value))
const pauseNoteText = computed(() => {
  if (snapshot.value?.pauseReason === 'run_failed') {
    return `上一条执行失败，已暂停后续 ${items.value.length} 条`
  }
  return chatQueuePauseText(snapshot.value?.pauseReason)
})
const hasEditableItems = computed(() => items.value.some((item) => item.allowedActions.includes('delete')))
const modeText = computed(() => snapshot.value?.paused ? '已暂停' : items.value.some((item) => item.delivery === 'steer') ? '插话优先' : '自动继续中')

const acting = ref(false)
const confirmingClear = ref(false)
const editingId = ref('')
const editingContent = ref('')
const editingModel = ref<{
  itemId: string; itemRevision: number; queueRevision: number;
  modelRef: string; presetId: string; reasoningEffort: string; approvalMode: string; attachmentIds: string[]
} | null>(null)

watch(() => props.conversationId, (id, previous) => {
  confirmingClear.value = false
  editingId.value = ''
  editingContent.value = ''
  if (previous && previous !== id) store.clearFeedback(previous)
  if (id) void store.refresh(id)
}, { immediate: true })

watch(() => items.value.map((item) => `${item.id}:${item.state}`).join('|'), () => {
  if (editingId.value && !items.value.some((item) => item.id === editingId.value)) editingId.value = ''
})

function can(item: ChatQueueItemDTO, action: string): boolean {
  return item.allowedActions.includes(action)
}

function stateLabel(item: ChatQueueItemDTO): string {
  if (item.state === 'interrupting') return '正在调整当前运行…'
  if (item.state === 'starting') return '正在启动…'
  if (item.state === 'blocked') return chatQueueReasonText(item.reasonCode) || '等待处理'
  return ''
}

async function act(fn: () => Promise<boolean>): Promise<void> {
  if (acting.value || !props.conversationId) return
  acting.value = true
  try { await fn() } finally { acting.value = false }
}

async function confirmClear(): Promise<void> {
  await act(() => store.clear(props.conversationId!))
  confirmingClear.value = false
}

async function beginEdit(item: ChatQueueItemDTO): Promise<void> {
  if (!props.conversationId) return
  acting.value = true
  try {
    const detail = await store.getItem(props.conversationId, item.id)
    if (!detail) return
    editingId.value = item.id
    editingContent.value = detail.content
    editingModel.value = {
      itemId: detail.item.id,
      itemRevision: detail.item.revision,
      queueRevision: detail.queueRevision ?? snapshot.value?.revision ?? item.revision,
      modelRef: detail.item.modelRef || item.modelRef || '',
      presetId: detail.item.presetId || item.presetId || '',
      reasoningEffort: detail.item.reasoningEffort || '',
      approvalMode: detail.item.approvalMode || '',
      attachmentIds: detail.attachments.map((entry) => entry.id),
    }
  } finally {
    acting.value = false
  }
}

function cancelEdit(): void {
  editingId.value = ''
  editingContent.value = ''
  editingModel.value = null
}

async function saveEdit(): Promise<void> {
  const convId = props.conversationId
  const config = editingModel.value
  if (!convId || !config) return
  await act(() => store.updateItem({
    conversationId: convId, itemId: config.itemId,
    expectedQueueRevision: config.queueRevision, expectedItemRevision: config.itemRevision,
    content: editingContent.value, attachmentIds: config.attachmentIds,
    modelRef: config.modelRef, presetId: config.presetId,
    reasoningEffort: config.reasoningEffort, reasoningEffortSet: false,
    approvalMode: config.approvalMode, approvalModeSet: false,
  }))
  if (!store.feedback[convId]) cancelEdit()
}
</script>

<style scoped>
.chat-queue-bar {
  pointer-events: auto;
  width: 100%;
  max-width: var(--w-chat-content-width, 820px);
  margin: 0 auto var(--w-space-2, 8px);
  padding: var(--w-space-2, 8px) var(--w-space-3, 12px);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md, 10px);
  background: var(--w-color-surface);
  color: var(--w-color-text);
  font-size: var(--w-font-size-sm, 13px);
  position: relative;
  z-index: 1;
}
.queue-head, .queue-row-main, .queue-edit-actions { display: flex; align-items: center; gap: var(--w-space-2, 8px); }
.queue-head { justify-content: space-between; }
.queue-summary, .queue-head-actions, .queue-row-actions { display: flex; align-items: center; gap: 6px; }
.queue-title { font-weight: var(--w-font-weight-medium, 500); }
.queue-mode { color: var(--w-color-text-3); font-size: var(--w-font-size-xs, 12px); }
.queue-mode.is-paused { color: var(--w-color-warning-text); }
.queue-pause-note { margin: 4px 0 0; color: var(--w-color-text-2); font-size: var(--w-font-size-xs, 12px); }
.queue-list { list-style: none; padding: 0; margin: 6px 0 0; display: grid; gap: 4px; max-height: 220px; overflow-y: auto; }
.queue-row {
  display: flex;
  align-items: center;
  flex-wrap: nowrap;
  gap: 8px;
  padding: 4px 8px;
  border-radius: var(--w-radius-sm, 6px);
  background: var(--w-color-surface-2);
}
.queue-row.is-blocked { border-left: 3px solid var(--w-color-warning); }
.queue-row-main { flex: 1 1 auto; min-width: 0; }
.queue-index { flex-shrink: 0; min-width: 20px; text-align: center; color: var(--w-color-text-3); font-size: var(--w-font-size-xs, 12px); }
.queue-index.is-steer { color: var(--w-color-primary); font-weight: 600; }
.queue-preview { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.queue-meta { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs, 12px); }
.queue-state { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs, 12px); }
.queue-state.is-warning { color: var(--w-color-warning-text); }
.queue-row-actions { justify-content: flex-end; flex-shrink: 0; flex-wrap: nowrap; margin-top: 0; }
.queue-head-btn, .queue-row-btn { border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm, 6px); background: var(--w-color-surface); color: var(--w-color-text); cursor: pointer; padding: 2px 9px; white-space: nowrap; font: inherit; font-size: var(--w-font-size-xs, 12px); line-height: 1.6; transition: border-color 0.12s ease, color 0.12s ease, background-color 0.12s ease; }
.queue-head-btn:hover:not(:disabled), .queue-row-btn:hover:not(:disabled) { border-color: var(--w-color-primary); color: var(--w-color-primary); }
.queue-head-btn.is-primary, .queue-row-btn.is-primary { background: var(--w-color-primary); border-color: var(--w-color-primary); color: #fff; }
.queue-head-btn.is-danger { background: var(--w-color-danger); border-color: var(--w-color-danger); color: #fff; }
.queue-head-btn:disabled, .queue-row-btn:disabled { opacity: 0.5; cursor: not-allowed; }
.queue-edit { flex: 1 1 100%; margin-top: 4px; }
.queue-edit-input { width: 100%; box-sizing: border-box; padding: 6px; border: 1px solid var(--w-color-border); border-radius: 6px; background: var(--w-color-surface); color: var(--w-color-text); font: inherit; resize: vertical; }
.queue-edit-actions { justify-content: flex-end; margin-top: 4px; }
.queue-feedback { margin: 6px 0 0; padding: 4px 6px; display: flex; justify-content: space-between; gap: 8px; color: var(--w-color-danger-text); background: var(--w-color-danger-soft); border-radius: 6px; font-size: var(--w-font-size-xs, 12px); }
.queue-dismiss { border: 0; background: transparent; color: inherit; cursor: pointer; }
</style>
