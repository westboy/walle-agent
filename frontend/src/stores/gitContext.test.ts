import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { FileService, type GitContextDTO, type StreamEvent } from '@/api'
import { gitBranchLabel, gitBranchTitle, useGitContextStore } from './gitContext'

vi.mock('@/api', () => ({
  FileService: { GitContext: vi.fn() },
}))

function context(branch = 'main', head = 'aaaaaaaabbbbbbbbccccccccdddddddd', detached = false): GitContextDTO {
  return { available: true, root: '/repo', branch, head, detached, message: '' } as GitContextDTO
}

function event(type: string, payload: Record<string, unknown> = {}, conversationId = 'c1'): StreamEvent {
  return { type, conversationId, messageId: 'm1', runId: 'r1', seq: 1, payload, timestamp: 1 }
}

async function settle(): Promise<void> {
  await Promise.resolve()
  await Promise.resolve()
}

describe('git context store', () => {
  let pinia: Pinia

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    vi.useFakeTimers()
    vi.clearAllMocks()
    vi.stubGlobal('window', {
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    })
    vi.stubGlobal('document', {
      visibilityState: 'visible',
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    })
  })

  afterEach(() => {
    vi.clearAllTimers()
    vi.useRealTimers()
    vi.unstubAllGlobals()
    disposePinia(pinia)
  })

  it('将普通分支与游离 HEAD 展示为紧凑标签', () => {
    expect(gitBranchLabel(context())).toBe('main')
    expect(gitBranchTitle(context())).toContain('HEAD aaaaaaa')
    expect(gitBranchLabel(context('', 'aaaaaaabbbbbbbb', true))).toBe('HEAD · aaaaaaa')
    expect(gitBranchTitle(context('', 'aaaaaaabbbbbbbb', true))).toBe('游离 HEAD · aaaaaaa')
    expect(gitBranchLabel({ available: false, detached: false } as GitContextDTO)).toBe('')
  })

  it('按会话与根加载轻量上下文，并在失效工作区跳过查询', async () => {
    const store = useGitContextStore()
    vi.mocked(FileService.GitContext).mockResolvedValue(context())
    store.setScope('c1', '/repo', '')
    await store.load()
    expect(FileService.GitContext).toHaveBeenCalledWith('c1')
    expect(store.snapshot?.branch).toBe('main')

    vi.mocked(FileService.GitContext).mockClear()
    store.setScope('c1', '/repo', '目录已失效')
    await store.load()
    expect(FileService.GitContext).not.toHaveBeenCalled()
    expect(store.snapshot).toBeNull()
  })

  it('分支变化时显示短暂切换提示，超时后自动清除', async () => {
    const store = useGitContextStore()
    vi.mocked(FileService.GitContext)
      .mockResolvedValueOnce(context('main'))
      .mockResolvedValueOnce(context('feature/ui'))
    store.setScope('c1', '/repo', '')
    await store.load()
    expect(store.notice).toBeNull()
    store.setRunning(true)
    await store.load()
    expect(store.notice?.message).toBe('分支已切换：main → feature/ui')
    expect(store.notice?.whileRunning).toBe(true)
    expect(store.snapshot?.branch).toBe('feature/ui')
    vi.advanceTimersByTime(6000)
    expect(store.notice).toBeNull()
  })

  it('仓库变为非 Git 目录时清除分支切换提醒', async () => {
    const store = useGitContextStore()
    vi.mocked(FileService.GitContext)
      .mockResolvedValueOnce(context('main'))
      .mockResolvedValueOnce(context('feature/ui'))
      .mockResolvedValueOnce({ available: false, detached: false, message: '当前目录不是 Git 仓库' } as GitContextDTO)
    store.setScope('c1', '/repo', '')
    await store.load()
    await store.load()
    expect(store.notice).not.toBeNull()
    await store.load()
    expect(store.snapshot?.available).toBe(false)
    expect(store.notice).toBeNull()
  })

  it('忽略切换工作区后的迟到响应', async () => {
    const store = useGitContextStore()
    let resolveFirst!: (value: GitContextDTO) => void
    let resolveSecond!: (value: GitContextDTO) => void
    const first = new Promise<GitContextDTO>((resolve) => { resolveFirst = resolve })
    const second = new Promise<GitContextDTO>((resolve) => { resolveSecond = resolve })
    vi.mocked(FileService.GitContext)
      .mockReturnValueOnce(first as ReturnType<typeof FileService.GitContext>)
      .mockReturnValueOnce(second as ReturnType<typeof FileService.GitContext>)
    store.setScope('c1', '/one', '')
    const oldRequest = store.load()
    store.setScope('c2', '/two', '')
    const currentRequest = store.load()
    resolveSecond(context('new'))
    await currentRequest
    resolveFirst(context('old'))
    await oldRequest
    expect(store.snapshot?.branch).toBe('new')
  })

  it('在 Shell 结束与 Run 收尾时刷新，并忽略其他会话和普通工具', async () => {
    const store = useGitContextStore()
    vi.mocked(FileService.GitContext).mockResolvedValue(context())
    store.setScope('c1', '/repo', '')
    store.startListening()
    await settle()
    expect(FileService.GitContext).toHaveBeenCalledTimes(1)

    store.applyChanged(event('tool_result', { name: 'shell_exec' }))
    vi.advanceTimersByTime(120)
    await settle()
    expect(FileService.GitContext).toHaveBeenCalledTimes(2)

    store.applyChanged(event('tool_result', { name: 'file_read' }))
    store.applyChanged(event('tool_result', { name: 'shell_exec' }, 'other'))
    vi.advanceTimersByTime(120)
    await settle()
    expect(FileService.GitContext).toHaveBeenCalledTimes(2)

    store.applyChanged(event('done'))
    vi.advanceTimersByTime(0)
    await settle()
    expect(FileService.GitContext).toHaveBeenCalledTimes(3)
  })

  it('停止监听后清理事件与分支状态', async () => {
    const store = useGitContextStore()
    vi.mocked(FileService.GitContext).mockResolvedValue(context())
    store.setScope('c1', '/repo', '')
    store.startListening()
    await settle()
    expect(store.snapshot?.branch).toBe('main')
    store.stopListening()
    expect(window.removeEventListener).toHaveBeenCalledWith('focus', expect.any(Function))
    expect(store.snapshot).toBeNull()
    expect(store.notice).toBeNull()
  })
})
