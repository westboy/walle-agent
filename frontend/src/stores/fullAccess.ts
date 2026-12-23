import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { ChatService, type FullAccessAvailabilityDTO, type FullAccessRunDTO, type FullAccessSessionDTO, type StreamEvent } from '@/api'

type FullAccessState = 'active' | 'revoked' | 'expired' | 'ended'
export type FullAccessRun = Pick<FullAccessRunDTO, 'runId' | 'conversationId' | 'projectId' | 'sessionId' | 'expiresAt'> & {
  state: FullAccessState
  receiptError?: boolean
}
export type FullAccessSession = FullAccessSessionDTO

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
  const availability = ref<FullAccessAvailabilityDTO | null>(null)
  const checking = ref(false)
  const availabilityError = ref('')
  const sessions = ref<FullAccessSession[]>([])
  const runs = ref<FullAccessRun[]>([])
  const revoking = ref<string[]>([])
  const revokingSessions = ref<string[]>([])
  const lastChanged = shallowRef<StreamEvent | null>(null)
  const lastSessionChanged = shallowRef<StreamEvent | null>(null)
  const closedRuns = new Map<string, Exclude<FullAccessState, 'active'>>()
  const sessionRevisions = new Map<string, number>()
  const closedSessions = new Map<string, number>()
  const hasActivity = computed(() => sessions.value.length > 0 || runs.value.length > 0)
  let listRequest = 0
  let sessionListRequest = 0
  let availabilityRequest = 0
  let availabilityPending: Promise<void> | null = null

  function refreshAvailability(force = false): Promise<void> {
    // 已确认可用或明确不可重试时保持现状；其余状态在菜单打开或窗口聚焦时重新探测。
    if (!force && availability.value && !availability.value.retryable) return Promise.resolve()
    if (availabilityPending) return availabilityPending
    const request = ++availabilityRequest
    checking.value = true
    availabilityError.value = ''
    const pending = (async () => {
      try {
        const status = await ChatService.GetFullAccessAvailability()
        if (request !== availabilityRequest) return
        availability.value = status
        available.value = status.available
        if (status.available) await refresh()
      } catch (error) {
        if (request !== availabilityRequest) return
        availability.value = {
          available: false,
          reasonCode: 'availability_check_failed',
          message: '无法检查完全访问状态，请重试',
          retryable: true,
          checkedAt: new Date().toISOString(),
        }
        available.value = false
        availabilityError.value = error instanceof Error ? error.message : String(error)
      } finally {
        if (request === availabilityRequest) checking.value = false
      }
    })()
    availabilityPending = pending
    void pending.finally(() => {
      if (availabilityPending === pending) availabilityPending = null
    })
    return pending
  }

  async function initialize(): Promise<void> {
    await refreshAvailability(true)
  }

  async function refreshRuns(): Promise<void> {
    const request = ++listRequest
    try {
      const active = await ChatService.ListActiveFullAccess('')
      if (request !== listRequest) return
      const activeRuns = active
        .filter((run) => !closedRuns.has(run.runId))
        .map((run): FullAccessRun => ({ ...run, state: 'active' }))
      runs.value = [
        ...activeRuns,
        ...runs.value.filter((run) => run.state !== 'active' && !activeRuns.some((entry) => entry.runId === run.runId)),
      ]
    } catch {
      // 保留已知的运行和撤回入口，等待事件对账。
    }
  }

  async function refreshSessions(): Promise<void> {
    const request = ++sessionListRequest
    try {
      const rows = await ChatService.ListFullAccessSessions('')
      if (request !== sessionListRequest) return
      const next: FullAccessSession[] = []
      for (const row of rows) {
        if (row.state !== 'active') continue
        const knownRevision = sessionRevisions.get(row.id) ?? 0
        const closedRevision = closedSessions.get(row.id) ?? 0
        if (row.revision < knownRevision || row.revision <= closedRevision) continue
        if (row.revision > closedRevision) closedSessions.delete(row.id)
        sessionRevisions.set(row.id, Math.max(knownRevision, row.revision))
        next.push(row)
      }
      sessions.value = next.sort((a, b) =>
        a.conversationId.localeCompare(b.conversationId) || a.confirmedAt.localeCompare(b.confirmedAt) || a.id.localeCompare(b.id),
      )
    } catch {
      // 事件可能先于查询到达；保留已知授权，等待下次对账。
    }
  }

  async function refresh(): Promise<void> {
    await Promise.all([refreshRuns(), refreshSessions()])
  }

  function sessionFor(conversationId: string): FullAccessSession | undefined {
    return sessions.value.find((session) => session.conversationId === conversationId && session.state === 'active')
  }

  function upsert(run: FullAccessRun): void {
    runs.value = [run, ...runs.value.filter((entry) => entry.runId !== run.runId)]
  }

  function markStopping(run: FullAccessRun, state: 'revoked' | 'expired'): void {
    if (closedRuns.has(run.runId)) return
    closedRuns.set(run.runId, state)
    upsert({ ...run, state })
  }

  function removeSession(session: FullAccessSession, revision = session.revision): void {
    closedSessions.set(session.id, Math.max(closedSessions.get(session.id) ?? 0, revision))
    sessionRevisions.set(session.id, Math.max(sessionRevisions.get(session.id) ?? 0, revision))
    sessions.value = sessions.value.filter((entry) => entry.id !== session.id)
  }

  function applySessionChanged(event: StreamEvent): void {
    const payload = event.payload
    const conversationId = event.conversationId || payload?.conversationId
    const sessionId = payload?.sessionId
    const revision = payload?.revision
    const state = payload?.state
    if (!conversationId || typeof sessionId !== 'string' || !sessionId || !Number.isSafeInteger(revision) || revision < 1) return
    if (!['active', 'revoked', 'interrupted'].includes(state)) return
    if (revision <= (sessionRevisions.get(sessionId) ?? 0)) return
    sessionRevisions.set(sessionId, revision)
    lastSessionChanged.value = event
    if (state === 'active') {
      if ((closedSessions.get(sessionId) ?? 0) < revision) closedSessions.delete(sessionId)
      void refreshSessions()
      return
    }
    const known = sessions.value.find((session) => session.id === sessionId)
    if (known) removeSession(known, revision)
    else closedSessions.set(sessionId, Math.max(closedSessions.get(sessionId) ?? 0, revision))
    for (const run of runs.value.filter((entry) => entry.sessionId === sessionId && entry.state === 'active')) {
      markStopping(run, 'revoked')
    }
    void refreshRuns()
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
      sessionId: payload?.sessionId || knownRun?.sessionId,
      expiresAt: knownRun?.expiresAt,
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

  async function revokeSession(sessionId: string): Promise<void> {
    const session = sessions.value.find((entry) => entry.id === sessionId)
    if (!session || session.state !== 'active' || revokingSessions.value.includes(sessionId)) return
    revokingSessions.value = [...revokingSessions.value, sessionId]
    try {
      await ChatService.RevokeFullAccessSession(session.conversationId, session.id)
      removeSession(session)
      for (const run of runs.value.filter((entry) => entry.sessionId === session.id && entry.state === 'active')) {
        markStopping(run, 'revoked')
      }
    } catch (cause: unknown) {
      // 服务端先撤销内存授权再保存回执；保存失败不得在界面恢复权限。
      removeSession(session)
      for (const run of runs.value.filter((entry) => entry.sessionId === session.id && entry.state === 'active')) {
        markStopping(run, 'revoked')
      }
      throw cause
    } finally {
      revokingSessions.value = revokingSessions.value.filter((id) => id !== sessionId)
    }
  }

  function dismissResult(runId: string): void {
    runs.value = runs.value.filter((run) => run.runId !== runId || run.state !== 'ended')
  }

  return {
    available, availability, checking, availabilityError,
    sessions, runs, revoking, revokingSessions, lastChanged, lastSessionChanged, hasActivity,
    initialize, refreshAvailability, refresh, sessionFor, applyChanged, applySessionChanged, revoke, revokeSession, dismissResult,
  }
})
