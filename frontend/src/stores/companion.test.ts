import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defaultCompanionDesktopObservation, defaultCompanionSettings, isCompanionQuietTime, useCompanionStore } from './companion'

const api = vi.hoisted(() => ({
  GetSettings: vi.fn(),
  SaveSettings: vi.fn(),
  ShowMainWindow: vi.fn(),
  HideCompanion: vi.fn(),
  OpenSettings: vi.fn(),
  GetShortcutError: vi.fn(),
  GetDesktopObservation: vi.fn(),
  SetDesktopObservationAuthorized: vi.fn(),
  IsGenerating: vi.fn(),
  GetSnapshot: vi.fn(),
  SendMessage: vi.fn(),
}))
vi.mock('@/api', () => ({ CompanionService: api }))

describe('桌面伙伴偏好与对话', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    setActivePinia(createPinia())
    api.GetSettings.mockResolvedValue(defaultCompanionSettings())
    api.SaveSettings.mockResolvedValue(undefined)
    api.ShowMainWindow.mockResolvedValue(undefined)
    api.HideCompanion.mockResolvedValue(undefined)
    api.OpenSettings.mockResolvedValue(undefined)
    api.GetShortcutError.mockResolvedValue('')
    api.GetDesktopObservation.mockResolvedValue(defaultCompanionDesktopObservation())
    api.SetDesktopObservationAuthorized.mockResolvedValue(defaultCompanionDesktopObservation())
    api.IsGenerating.mockResolvedValue(false)
    api.GetSnapshot.mockResolvedValue({
      status: 'idle',
      conversationId: '',
      taskId: '',
      runId: '',
      title: '',
      step: '',
      waiting: false,
      needsReview: false,
      revision: 0,
      updatedAt: '',
      startedAt: '',
      waitingSince: '',
      failureCode: '',
      consecutiveFailures: 0,
    })
    api.SendMessage.mockResolvedValue({
      conversationId: 'conversation-1',
      userMessageId: 'user-1',
      assistantMessageId: 'assistant-1',
      runId: 'run-1',
    })
  })

  it('默认关闭，读取后保留服务端设置与快捷键状态', async () => {
    const store = useCompanionStore()
    expect(store.settings.enabled).toBe(false)
    api.GetSettings.mockResolvedValue({ ...defaultCompanionSettings(), enabled: true, scale: 1.25 })
    api.GetShortcutError.mockResolvedValue('快捷键冲突')
    await store.load()
    expect(store.settings.enabled).toBe(true)
    expect(store.settings.scale).toBe(1.25)
    expect(store.shortcutError).toBe('快捷键冲突')
    expect(store.loaded).toBe(true)
  })

  it('加载本次运行的前台观察状态', async () => {
    const observing = {
      ...defaultCompanionDesktopObservation(),
      supported: true,
      authorized: true,
      observing: true,
      otherAppActive: true,
      state: 'observing',
      message: '正在观察：其他应用在前台。',
    }
    api.GetDesktopObservation.mockResolvedValue(observing)
    const store = useCompanionStore()
    await store.load()
    expect(store.desktop).toEqual(observing)
  })

  it('前台观察授权只调用运行期入口，失败时保留原状态', async () => {
    const store = useCompanionStore()
    await store.load()
    const observing = {
      ...defaultCompanionDesktopObservation(),
      supported: true,
      authorized: true,
      observing: true,
      state: 'observing',
      message: '正在观察：walle 在前台。',
    }
    api.SetDesktopObservationAuthorized.mockResolvedValueOnce(observing)
    await store.setDesktopObservationAuthorized(true)
    expect(api.SetDesktopObservationAuthorized).toHaveBeenCalledWith(true)
    expect(store.desktop).toEqual(observing)
    expect(api.SaveSettings).not.toHaveBeenCalled()

    api.SetDesktopObservationAuthorized.mockRejectedValueOnce(new Error('probe failed'))
    await expect(store.setDesktopObservationAuthorized(false)).rejects.toThrow('probe failed')
    expect(store.desktop).toEqual(observing)
    expect(store.desktopSaving).toBe(false)
  })

  it('保存失败不更新本地偏好', async () => {
    const store = useCompanionStore()
    await store.load()
    api.SaveSettings.mockRejectedValueOnce(new Error('write failed'))
    await expect(store.setEnabled(true)).rejects.toThrow('write failed')
    expect(store.settings.enabled).toBe(false)
    expect(store.saving).toBe(false)
  })

  it('只接受四个缩放档位，并保存完整设置', async () => {
    const store = useCompanionStore()
    await store.load()
    await store.setScale(2)
    expect(api.SaveSettings).not.toHaveBeenCalled()
    await store.setScale(1.5)
    expect(api.SaveSettings).toHaveBeenCalledWith({ ...defaultCompanionSettings(), scale: 1.5 })
    expect(store.settings.scale).toBe(1.5)
  })

  it('静音、休息与关闭快捷键都走持久化设置', async () => {
    const store = useCompanionStore()
    await store.load()
    await store.setMuted(true)
    await store.setResting(true)
    await store.setShortcut('off')
    expect(store.settings.muted).toBe(true)
    expect(store.settings.resting).toBe(true)
    expect(store.settings.shortcut).toBe('off')
    expect(api.SaveSettings).toHaveBeenCalledTimes(3)
  })

  it('打开主窗口、设置与隐藏伙伴走服务入口', async () => {
    const store = useCompanionStore()
    await store.openMain()
    await store.openSettings()
    await store.hide()
    expect(api.ShowMainWindow).toHaveBeenCalledWith('')
    expect(api.OpenSettings).toHaveBeenCalledOnce()
    expect(api.HideCompanion).toHaveBeenCalledOnce()
  })

  it('发送复用服务入口并记录最近输入', async () => {
    const store = useCompanionStore()
    api.IsGenerating.mockResolvedValue(true)
    const result = await store.send('  你好  ')
    expect(api.SendMessage).toHaveBeenCalledWith('你好')
    expect(result?.conversationId).toBe('conversation-1')
    expect(store.lastSent).toBe('你好')
    expect(store.generating).toBe(true)
    expect(store.sending).toBe(false)
  })

  it('执行中不重复发送', async () => {
    const store = useCompanionStore()
    store.generating = true
    expect(await store.send('你好')).toBeNull()
    expect(api.SendMessage).not.toHaveBeenCalled()
  })

  it('发送错误经统一清洗，不暴露英文或 SQL 原文', async () => {
    const store = useCompanionStore()
    api.SendMessage.mockRejectedValueOnce(new Error('sql: database is locked'))
    expect(await store.send('你好')).toBeNull()
    expect(store.error).toBe('消息发送失败，请检查网络或模型配置后重试。')
    expect(store.generating).toBe(false)
  })
})

function companionSnapshot(overrides: Record<string, unknown> = {}) {
  return {
    status: 'idle',
    conversationId: 'conversation-1',
    taskId: 'task-1',
    runId: 'run-1',
    title: '测试任务',
    step: '',
    waiting: false,
    needsReview: false,
    revision: 1,
    updatedAt: '2026-12-28T12:00:00Z',
    startedAt: '',
    waitingSince: '',
    failureCode: '',
    consecutiveFailures: 0,
    ...overrides,
  }
}

describe('桌面伙伴任务状态与安抚', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    setActivePinia(createPinia())
    api.GetSettings.mockResolvedValue(defaultCompanionSettings())
    api.SaveSettings.mockResolvedValue(undefined)
    api.ShowMainWindow.mockResolvedValue(undefined)
    api.HideCompanion.mockResolvedValue(undefined)
    api.OpenSettings.mockResolvedValue(undefined)
    api.GetShortcutError.mockResolvedValue('')
    api.GetDesktopObservation.mockResolvedValue(defaultCompanionDesktopObservation())
    api.SetDesktopObservationAuthorized.mockResolvedValue(defaultCompanionDesktopObservation())
    api.IsGenerating.mockResolvedValue(false)
    api.GetSnapshot.mockResolvedValue(companionSnapshot())
    api.SendMessage.mockResolvedValue({
      conversationId: 'conversation-1',
      userMessageId: 'user-1',
      assistantMessageId: 'assistant-1',
      runId: 'run-1',
    })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('加载持久快照并显示等待确认的持续气泡', async () => {
    api.GetSnapshot.mockResolvedValue(companionSnapshot({ status: 'waiting', waiting: true, waitingSince: new Date().toISOString() }))
    const store = useCompanionStore()
    await store.load()
    expect(store.status).toBe('waiting')
    expect(store.bubble).toMatchObject({ kind: 'status:waiting', persistent: true, tone: 'warning' })
  })

  it('旧快照响应不能覆盖新快照', async () => {
    let resolveOld!: (value: unknown) => void
    api.GetSnapshot
      .mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve }))
      .mockResolvedValueOnce(companionSnapshot({ status: 'working', revision: 2 }))
    const store = useCompanionStore()
    const oldRequest = store.refreshSnapshot()
    const newRequest = store.refreshSnapshot()
    await newRequest
    resolveOld(companionSnapshot({ status: 'thinking', revision: 1 }))
    await oldRequest
    expect(store.snapshot?.revision).toBe(2)
    expect(store.status).toBe('working')
  })

  it('done 展示 8 秒后回落到 idle', async () => {
    vi.useFakeTimers()
    api.GetSnapshot.mockResolvedValue(companionSnapshot({ status: 'done' }))
    const store = useCompanionStore()
    await store.load()
    expect(store.status).toBe('done')
    await vi.advanceTimersByTimeAsync(8000)
    expect(store.status).toBe('idle')
    api.GetSnapshot.mockResolvedValue(companionSnapshot({ status: 'done', runId: 'run-2', revision: 2 }))
    await store.refreshSnapshot()
    expect(store.status).toBe('done')
    await vi.advanceTimersByTimeAsync(8000)
    expect(store.status).toBe('idle')
  })

  it('等待确认气泡关闭后同修订不重复弹出，新修订恢复提示', async () => {
    api.GetSnapshot.mockResolvedValue(companionSnapshot({ status: 'waiting', waiting: true, revision: 1 }))
    const store = useCompanionStore()
    await store.load()
    store.dismissBubble()
    await store.refreshSnapshot()
    expect(store.bubble).toBeNull()
    api.GetSnapshot.mockResolvedValue(companionSnapshot({ status: 'waiting', waiting: true, revision: 2 }))
    await store.refreshSnapshot()
    expect(store.bubble).toMatchObject({ kind: 'status:waiting', persistent: true })
  })

  it('静音、休息和安静时段都抑制气泡', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-28T23:00:00'))
    api.GetSettings.mockResolvedValue({ ...defaultCompanionSettings(), muted: true })
    const store = useCompanionStore()
    await store.load()
    expect(store.bubble).toBeNull()

    store.applySettings({ ...defaultCompanionSettings(), resting: true })
    await store.refreshSnapshot()
    expect(store.status).toBe('resting')
    expect(store.bubble).toBeNull()

    store.applySettings({ ...defaultCompanionSettings(), quietStart: '22:00', quietEnd: '07:00' })
    await store.refreshSnapshot()
    expect(store.bubble).toBeNull()
  })

  it('同一连续失败只安抚一次', async () => {
    api.GetSnapshot.mockResolvedValue(companionSnapshot({ status: 'error', needsReview: true, consecutiveFailures: 2 }))
    const store = useCompanionStore()
    await store.load()
    expect(store.bubble?.kind).toBe('soothe:failure')
    store.dismissBubble()
    await store.refreshSnapshot()
    expect(store.bubble).toBeNull()
  })

  it('长任务同一 Run 只安抚一次', async () => {
    api.GetSnapshot.mockResolvedValue(companionSnapshot({ status: 'working', startedAt: new Date(Date.now() - 10 * 60_000).toISOString() }))
    const store = useCompanionStore()
    await store.load()
    expect(store.bubble?.kind).toBe('soothe:long_task')
    store.dismissBubble()
    await store.refreshSnapshot()
    expect(store.bubble).toBeNull()
  })

  it('疲惫与危机输入使用固定话术且同类安抚受冷却限制', () => {
    const store = useCompanionStore()
    store.noticeUserInput('今天真的有点累')
    expect(store.bubble?.kind).toBe('soothe:fatigue')
    store.dismissBubble()
    store.noticeUserInput('我又累了')
    expect(store.bubble).toBeNull()

    store.noticeUserInput('我不想活了')
    expect(store.bubble?.kind).toBe('soothe:crisis')
    expect(store.bubble?.text).toContain('急救')
  })

  it('安静时段支持跨午夜且空值表示关闭', () => {
    expect(isCompanionQuietTime({ quietStart: '', quietEnd: '' }, new Date('2026-12-28T23:00:00'))).toBe(false)
    expect(isCompanionQuietTime({ quietStart: '22:00', quietEnd: '07:00' }, new Date('2026-12-28T23:00:00'))).toBe(true)
    expect(isCompanionQuietTime({ quietStart: '22:00', quietEnd: '07:00' }, new Date('2026-12-28T06:00:00'))).toBe(true)
    expect(isCompanionQuietTime({ quietStart: '22:00', quietEnd: '07:00' }, new Date('2026-12-28T12:00:00'))).toBe(false)
    expect(isCompanionQuietTime({ quietStart: '09:00', quietEnd: '17:30' }, new Date('2026-12-28T12:00:00'))).toBe(true)
  })
})
