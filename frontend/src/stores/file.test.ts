import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { FileService, type ConversationDTO, type FileContentDTO, type FileEntryDTO } from '@/api'
import { useConversationStore } from './conversation'
import { useFileStore } from './file'

vi.mock('@/api', () => ({
  FileService: { ListDirectory: vi.fn(), ReadFile: vi.fn() },
}))

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

function conversation(id: string, root: string, error = ''): ConversationDTO {
  return {
    id, title: id, effectiveWorkspace: error ? '' : root, workspacePath: root,
    workspaceMode: 'bound', workspaceError: error,
  } as ConversationDTO
}

function entry(path: string): FileEntryDTO {
  return { name: path, path, isDir: false, size: 1, modifiedAt: '2026-01-01T00:00:00Z' }
}

describe('file store workspace scope', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('clears data and rejects an old response when the workspace becomes invalid', async () => {
    const pending = deferred<FileEntryDTO[]>()
    vi.mocked(FileService.ListDirectory).mockReturnValue(pending.promise as ReturnType<typeof FileService.ListDirectory>)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/root-a')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    const loading = files.loadDirectory()
    conversations.conversations = [conversation('c1', '/root-a', '工作目录不可访问')]
    await nextTick()
    expect(files.directories['']).toBeUndefined()
    pending.resolve([entry('old.txt')])
    await loading
    expect(files.directories['']).toBeUndefined()
  })

  it('rejects an old file response after the root changes', async () => {
    const pending = deferred<FileContentDTO>()
    vi.mocked(FileService.ReadFile).mockReturnValue(pending.promise as ReturnType<typeof FileService.ReadFile>)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/root-a')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    const loading = files.openFile('old.txt')
    conversations.conversations = [conversation('c1', '/root-b')]
    await nextTick()
    expect(files.currentFile).toBeNull()
    pending.resolve({ path: 'old.txt', content: 'old', truncated: false, totalSize: 3 })
    await loading
    expect(files.currentFile).toBeNull()
  })

  it('allows a new read after moving from unbound to bound', async () => {
    vi.mocked(FileService.ReadFile).mockResolvedValue({ path: 'new.txt', content: 'new', truncated: false, totalSize: 3 } as FileContentDTO)
    const conversations = useConversationStore()
    conversations.conversations = [{ ...conversation('c1', ''), workspaceMode: 'unbound' }]
    conversations.activeId = 'c1'
    const files = useFileStore()
    conversations.conversations = [conversation('c1', '/bound')]
    await nextTick()
    await files.openFile('new.txt')
    expect(files.currentFile?.content).toBe('new')
  })
})
