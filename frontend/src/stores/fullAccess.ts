import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { ChatService, type FullAccessAvailabilityDTO, type FullAccessSessionDTO, type StreamEvent } from '@/api'

export type FullAccessSession = FullAccessSessionDTO

export const useFullAccessStore = defineStore('fullAccess', () => {
  const available = ref(false)
  const availability = ref<FullAccessAvailabilityDTO | null>(null)
  const checking = ref(false)
  const sessions = ref<FullAccessSession[]>([])
  const revokingSessions = ref<string[]>([])
  const fullAccessRunIds = ref<string[]>([])
  const lastChanged = ref<StreamEvent | null>(null)
  const sessionRevisions = new Map<string, number>()
  const closedSessions = new Map<string, number>()
  let sessionListRequest = 0
  let availabilityRequest = 0
  let availabilityPending: Promise<void> | null = null

  const hasAuthorization = computed(() => sessions.value.length > 0)

  function refreshAvailability(force = false): Promise<void> {
    if (!force && availability.value && !availability.value.retryable) return Promise.resolve()
    if (availabilityPending) return availabilityPending
    const request = ++availabilityRequest
    checking.value = true
    const pending = (async () => {
      try {
        const status = await ChatService.GetFullAccessAvailability()
        if (request !== availabilityRequest) return
        availability.value = status
        available.value = status.available
        if (status.available) await refreshSessions()
      } catch {
        if (request !== availabilityRequest) return
        availability.value = {
          available: false,
          reasonCode: 'availability_check_failed',
          message: '完全访问暂不可用，请稍后重试',
          retryable: true,
          checkedAt: new Date().toISOString(),
        }
        available.value = false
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

  async function refreshSessions(): Promise<boolean> {
    const request = ++sessionListRequest
    try {
      const rows = await ChatService.ListFullAccessSessions('')
      if (request !== sessionListRequest) return false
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
      return true
    } catch {
      return false
    }
  }

  async function refresh(): Promise<void> {
    await refreshSessions()
  }

  function sessionFor(conversationId: string): FullAccessSession | undefined {
    return sessions.value.find((session) => session.conversationId === conversationId && session.state === 'active')
  }

  function isFullAccessRun(runId: string): boolean {
    return !!runId && fullAccessRunIds.value.includes(runId)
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
    if (state === 'active') {
      if ((closedSessions.get(sessionId) ?? 0) < revision) closedSessions.delete(sessionId)
      void refreshSessions()
      return
    }
    const known = sessions.value.find((session) => session.id === sessionId)
    if (known) removeSession(known, revision)
    else closedSessions.set(sessionId, Math.max(closedSessions.get(sessionId) ?? 0, revision))
  }

  function applyChanged(event: StreamEvent): void {
    if (!event.runId) return
    lastChanged.value = event
    const state = event.payload?.state
    if (state === 'active') {
      if (!fullAccessRunIds.value.includes(event.runId)) fullAccessRunIds.value = [...fullAccessRunIds.value, event.runId]
      return
    }
    if (['ended', 'revoked', 'expired'].includes(state)) {
      fullAccessRunIds.value = fullAccessRunIds.value.filter((runId) => runId !== event.runId)
    }
  }

  async function revokeSession(sessionId: string): Promise<void> {
    const session = sessions.value.find((entry) => entry.id === sessionId)
    if (!session || session.state !== 'active' || revokingSessions.value.includes(sessionId)) return
    revokingSessions.value = [...revokingSessions.value, sessionId]
    try {
      try {
        await ChatService.RevokeFullAccessSession(session.conversationId, session.id)
        removeSession(session)
        return
      } catch {
        const confirmed = await refreshSessions()
        if (confirmed && !sessions.value.some((entry) => entry.id === session.id)) return
        throw new Error('撤回结果未确认，请重试')
      }
    } finally {
      revokingSessions.value = revokingSessions.value.filter((id) => id !== sessionId)
    }
  }

  return {
    available, availability, checking, sessions, revokingSessions, hasAuthorization, lastChanged,
    initialize, refreshAvailability, refresh, sessionFor, isFullAccessRun,
    applyChanged, applySessionChanged, revokeSession,
  }
})
