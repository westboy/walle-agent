import { useRouter } from 'vue-router'
import { useConversationStore } from '@/stores/conversation'
import { useWorkspaceStore } from '@/stores/workspace'

let navigationSequence = 0

export function useTaskSource() {
  const router = useRouter()
  const conversations = useConversationStore()
  const workspace = useWorkspaceStore()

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
      // 等待消息加载后再次按来源会话同步，避免把结果标签打开在先前的工作区。
      workspace.syncConversation(conversationId, source.effectiveWorkspace || source.workspacePath || 'unbound')
      workspace.openRun(runId)
    }
    return true
  }

  return { openTaskSource }
}
