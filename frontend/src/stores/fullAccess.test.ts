import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { ChatService, type FullAccessAvailabilityDTO, type FullAccessRunDTO, type FullAccessSessionDTO, type StreamEvent } from '@/api'
import { useFullAccessStore } from './fullAccess'

vi.mock('@/api', () => ({
  ChatService: {
    GetFullAccessAvailability: vi.fn(),
    ListActiveFullAccess: vi.fn(),
    ListFullAccessSessions: vi.fn(),
    RevokeFullAccess: vi.fn(),
    RevokeFullAccessSession: vi.fn(),
  },
}))

function availableStatus(): FullAccessAvailabilityDTO {
  return { available: true, retryable: false, checkedAt: '2026-12-23T03:00:00Z' }
}

function session(revision = 1): FullAccessSessionDTO {
  return {
    id: 'session-1', conversationId: 'conversation-1', projectId: 'project-1', firstRunId: 'run-1',
    state: 'active', confirmedAt: '2026-12-19T10:00:00Z', revision,
  }
}

function run(sessionId = 'session-1'): FullAccessRunDTO {
  return { runId: 'run-1', conversationId: 'conversation-1', projectId: 'project-1', sessionId }
}

function event(type: string, payload: Record<string, unknown>, runId = ''): StreamEvent {
  return { type, conversationId: 'conversation-1', messageId: '', runId, seq: 1, payload, timestamp: 1 }
}

describe('full access store session authorization', () => {
  let pinia: Pinia

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    vi.clearAllMocks()
    vi.mocked(ChatService.GetFullAccessAvailability).mockResolvedValue(availableStatus())
    vi.mocked(ChatService.ListActiveFullAccess).mockResolvedValue([])
    vi.mocked(ChatService.ListFullAccessSessions).mockResolvedValue([])
    vi.mocked(ChatService.RevokeFullAccessSession).mockResolvedValue(undefined)
  })

  afterEach(() => disposePinia(pinia))

  it('keeps the entry closed with a reason when the boundary probe fails', async () => {
    vi.mocked(ChatService.GetFullAccessAvailability).mockResolvedValue({
      available: false,
      reasonCode: 'shell_start_failed',
      message: '无法启动受管命令进程，请重试',
      retryable: true,
      checkedAt: '2026-12-23T03:00:00Z',
    })
    const store = useFullAccessStore()
    await store.initialize()
    expect(store.available).toBe(false)
    expect(store.availability?.reasonCode).toBe('shell_start_failed')
    expect(store.availability?.message).toContain('请重试')
  })

  it('retries a transient availability failure and restores the entry', async () => {
    vi.mocked(ChatService.GetFullAccessAvailability)
      .mockRejectedValueOnce(new Error('ipc unavailable'))
      .mockResolvedValueOnce(availableStatus())
    const store = useFullAccessStore()
    await store.initialize()
    expect(store.available).toBe(false)
    expect(store.availability?.reasonCode).toBe('availability_check_failed')

    await store.refreshAvailability()
    expect(store.available).toBe(true)
    expect(store.availability?.available).toBe(true)
    expect(ChatService.GetFullAccessAvailability).toHaveBeenCalledTimes(2)
  })

  it('merges concurrent availability checks', async () => {
    let resolve!: (status: FullAccessAvailabilityDTO) => void
    vi.mocked(ChatService.GetFullAccessAvailability).mockReturnValue(new Promise((done) => { resolve = done }) as ReturnType<typeof ChatService.GetFullAccessAvailability>)
    const store = useFullAccessStore()
    const first = store.initialize()
    const second = store.refreshAvailability(true)
    expect(store.checking).toBe(true)
    resolve(availableStatus())
    await Promise.all([first, second])
    expect(ChatService.GetFullAccessAvailability).toHaveBeenCalledTimes(1)
    expect(store.checking).toBe(false)
  })

  it('does not repeatedly retry a non-retryable unavailable state', async () => {
    vi.mocked(ChatService.GetFullAccessAvailability).mockResolvedValue({
      available: false,
      reasonCode: 'elevated_token',
      message: '请以普通用户权限启动 walle',
      retryable: false,
      checkedAt: '2026-12-23T03:00:00Z',
    })
    const store = useFullAccessStore()
    await store.initialize()
    await store.refreshAvailability()
    expect(ChatService.GetFullAccessAvailability).toHaveBeenCalledTimes(1)
  })

  it('loads idle session authorizations independently from active runs', async () => {
    vi.mocked(ChatService.ListFullAccessSessions).mockResolvedValue([session()])
    const store = useFullAccessStore()
    await store.initialize()
    expect(store.sessions.map((entry) => entry.id)).toEqual(['session-1'])
    expect(store.runs).toEqual([])
    expect(store.hasActivity).toBe(true)
  })

  it('handles a session event without runId and refreshes durable state', async () => {
    const store = useFullAccessStore()
    vi.mocked(ChatService.ListFullAccessSessions).mockResolvedValue([session(2)])
    store.applySessionChanged(event('full_access_session_changed', {
      conversationId: 'conversation-1', sessionId: 'session-1', state: 'active', revision: 2,
    }))
    await vi.waitFor(() => expect(store.sessions[0]?.revision).toBe(2))
    expect(store.lastSessionChanged?.type).toBe('full_access_session_changed')
  })

  it('does not let a stale active list restore a revoked session', async () => {
    const store = useFullAccessStore()
    vi.mocked(ChatService.ListFullAccessSessions).mockResolvedValue([session()])
    await store.refresh()
    store.applySessionChanged(event('full_access_session_changed', {
      conversationId: 'conversation-1', sessionId: 'session-1', state: 'revoked', revision: 2, reason: 'user_revoked',
    }))
    await store.refresh()
    expect(store.sessions).toEqual([])
  })

  it('keeps the session authorization when its run ends', async () => {
    const store = useFullAccessStore()
    vi.mocked(ChatService.ListFullAccessSessions).mockResolvedValue([session()])
    vi.mocked(ChatService.ListActiveFullAccess).mockResolvedValue([run()])
    await store.refresh()
    store.applyChanged(event('full_access_changed', {
      conversationId: 'conversation-1', projectId: 'project-1', sessionId: 'session-1',
      state: 'ended', outcome: 'checked',
    }, 'run-1'))
    expect(store.runs).toEqual([])
    expect(store.sessions.map((entry) => entry.id)).toEqual(['session-1'])
  })

  it('revokes by session id and stops associated runs', async () => {
    const store = useFullAccessStore()
    vi.mocked(ChatService.ListFullAccessSessions).mockResolvedValue([session()])
    vi.mocked(ChatService.ListActiveFullAccess).mockResolvedValue([run()])
    await store.refresh()
    await store.revokeSession('session-1')
    expect(ChatService.RevokeFullAccessSession).toHaveBeenCalledWith('conversation-1', 'session-1')
    expect(store.sessions).toEqual([])
    expect(store.runs[0]?.state).toBe('revoked')
  })

  it('keeps authorization revoked locally when receipt persistence fails', async () => {
    const store = useFullAccessStore()
    vi.mocked(ChatService.ListFullAccessSessions).mockResolvedValue([session()])
    await store.refresh()
    vi.mocked(ChatService.RevokeFullAccessSession).mockRejectedValue(new Error('保存回执失败'))
    await expect(store.revokeSession('session-1')).rejects.toThrow('保存回执失败')
    expect(store.sessions).toEqual([])
  })

  it('ignores late older session events', async () => {
    const store = useFullAccessStore()
    store.applySessionChanged(event('full_access_session_changed', {
      conversationId: 'conversation-1', sessionId: 'session-1', state: 'revoked', revision: 3,
    }))
    store.applySessionChanged(event('full_access_session_changed', {
      conversationId: 'conversation-1', sessionId: 'session-1', state: 'active', revision: 2,
    }))
    expect(store.sessions).toEqual([])
    expect(store.lastSessionChanged?.payload?.revision).toBe(3)
  })
})
