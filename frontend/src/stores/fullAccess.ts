import { defineStore } from 'pinia'
import { ref, shallowRef } from 'vue'
import { ChatService, type FullAccessRunDTO, type StreamEvent } from '@/api'

type FullAccessState = 'active' | 'revoked' | 'expired' | 'ended'
export type FullAccessRun = Pick<FullAccessRunDTO, 'runId' | 'conversationId' | 'projectId'> & {
  state: FullAccessState
  receiptError?: boolean
}

export function fullAccessStatus(run: FullAccessRun): string {
  switch (run.state) {
    case 'revoked': return run.receiptError ? '权限已撤回，正在停止（授权记录保存失败）' : '权限已撤回，正在停止'
    case 'expired': return run.receiptError ? '权限已到期，正在停止（授权记录保存失败）' : '权限已到期，正在停止'
    case 'ended': return run.receiptError ? '结果待确认，授权记录保存失败' : '结果待确认'
    default: return '完全访问权限'
  }
}

export const useFullAccessStore = defineStore('fullAccess', () => {
  const available = ref(false)
  const runs = ref<FullAccessRun[]>([])
  const revoking = ref<string[]>([])
  const lastChanged = shallowRef<StreamEvent | null>(null)
  const closedRuns = new Map<string, Exclude<FullAccessState, 'active'>>()
  let listRequest = 0

  async function initialize(): Promise<void> {
    // 边界未验证、旧后端或 IPC 不可用时保持入口关闭。
    try {
      available.value = await ChatService.FullAccessAvailable()
      if (available.value) await refresh()
    } catch {
      available.value = false
    }
  }

  async function refresh(): Promise<void> {
    const request = ++listRequest
    try {
      const active = await ChatService.ListActiveFullAccess('')
      if (request !== listRequest) return
      runs.value = [
        ...active.filter((run) => !closedRuns.has(run.runId)).map((run): FullAccessRun => ({ ...run, state: 'active' })),
        ...runs.value.filter((run) => run.state !== 'active'),
      ]
    } catch {
      // 保留已知的运行和撤回入口，等待事件对账。
    }
  }

  function upsert(run: FullAccessRun): void {
    runs.value = [run, ...runs.value.filter((entry) => entry.runId !== run.runId)]
  }

  function markStopping(run: FullAccessRun, state: 'revoked' | 'expired'): void {
    if (closedRuns.has(run.runId)) return
    closedRuns.set(run.runId, state)
    upsert({ ...run, state })
  }

  function applyChanged(event: StreamEvent): void {
    if (!event.runId || !event.conversationId) return
    const payload = event.payload
    const runId = event.runId
    const knownRun = runs.value.find((run) => run.runId === runId)
    const source: FullAccessRun = {
      runId,
      conversationId: event.conversationId,
      projectId: payload?.projectId || knownRun?.projectId || '',
      state: knownRun?.state ?? 'active',
      receiptError: knownRun?.receiptError || payload?.receiptError === true,
    }
    lastChanged.value = event
    switch (payload?.state) {
      case 'active':
        if (!closedRuns.has(runId)) {
          upsert(source)
          void refresh()
        }
        break
      case 'revoked':
      case 'expired':
        markStopping(source, payload.state)
        break
      case 'ended':
        if (closedRuns.get(runId) === 'ended') return
        closedRuns.set(runId, 'ended')
        if (payload.outcome === 'needs_review' || payload.receiptError) {
          upsert({ ...source, state: 'ended' })
        } else {
          runs.value = runs.value.filter((run) => run.runId !== runId)
        }
        break
    }
  }

  async function revoke(runId: string): Promise<void> {
    const run = runs.value.find((entry) => entry.runId === runId)
    if (!run || run.state !== 'active' || revoking.value.includes(runId)) return
    revoking.value = [...revoking.value, runId]
    try {
      await ChatService.RevokeFullAccess(runId)
      markStopping(run, 'revoked')
    } finally {
      revoking.value = revoking.value.filter((id) => id !== runId)
    }
  }

  function dismissResult(runId: string): void {
    runs.value = runs.value.filter((run) => run.runId !== runId || run.state !== 'ended')
  }

  return { available, runs, revoking, lastChanged, initialize, refresh, applyChanged, revoke, dismissResult }
})
