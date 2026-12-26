import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { FileService, ProjectService, type ConversationDTO, type FileAssetDTO, type FileContentDTO, type FileEntryDTO, type FileListResultDTO, type FileSearchResultDTO, type WorkspaceRootDTO } from '@/api'
import { useConversationStore } from './conversation'
import { useFileStore } from './file'
import { useWorkspaceStore } from './workspace'

vi.mock('@/api', () => ({
  FileService: {
    ListDirectory: vi.fn(), ReadFile: vi.fn(), SearchFiles: vi.fn(),
    ReadFileAsset: vi.fn(), ReadFileAssetAtRoot: vi.fn(),
    ListDirectoryAtRoot: vi.fn(), ReadFileAtRoot: vi.fn(), SearchFilesAtRoot: vi.fn(),
  },
  ProjectService: { ListWorkspaceRoots: vi.fn(), AddWorkspaceRoot: vi.fn(), RevokeWorkspaceRoot: vi.fn() },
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
  return { name: path, path, isDir: false, isSymlink: false, size: 1, modifiedAt: '2026-01-01T00:00:00Z' }
}

function root(id: string): WorkspaceRootDTO {
  return { id, kind: id === 'primary' ? 'primary' : 'additional', displayName: id, path: `/${id}`, source: 'manual', status: 'active' }
}

describe('file store workspace scope', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    vi.mocked(ProjectService.ListWorkspaceRoots).mockResolvedValue([root('primary')])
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

  it('小体积代码文件自动续页至完整，不再要求手动加载更多', async () => {
    const firstPage = Array.from({ length: 500 }, (_, index) => `line ${index + 1}`).join('\n')
    vi.mocked(FileService.ReadFile)
      .mockResolvedValueOnce({ path: 'src/main.ts', content: firstPage, truncated: true, totalSize: 39 * 1024 } as FileContentDTO)
      .mockResolvedValueOnce({ path: 'src/main.ts', content: 'line 501', truncated: false, totalSize: 39 * 1024 } as FileContentDTO)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    await files.openFile('src/main.ts')

    expect(FileService.ReadFile).toHaveBeenNthCalledWith(1, 'c1', 'src/main.ts', 1, 500)
    expect(FileService.ReadFile).toHaveBeenNthCalledWith(2, 'c1', 'src/main.ts', 501, 2000)
    expect(files.currentFile?.content).toBe(`${firstPage}\nline 501`)
    expect(files.currentFile?.truncated).toBe(false)
    expect(files.loadingMore).toBe(false)
  })

  it('大体积代码文件保留手动分页，Markdown 小文件也不自动读完', async () => {
    vi.mocked(FileService.ReadFile)
      .mockResolvedValueOnce({ path: 'src/large.go', content: 'package main', truncated: true, totalSize: 256 * 1024 + 1 } as FileContentDTO)
      .mockResolvedValueOnce({ path: 'docs/guide.md', content: '# 标题', truncated: true, totalSize: 1024 } as FileContentDTO)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    await files.openFile('src/large.go')
    expect(files.currentFile?.truncated).toBe(true)
    await files.openFile('docs/guide.md')
    expect(files.currentFile?.truncated).toBe(true)
    expect(FileService.ReadFile).toHaveBeenCalledTimes(2)
  })

  it('自动续页期间切换文件时拒绝旧回包，且不会清除新文件的加载状态', async () => {
    const pending = deferred<FileContentDTO>()
    vi.mocked(FileService.ReadFile)
      .mockResolvedValueOnce({ path: 'src/old.ts', content: 'old first', truncated: true, totalSize: 1024 } as FileContentDTO)
      .mockReturnValueOnce(pending.promise as ReturnType<typeof FileService.ReadFile>)
      .mockResolvedValueOnce({ path: 'src/new.ts', content: 'new', truncated: false, totalSize: 3 } as FileContentDTO)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    const openingOld = files.openFile('src/old.ts')
    await vi.waitFor(() => expect(FileService.ReadFile).toHaveBeenCalledTimes(2))
    await files.openFile('src/new.ts')
    pending.resolve({ path: 'src/old.ts', content: 'old second', truncated: false, totalSize: 1024 })
    await openingOld

    expect(files.currentFile?.path).toBe('src/new.ts')
    expect(files.currentFile?.content).toBe('new')
    expect(files.loadingMore).toBe(false)
  })

  it('将回复中的裸文件名定位到工作区内唯一文件并打开完整路径', async () => {
    const nested = 'internal/agent/goal_criteria.go'
    vi.mocked(FileService.SearchFiles).mockResolvedValueOnce({
      entries: [{ ...entry(nested), name: 'goal_criteria.go' }], truncated: false, stopReason: '',
    })
    vi.mocked(FileService.ReadFile).mockResolvedValueOnce({ path: nested, content: 'package agent', truncated: false, totalSize: 12 } as FileContentDTO)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    await files.openFileReference('goal_criteria.go:186')

    expect(FileService.SearchFiles).toHaveBeenCalledWith('c1', 'goal_criteria.go')
    expect(FileService.ReadFile).toHaveBeenCalledWith('c1', nested, 1, 500)
    expect(files.currentFile?.path).toBe(nested)
  })

  it('按完整相对路径定位文件后打开', async () => {
    vi.mocked(FileService.SearchFiles).mockResolvedValueOnce({
      entries: [entry('docs/guide.md')], truncated: false, stopReason: '',
    })
    vi.mocked(FileService.ReadFile).mockResolvedValueOnce({ path: 'docs/guide.md', content: '# Guide', truncated: false, totalSize: 8 } as FileContentDTO)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    await files.openFileReference('docs/guide.md:10')

    expect(FileService.ReadFile).toHaveBeenCalledWith('c1', 'docs/guide.md', 1, 500)
    expect(files.currentFile?.path).toBe('docs/guide.md')
  })

  it.each(['modernc.org/sqlite', 'github.com/wailsapp/wails/v3', 'docs/missing.md'])(
    '未定位到文件时不把代码引用 %s 回退为本地路径',
    async (reference) => {
      vi.mocked(FileService.SearchFiles).mockResolvedValueOnce({ entries: [], truncated: false, stopReason: '' })
      const conversations = useConversationStore()
      conversations.conversations = [conversation('c1', '/repo')]
      conversations.activeId = 'c1'
      const files = useFileStore()
      const openTab = vi.spyOn(useWorkspaceStore(), 'openFile')

      await files.openFileReference(reference)

      expect(openTab).not.toHaveBeenCalled()
      expect(files.requestedPath).toBe('')
      expect(files.currentFile).toBeNull()
      expect(files.directoryError).toBeNull()
      expect(files.fileError).toBeNull()
      expect(FileService.ListDirectory).not.toHaveBeenCalled()
      expect(FileService.ReadFile).not.toHaveBeenCalled()
    },
  )

  it('文件引用有多个匹配时拒绝猜测，不读取任意文件', async () => {
    vi.mocked(FileService.SearchFiles).mockResolvedValueOnce({
      entries: [entry('cmd/main.go'), entry('internal/main.go')], truncated: false, stopReason: '',
    })
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    await expect(files.openFileReference('main.go')).rejects.toThrow('找到多个匹配')
    expect(FileService.ReadFile).not.toHaveBeenCalled()
  })

  it('根目录同名文件优先于嵌套文件，并支持带行号的路径引用', async () => {
    vi.mocked(FileService.SearchFiles).mockResolvedValueOnce({
      entries: [entry('internal/main.go'), entry('main.go')], truncated: false, stopReason: '',
    })
    vi.mocked(FileService.ReadFile).mockResolvedValueOnce({ path: 'main.go', content: 'package main', truncated: false, totalSize: 12 } as FileContentDTO)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    await files.openFileReference('main.go:10:2')

    expect(FileService.ReadFile).toHaveBeenCalledWith('c1', 'main.go', 1, 500)
  })

  it('工作区切换后忽略文件引用搜索的迟到结果', async () => {
    const pending = deferred<FileSearchResultDTO>()
    vi.mocked(FileService.SearchFiles).mockReturnValueOnce(pending.promise as ReturnType<typeof FileService.SearchFiles>)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    const opening = files.openFileReference('goal_criteria.go')
    conversations.conversations = [conversation('c1', '/other')]
    await nextTick()
    pending.resolve({ entries: [entry('internal/agent/goal_criteria.go')], truncated: false, stopReason: '' })
    await opening

    expect(FileService.ReadFile).not.toHaveBeenCalled()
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

  it('uses AtRoot only after explicit additional-root selection', async () => {
    vi.mocked(ProjectService.ListWorkspaceRoots).mockResolvedValue([root('primary'), root('additional')])
    vi.mocked(FileService.ListDirectoryAtRoot).mockResolvedValue({ entries: [entry('a.txt')], truncated: false, stopReason: '' })
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    await files.loadRoots()
    expect(FileService.ListDirectoryAtRoot).not.toHaveBeenCalled()
    await files.selectRoot('additional')
    expect(FileService.ListDirectoryAtRoot).toHaveBeenCalledWith('c1', 'additional', '')
    expect(FileService.ListDirectory).not.toHaveBeenCalled()
    expect(files.roots.map(item => item.id)).toEqual(['primary', 'additional'])
    expect(files.currentRoot?.id).toBe('additional')
  })

  it('primary workspace actions synchronize the file store root', async () => {
    vi.mocked(ProjectService.ListWorkspaceRoots).mockResolvedValue([root('primary'), root('additional')])
    vi.mocked(FileService.ReadFile).mockResolvedValue({ path: 'main.go', content: 'primary', truncated: false, totalSize: 7 } as FileContentDTO)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    await files.loadRoots()
    await files.selectRoot('additional')
    useWorkspaceStore().openPrimaryFile('main.go')
    await nextTick()
    expect(files.activeRootId).toBe('primary')
    await files.openFile('main.go')
    expect(FileService.ReadFile).toHaveBeenCalledWith('c1', 'main.go', 1, 500)
  })

  it('rejects a primary-root response after switching to an additional root', async () => {
    vi.mocked(ProjectService.ListWorkspaceRoots).mockResolvedValue([root('primary'), root('additional')])
    const pending = deferred<FileContentDTO>()
    vi.mocked(FileService.ReadFile).mockReturnValue(pending.promise as ReturnType<typeof FileService.ReadFile>)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    await files.loadRoots()
    const loading = files.openFile('old.txt')
    await files.selectRoot('additional')
    pending.resolve({ path: 'old.txt', content: 'old', truncated: false, totalSize: 3 })
    await loading
    expect(files.currentFile).toBeNull()
  })

  it('rejects a stale link-confirmation scope', async () => {
    vi.mocked(ProjectService.ListWorkspaceRoots).mockResolvedValue([root('primary'), root('additional')])
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    await files.loadRoots()
    const scope = { conversationId: 'c1', rootId: 'primary', scopeKey: files.scopeKey, absolutePath: '/shared/_hlc' }
    await files.selectRoot('additional')
    await expect(files.addRoot('/shared/_hlc', scope)).rejects.toThrow('目录已切换')
    expect(ProjectService.AddWorkspaceRoot).not.toHaveBeenCalled()
  })

  it('ignores a late root-list response after a newer request', async () => {
    const pending = deferred<WorkspaceRootDTO[]>()
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    await files.loadRoots()
    vi.mocked(ProjectService.ListWorkspaceRoots).mockReset()
    vi.mocked(ProjectService.ListWorkspaceRoots).mockReturnValueOnce(pending.promise as ReturnType<typeof ProjectService.ListWorkspaceRoots>)
    vi.mocked(ProjectService.ListWorkspaceRoots).mockResolvedValueOnce([root('primary'), root('new-root')])
    const loading = files.loadRoots()
    await files.loadRoots()
    pending.resolve([root('primary'), root('old-root')])
    await loading
    expect(files.roots.map(item => item.id)).toEqual(['primary', 'new-root'])
  })

  it('adds an additional root only through the explicit service action', async () => {
    vi.mocked(ProjectService.AddWorkspaceRoot).mockResolvedValue(root('additional'))
    vi.mocked(ProjectService.ListWorkspaceRoots).mockResolvedValue([root('primary'), root('additional')])
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    expect(ProjectService.AddWorkspaceRoot).not.toHaveBeenCalled()
    await files.addRoot('/shared')
    expect(ProjectService.AddWorkspaceRoot).toHaveBeenCalledWith('c1', '/shared')
    expect(files.activeRootId).toBe('additional')
    expect(files.currentRoot?.id).toBe('additional')
  })

  it('reads image assets without sending binary data through the text endpoint', async () => {
    const asset = { path: 'assets/logo.png', rootId: 'primary', contentType: 'image/png', data: 'cG5n', totalSize: 3, width: 1, height: 1 } as FileAssetDTO
    vi.mocked(FileService.ReadFileAsset).mockResolvedValueOnce(asset)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    await files.openFile('assets/logo.png')
    expect(FileService.ReadFileAsset).toHaveBeenCalledWith('c1', 'assets/logo.png')
    expect(FileService.ReadFile).not.toHaveBeenCalled()
    expect(files.currentAsset).toEqual(asset)
    expect(files.currentFile).toBeNull()
  })

  it('uses the selected additional root for SVG assets', async () => {
    vi.mocked(ProjectService.ListWorkspaceRoots).mockResolvedValue([root('primary'), root('additional')])
    const asset = { path: 'vector.svg', rootId: 'additional', contentType: 'image/svg+xml', data: 'c3Zn', totalSize: 3 } as FileAssetDTO
    vi.mocked(FileService.ReadFileAssetAtRoot).mockResolvedValueOnce(asset)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    await files.loadRoots()
    await files.selectRoot('additional')

    await files.openFile('vector.svg')
    expect(FileService.ReadFileAssetAtRoot).toHaveBeenCalledWith('c1', 'additional', 'vector.svg')
    expect(files.currentAsset?.rootId).toBe('additional')
  })

  it('refreshes the current image through the asset endpoint', async () => {
    const first = { path: 'assets/logo.png', contentType: 'image/png', data: 'b25l', totalSize: 3, width: 1, height: 1 } as FileAssetDTO
    const second = { ...first, data: 'dHdv', totalSize: 3 }
    vi.mocked(FileService.ListDirectory).mockResolvedValue({ entries: [], truncated: false, stopReason: '' })
    vi.mocked(FileService.ReadFileAsset).mockResolvedValueOnce(first).mockResolvedValueOnce(second)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/repo')]
    conversations.activeId = 'c1'
    const files = useFileStore()

    await files.openFile('assets/logo.png')
    await files.refresh()
    expect(FileService.ReadFileAsset).toHaveBeenCalledTimes(2)
    expect(FileService.ReadFile).not.toHaveBeenCalled()
    expect(files.currentAsset).toEqual(second)
  })

  it('rejects a stale image response after the workspace root changes', async () => {
    vi.mocked(ProjectService.ListWorkspaceRoots).mockResolvedValue([root('primary'), root('additional')])
    const pending = deferred<FileAssetDTO>()
    vi.mocked(FileService.ReadFileAsset).mockReturnValueOnce(pending.promise as ReturnType<typeof FileService.ReadFileAsset>)
    const conversations = useConversationStore()
    conversations.conversations = [conversation('c1', '/root-a')]
    conversations.activeId = 'c1'
    const files = useFileStore()
    await files.loadRoots()
    const loading = files.openFile('old.png')
    await files.selectRoot('additional')
    pending.resolve({ path: 'old.png', contentType: 'image/png', data: 'cG5n', totalSize: 3 })
    await loading
    expect(files.currentAsset).toBeNull()
  })
})
