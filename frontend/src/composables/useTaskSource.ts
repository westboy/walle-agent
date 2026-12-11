import { useRouter } from 'vue-router'
import { useConversationStore } from '@/stores/conversation'
import { useMessageJump } from '@/composables/useMessageJump'

let navigationSequence = 0

export function useTaskSource() {
  const router = useRouter()
  const conversations = useConversationStore()
  const { request: requestMessageJump } = useMessageJump()

  async function openTaskSource(conversationId?: string, runId?: string, taskId?: string): Promise<boolean> {
    const request = ++navigationSequence
    if (!conversationId) {
      if (!taskId) return false
      await router.push({ name: 'tasks', query: { taskId } })
      const route = router.currentRoute.value
      return request === navigationSequence && route.name === 'tasks' && route.query.taskId === taskId
    }

    if (!conversations.conversations.some((entry) => entry.id === conversationId)) {
      await conversations.loadConversations()
    }
    if (request !== navigationSequence) return false

    const source = conversations.conversations.find((entry) => entry.id === conversationId)
    if (!source) throw new Error('来源对话已删除或无法打开')

    await router.push({ name: 'chat' })
    if (request !== navigationSequence || router.currentRoute.value.name !== 'chat') return false
    await conversations.selectConversation(conversationId)
    if (
      request !== navigationSequence ||
      conversations.activeId !== conversationId ||
      router.currentRoute.value.name !== 'chat'
    ) return false

    if (runId) {
      const sourceMessage = conversations.messages[conversationId]?.find((item) =>
        item.role === 'assistant' && item.runId === runId,
      )
      if (sourceMessage) requestMessageJump(sourceMessage.id)
    }
    return true
  }

  return { openTaskSource }
}
