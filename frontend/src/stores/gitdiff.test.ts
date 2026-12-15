import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { FileService, RunResultService, type ConversationDTO, type GitChangesDTO, type GitDiffDTO } from '@/api'
import { useConversationStore } from './conversation'
import { useDiffPage, useGitDiffStore } from './gitdiff'

vi.mock('@/api', () => ({
  FileService: { GitChanges: vi.fn(), ReadDiff: vi.fn() },
  RunResultService: { ReadRunDiff: vi.fn() },
}))

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

function conversation(id: string, root: string): ConversationDTO {
  return {
    id, title: id, effectiveWorkspace: root, workspacePath: root,
    workspaceMode: 'bound', workspaceError: '',
  } as ConversationDTO
}

function changes(version: string): GitChangesDTO {
  return { available: true, root: '/repo', version, changes: [], message: '' }
}

async function settle() {
  await new Promise((resolve) => setTimeout(resolve, 0))
  await nextTick()
}

describe('git diff store scoped loading', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('同时展开两份文件并隔离历史与实时差异，关闭后忽略迟到响应', async () => {
    const old = deferred<GitDiffDTO>()
    const history = useDiffPage('c', { path: 'file', category: 'snapshot', status: 'M' }, 'run-1')
    const live = useDiffPage('c', { path: 'file', category: 'unstaged', status: 'M' })
    vi.mocked(RunResultService.ReadRunDiff).mockReturnValueOnce(old.promise as ReturnType<typeof RunResultService.ReadRunDiff>)
    vi.mocked(FileService.ReadDiff).mockResolvedValueOnce({ content: 'new' } as GitDiffDTO)
    const first = history.readPage()
    await live.readPage()
    expect(RunResultService.ReadRunDiff).toHaveBeenCalledWith('c', 'run-1', 'file', 1, 500)
    expect(FileService.ReadDiff).toHaveBeenCalledWith('c', 'unstaged', 'file', 1, 500)
    history.reset()
    old.resolve({ content: 'old' } as GitDiffDTO)
    await first
    expect(history.diff.value).toBeNull()
    expect(live.diff.value?.content).toBe('new')
  })

  it('分页保留空行并拒绝拼接另一版本', async () => {
    const page = useDiffPage('c', { path: 'a', category: 'unstaged', status: 'M' })
    const initial = { content: 'a\n', version: '1', truncated: true, nextOffset: 3 } as GitDiffDTO
    vi.mocked(FileService.ReadDiff).mockResolvedValueOnce(initial)
      .mockResolvedValueOnce({ ...initial, content: 'b', nextOffset: 4 })
      .mockResolvedValueOnce({ ...initial, version: '2', content: 'unrelated' })
    await page.readPage()
    await page.readPage(true)
    expect(page.diff.value?.content).toBe('a\n\nb')
    await page.readPage(true)
    expect(page.error.value).toContain('变化')
    expect(page.diff.value?.content).not.toContain('unrelated')
  })

  it('invalidates on conversation and root changes and reads Git only on demand', async () => {
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/a'), conversation('c2', '/b')]
    conversations.activeId = 'c1'
    vi.mocked(FileService.GitChanges)
      .mockResolvedValueOnce(changes('v1') as Awaited<ReturnType<typeof FileService.GitChanges>>)
      .mockResolvedValueOnce(changes('v2') as Awaited<ReturnType<typeof FileService.GitChanges>>)
      .mockResolvedValueOnce(changes('v3') as Awaited<ReturnType<typeof FileService.GitChanges>>)
    const store = useGitDiffStore()
    await settle()
    expect(FileService.GitChanges).not.toHaveBeenCalled()
    await store.load()
    expect(FileService.GitChanges).toHaveBeenCalledWith('c1')
    expect(store.snapshot?.version).toBe('v1')

    conversations.activeId = 'c2'
    await settle()
    expect(store.snapshot).toBeNull()
    await store.load()
    expect(FileService.GitChanges).toHaveBeenCalledWith('c2')
    expect(store.snapshot?.version).toBe('v2')

    conversations.conversations = [conversation('c1', '/a'), conversation('c2', '/new-root')]
    await settle()
    expect(store.snapshot).toBeNull()
    await store.load()
    expect(FileService.GitChanges).toHaveBeenCalledTimes(3)
    expect(store.snapshot?.version).toBe('v3')
  })

  it('rejects a stale response after switching conversations', async () => {
    const first = deferred<GitChangesDTO>()
    const second = deferred<GitChangesDTO>()
    vi.mocked(FileService.GitChanges)
      .mockReturnValueOnce(first.promise as ReturnType<typeof FileService.GitChanges>)
      .mockReturnValueOnce(second.promise as ReturnType<typeof FileService.GitChanges>)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/a'), conversation('c2', '/b')]
    conversations.activeId = 'c1'
    const store = useGitDiffStore()
    const oldRequest = store.load()
    conversations.activeId = 'c2'
    const currentRequest = store.load()
    second.resolve(changes('new'))
    await currentRequest
    first.resolve(changes('old'))
    await oldRequest
    expect(store.snapshot?.version).toBe('new')
  })
})
