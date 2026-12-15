import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { FileService, type ConversationDTO, type FileContentDTO, type FileEntryDTO, type FileListResultDTO } from '@/api'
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

  it('切换文件时不允许先前尚未展开的目录覆盖新预览，回到目录标签清空预览', async () => {
    const pending = deferred<FileListResultDTO>()
    vi.mocked(FileService.ListDirectory).mockReturnValueOnce(pending.promise as ReturnType<typeof FileService.ListDirectory>)
    vi.mocked(FileService.ReadFile).mockResolvedValueOnce({ path: 'README.v2.md', content: '# 新文档', truncated: false, totalSize: 11 } as FileContentDTO)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    const opening = files.revealFile('docs/old.md')
    await files.revealFile('README.v2.md')
    pending.resolve({ entries: [entry('docs/old.md')], truncated: false, stopReason: '' })
    await opening
    expect(files.currentFile?.path).toBe('README.v2.md')
    expect(FileService.ReadFile).toHaveBeenCalledTimes(1)
    await files.revealFile('')
    expect(files.currentFile).toBeNull()
  })

  it('clears data and rejects an old response when the workspace becomes invalid', async () => {
    const pending = deferred<FileListResultDTO>()
    vi.mocked(FileService.ListDirectory).mockReturnValue(pending.promise as ReturnType<typeof FileService.ListDirectory>)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/root-a')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    const loading = files.loadDirectory()
    conversations.conversations = [conversation('c1', '/root-a', '工作目录不可访问')]
    await nextTick()
    expect(files.directories['']).toBeUndefined()
    pending.resolve({ entries: [entry('old.txt')], truncated: false, stopReason: '' })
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

  it('keeps directory truncation metadata with the cached entries', async () => {
    vi.mocked(FileService.ListDirectory).mockResolvedValue({ entries: [entry('a.txt')], truncated: true, stopReason: 'result_limit' })
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    await files.loadDirectory()
    expect(files.directoryListings['']).toMatchObject({ truncated: true, stopReason: 'result_limit' })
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
