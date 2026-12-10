import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { FileService, type ConversationDTO, type GitChangesDTO } from '@/api'
import { useConversationStore } from './conversation'
import { useGitDiffStore } from './gitdiff'

vi.mock('@/api', () => ({
  FileService: { GitChanges: vi.fn(), ReadDiff: vi.fn() },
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

  it('loads on conversation and root changes', async () => {
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/a'), conversation('c2', '/b')]
    conversations.activeId = 'c1'
    vi.mocked(FileService.GitChanges)
      .mockResolvedValueOnce(changes('v1') as Awaited<ReturnType<typeof FileService.GitChanges>>)
      .mockResolvedValueOnce(changes('v2') as Awaited<ReturnType<typeof FileService.GitChanges>>)
      .mockResolvedValueOnce(changes('v3') as Awaited<ReturnType<typeof FileService.GitChanges>>)
    const store = useGitDiffStore()
    await settle()
    expect(FileService.GitChanges).toHaveBeenCalledWith('c1')
    expect(store.snapshot?.version).toBe('v1')

    conversations.activeId = 'c2'
    await settle()
    expect(FileService.GitChanges).toHaveBeenCalledWith('c2')
    expect(store.snapshot?.version).toBe('v2')

    conversations.conversations = [conversation('c1', '/a'), conversation('c2', '/new-root')]
    await settle()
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
    await settle()
    conversations.activeId = 'c2'
    await settle()
    second.resolve(changes('new'))
    await settle()
    first.resolve(changes('old'))
    await settle()
    expect(store.snapshot?.version).toBe('new')
  })
})
