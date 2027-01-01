import { defineStore } from 'pinia'
import { ref } from 'vue'
import {
  ChatService,
  type ChatInputSubmitInput, type ChatInputSubmitResultDTO,
  type ChatQueueDTO, type ChatQueueItemDetailDTO, type ChatQueueMutationResultDTO,
  type MoveChatQueueItemInput, type UpdateChatQueueItemInput,
} from '@/api'
import { cleanUserFacingError } from '../composables/taskPresentation'

export function chatQueueReasonText(code: string | undefined): string {
  switch (code) {
    case 'queue_full': return '待执行消息已达上限，请先处理部分消息。'
    case 'queue_revision_conflict': return '队列已更新，请刷新后重试。'
    case 'steer_target_required': return '当前没有可插话的运行。'
    case 'steer_target_changed': return '当前运行已变化，请刷新后再选择。'
    case 'steer_target_timeout': return '等待当前运行停止超时。可删除本条插话，或编辑后继续队列。'
    case 'queue_item_locked': return '该消息正在启动，暂时不能修改。'
    case 'queue_item_not_found': return '该队列消息已不存在或已启动。'
    case 'task_review_required': return '当前任务有操作需要核对，请先处理。'
    case 'task_state_conflict': return '任务状态已变化，请核对后再继续。'
    case 'full_access_session_unavailable': return '完全访问会话授权已失效，请重新确认或改用普通审批。'
    case 'special_mode_active': return '当前计划或目标尚未结束，消息会在可执行时继续。'
    case 'workspace_changed': return '工作区已变化，请重新核对后再继续。'
    case 'attachment_unavailable': return '附件已失效，请重新添加。'
    case 'model_route_changed': return '模型配置已变化，请重新选择。'
    case 'run_failed': return '上一条消息执行失败，队列已暂停。'
    default: return code ? '消息处理未完成，队列已暂停。' : ''
  }
}

export function chatQueuePauseText(reason: string | undefined): string {
  switch (reason) {
    case 'manual': return '已手动暂停'
    case 'user_cancelled': return '已停止当前运行，队列已暂停'
    case 'restart': return '应用已重启，确认后继续执行'
    case 'run_failed': return '上一条执行失败，队列已暂停'
    case 'item_blocked': return '队列已暂停，请先处理阻塞项'
    default: return reason ? '队列已暂停' : ''
  }
}

export const useChatQueueStore = defineStore('chatQueue', () => {
  const snapshots = ref<Record<string, ChatQueueDTO>>({})
  const feedback = ref<Record<string, string>>({})
  const refreshing = ref<Record<string, boolean>>({})
  const requestSeq = new Map<string, number>()
  // 通知到达与快照返回之间也有乱序窗口。只记录修订下限，不用通知构造队列快照。
  const notifiedRevisions = new Map<string, number>()

  function revisionFor(conversationId: string): number {
    return notifiedRevisions.get(conversationId) ?? snapshots.value[conversationId]?.revision ?? 0
  }

  function snapshotFor(conversationId: string | null | undefined): ChatQueueDTO | null {
    return conversationId ? snapshots.value[conversationId] ?? null : null
  }

  function applySnapshot(snap: ChatQueueDTO | null | undefined): boolean {
    if (!snap || !snap.conversationId) return false
    if (snap.revision < revisionFor(snap.conversationId)) return false
    notifiedRevisions.delete(snap.conversationId)
    snapshots.value[snap.conversationId] = {
      ...snap,
      items: (snap.items ?? []).map((item) => ({ ...item, allowedActions: item.allowedActions ?? [] })),
    }
    return true
  }

  async function refresh(conversationId: string): Promise<ChatQueueDTO | null> {
    if (!conversationId) return null
    const seq = (requestSeq.get(conversationId) ?? 0) + 1
    requestSeq.set(conversationId, seq)
    refreshing.value[conversationId] = true
    try {
      const snap = await ChatService.GetChatQueue(conversationId)
      if (requestSeq.get(conversationId) !== seq || snap?.conversationId !== conversationId || !applySnapshot(snap)) return null
      return snapshots.value[conversationId]
    } catch {
      // 保留已有托盘，但不能把过期缓存当成这次查询确认的前台执行。
      return null
    } finally {
      if (requestSeq.get(conversationId) === seq) refreshing.value[conversationId] = false
    }
  }

  function applyChanged(conversationId: string, revision = 0): Promise<ChatQueueDTO | null> {
    if (revision > revisionFor(conversationId)) notifiedRevisions.set(conversationId, revision)
    return refresh(conversationId)
  }

  function setFeedback(conversationId: string, message: string): void {
    if (!conversationId) return
    feedback.value[conversationId] = message
  }

  function clearFeedback(conversationId: string): void {
    if (conversationId && conversationId in feedback.value) delete feedback.value[conversationId]
  }

  function acceptMutation(conversationId: string, res: ChatQueueMutationResultDTO | null): boolean {
    if (res?.snapshot) applySnapshot(res.snapshot)
    if (!res) {
      setFeedback(conversationId, '操作未能完成，请稍后重试。')
      return false
    }
    if (!res.ok) {
      setFeedback(conversationId, res.message || chatQueueReasonText(res.errorCode) || '操作未能完成，请稍后重试。')
      return false
    }
    clearFeedback(conversationId)
    return true
  }

  async function runMutation(conversationId: string, fn: () => Promise<ChatQueueMutationResultDTO | null>): Promise<boolean> {
    let timer: ReturnType<typeof setTimeout> | undefined
    try {
      const timeout = new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error('队列操作响应超时，请重试。')), 15000)
      })
      return acceptMutation(conversationId, await Promise.race([fn(), timeout]))
    } catch (cause: unknown) {
      setFeedback(conversationId, cleanUserFacingError(cause, '队列操作未能完成，请稍后重试。'))
      return false
    } finally {
      if (timer !== undefined) clearTimeout(timer)
    }
  }

  async function submit(input: ChatInputSubmitInput): Promise<ChatInputSubmitResultDTO | null> {
    try {
      const res = await ChatService.SubmitChatInput(input)
      if (res?.snapshot) applySnapshot(res.snapshot)
      if (!res) setFeedback(input.conversationId, '消息发送未能完成，请稍后重试。')
      else if (!res.ok) setFeedback(input.conversationId, res.message || chatQueueReasonText(res.errorCode))
      else clearFeedback(input.conversationId)
      return res ?? null
    } catch (cause: unknown) {
      setFeedback(input.conversationId, cleanUserFacingError(cause, '消息发送未能完成，请稍后重试。'))
      return null
    }
  }

  async function getItem(conversationId: string, itemId: string): Promise<ChatQueueItemDetailDTO | null> {
    try {
      return await ChatService.GetChatQueueItem(conversationId, itemId)
    } catch (cause: unknown) {
      setFeedback(conversationId, cleanUserFacingError(cause, '读取队列消息失败，请刷新后重试。'))
      return null
    }
  }

  async function updateItem(input: UpdateChatQueueItemInput): Promise<boolean> {
    return runMutation(input.conversationId, () => ChatService.UpdateChatQueueItem(input))
  }

  async function moveItem(conversationId: string, item: { id: string; revision: number }, direction: 'up' | 'down' | 'top'): Promise<boolean> {
    const snap = snapshotFor(conversationId)
    const input: MoveChatQueueItemInput = {
      conversationId, itemId: item.id, expectedQueueRevision: snap?.revision ?? 0,
      expectedItemRevision: item.revision, direction,
    }
    return runMutation(conversationId, () => ChatService.MoveChatQueueItem(input))
  }

  async function removeItem(conversationId: string, item: { id: string; revision: number }): Promise<boolean> {
    const snap = snapshotFor(conversationId)
    return runMutation(conversationId, () => ChatService.DeleteChatQueueItem({
      conversationId, itemId: item.id, expectedQueueRevision: snap?.revision ?? 0, expectedItemRevision: item.revision,
    }))
  }

  async function clear(conversationId: string): Promise<boolean> {
    const snap = snapshotFor(conversationId)
    return runMutation(conversationId, () => ChatService.ClearChatQueue({
      conversationId, expectedQueueRevision: snap?.revision ?? 0, confirm: true,
    }))
  }

  async function setPaused(conversationId: string, paused: boolean): Promise<boolean> {
    const snap = snapshotFor(conversationId)
    return runMutation(conversationId, () => ChatService.SetChatQueuePaused({
      conversationId, expectedQueueRevision: snap?.revision ?? 0, paused,
    }))
  }

  async function stopCurrent(conversationId: string, expectedActiveRunId = ''): Promise<boolean> {
    const snap = snapshotFor(conversationId)
    return runMutation(conversationId, () => ChatService.StopChatQueueCurrent({
      conversationId, expectedQueueRevision: snap?.revision ?? 0, expectedActiveRunId,
    }))
  }

  return {
    snapshots, feedback, refreshing,
    snapshotFor, revisionFor, applySnapshot, refresh, applyChanged,
    submit, getItem, updateItem, moveItem, removeItem, clear, setPaused, stopCurrent,
    setFeedback, clearFeedback,
  }
})
