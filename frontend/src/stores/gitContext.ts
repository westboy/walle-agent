import { defineStore } from 'pinia'
import { ref } from 'vue'
import { FileService, type GitContextDTO, type StreamEvent } from '@/api'

export interface GitBranchNotice {
  from: string
  to: string
  message: string
  whileRunning?: boolean
}

interface GitContextScope {
  conversationId: string
  root: string
  workspaceError: string
}

const noticeDuration = 6000

export function shortGitHead(head: string): string {
  return head ? head.slice(0, 7) : ''
}

export function gitBranchLabel(context: GitContextDTO): string {
  if (!context.available) return ''
  if (context.detached) return context.head ? `HEAD · ${shortGitHead(context.head)}` : 'HEAD'
  return context.branch || 'HEAD'
}

export function gitBranchTitle(context: GitContextDTO): string {
  const label = gitBranchLabel(context)
  if (!label) return ''
  if (context.detached) return `游离 HEAD · ${shortGitHead(context.head ?? '') || '提交未知'}`
  const head = shortGitHead(context.head ?? '')
  return head ? `分支：${context.branch || 'HEAD'} · HEAD ${head}` : `分支：${context.branch || 'HEAD'}`
}

export const useGitContextStore = defineStore('gitContext', () => {
  const snapshot = ref<GitContextDTO | null>(null)
  const notice = ref<GitBranchNotice | null>(null)
  const loading = ref(false)
  const running = ref(false)
  let scope: GitContextScope | null = null
  let generation = 0
  let listening = false
  let refreshTimer: number | undefined
  let noticeTimer: number | undefined

  function clearRefreshTimer(): void {
    if (refreshTimer === undefined) return
    window.clearTimeout(refreshTimer)
    refreshTimer = undefined
  }

  function clearNoticeTimer(): void {
    if (noticeTimer === undefined) return
    window.clearTimeout(noticeTimer)
    noticeTimer = undefined
  }

  function resetState(): void {
    generation += 1
    clearRefreshTimer()
    clearNoticeTimer()
    snapshot.value = null
    notice.value = null
    loading.value = false
  }

  function setScope(conversationId: string | null, root = '', workspaceError = ''): void {
    const next = conversationId ? { conversationId, root, workspaceError } : null
    if (scope?.conversationId === next?.conversationId && scope?.root === next?.root && scope?.workspaceError === next?.workspaceError) return
    scope = next
    resetState()
    if (listening) void load()
  }

  function showChange(previous: GitContextDTO, current: GitContextDTO): void {
    if (!current.available) {
      clearNoticeTimer()
      notice.value = null
      return
    }
    if (!previous.available) return
    const previousIdentity = previous.detached ? `head:${previous.head}` : `branch:${previous.branch}`
    const currentIdentity = current.detached ? `head:${current.head}` : `branch:${current.branch}`
    if (previousIdentity === currentIdentity) return
    const from = gitBranchLabel(previous)
    const to = gitBranchLabel(current)
    clearNoticeTimer()
    notice.value = { from, to, message: `分支已切换：${from} → ${to}`, whileRunning: running.value }
    noticeTimer = window.setTimeout(() => {
      noticeTimer = undefined
      notice.value = null
    }, noticeDuration)
  }

  async function load(): Promise<void> {
    const requestScope = scope
    if (!requestScope || !requestScope.root || requestScope.workspaceError) return
    const requestGeneration = ++generation
    loading.value = true
    try {
      const current = await FileService.GitContext(requestScope.conversationId)
      if (requestGeneration !== generation || scope !== requestScope) return
      const previous = snapshot.value
      snapshot.value = current
      if (previous) showChange(previous, current)
    } catch {
      if (requestGeneration === generation && scope === requestScope) {
        snapshot.value = null
        notice.value = null
      }
    } finally {
      if (requestGeneration === generation && scope === requestScope) loading.value = false
    }
  }

  function scheduleRefresh(delay = 0): void {
    if (!listening || !scope || refreshTimer !== undefined) return
    refreshTimer = window.setTimeout(() => {
      refreshTimer = undefined
      void load()
    }, delay)
  }

  function setRunning(value: boolean): void {
    running.value = value
  }

  function applyChanged(event: StreamEvent): void {
    if (!scope || event.conversationId !== scope.conversationId) return
    if (event.type === 'tool_result' && event.payload?.name === 'shell_exec') scheduleRefresh(120)
    else if (event.type === 'done' || event.type === 'error') scheduleRefresh()
  }

  function onWindowFocus(): void {
    scheduleRefresh()
  }

  function onVisibilityChange(): void {
    if (document.visibilityState === 'visible') scheduleRefresh()
  }

  function startListening(): void {
    if (listening || typeof window === 'undefined') return
    listening = true
    window.addEventListener('focus', onWindowFocus)
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisibilityChange)
    void load()
  }

  function stopListening(): void {
    listening = false
    if (typeof window !== 'undefined') window.removeEventListener('focus', onWindowFocus)
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibilityChange)
    resetState()
  }

  return { snapshot, notice, loading, setScope, setRunning, applyChanged, load, startListening, stopListening }
})
