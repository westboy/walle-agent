import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { RunResultService, type RunFileDTO } from '@/api'
import { useMessageOutputsStore } from './messageOutputs'
import { useWorkspaceStore } from './workspace'

vi.mock('@/api', () => ({
  RunResultService: { UndoRunFiles: vi.fn(), GetRunOutputs: vi.fn() },
}))

function file(relativePath: string, undoState = 'available'): RunFileDTO {
  return { relativePath, source: 'file_write', workspacePath: '/project', outsideWorkspace: false,
    createdAt: '', diffState: 'modified', undoState }
}

function setup() {
  const store = useMessageOutputsStore()
  store.entries['c:m'] = {
    conversationId: 'c', messageId: 'm', runId: 'r', loaded: true, loading: false, error: '', artifacts: [],
    files: [file('original'), { ...file('new'), diffState: 'added' }, file('old', 'expired'),
      file('already', 'undone'), file('legacy', ''), { ...file('outside'), outsideWorkspace: true }],
  }
  return { store, entry: store.entries['c:m'] }
}

describe('文件撤销', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    setActivePinia(createPinia())
  })

  it('附加根下不接受主根文件撤销', () => {
    const { store, entry } = setup()
    useWorkspaceStore().setSelectedRoot('additional')
    store.requestUndo(entry)
    expect(store.undoRequest).toBeNull()
  })

  it('确认前不改文件，整轮只提交清单中可撤销的路径，成功后读回持久状态', async () => {
    const { store, entry } = setup()
    store.requestUndo(entry)
    expect(store.undoRequest?.files.map(f => f.relativePath)).toEqual(['original', 'new'])
    expect(RunResultService.UndoRunFiles).not.toHaveBeenCalled()
    vi.mocked(RunResultService.GetRunOutputs).mockResolvedValue({ files: [file('original', 'undone'), file('new', 'undone')], artifacts: [] })
    await Promise.all([store.confirmUndo(), store.confirmUndo()])
    expect(RunResultService.UndoRunFiles).toHaveBeenCalledExactlyOnceWith('c', 'r', ['original', 'new'])
    expect(store.entries['c:m'].files.every(f => f.undoState === 'undone')).toBe(true)
    expect(store.undoRequest).toBeNull()
  })

  it('单文件发生冲突时保留原始状态，取消后不再提交', async () => {
    const { store, entry } = setup()
    store.requestUndo(entry, 'original')
    vi.mocked(RunResultService.UndoRunFiles).mockResolvedValue({ code: 'conflict', message: '文件已更改' })
    vi.mocked(RunResultService.GetRunOutputs).mockResolvedValue({ files: [file('original', 'conflict')], artifacts: [] })
    await expect(store.confirmUndo()).resolves.toEqual({ code: 'conflict', message: '文件已更改' })
    expect(store.undoing).toBe(false)
    expect(store.entries['c:m'].files[0].undoState).toBe('conflict')
    store.undoRequest = null
    await store.confirmUndo()
    expect(RunResultService.UndoRunFiles).toHaveBeenCalledExactlyOnceWith('c', 'r', ['original'])
  })

  it('混合修改后禁止悄悄跳过冲突文件做整轮撤销，保留其他文件的单独操作', () => {
    const { store, entry } = setup()
    entry.files[0].undoState = 'conflict'
    store.requestUndo(entry)
    expect(store.undoRequest).toBeNull()
    store.requestUndo(entry, 'original')
    expect(store.undoRequest).toBeNull()
    store.requestUndo(entry, 'new')
    expect(store.undoRequest?.files.map(f => f.relativePath)).toEqual(['new'])
  })

  it('拒绝失效的清单和已过期的文件', async () => {
    const { store, entry } = setup()
    store.requestUndo(entry, 'old')
    expect(store.undoRequest).toBeNull()
    store.requestUndo(entry, 'new')
    store.entries['c:m'] = { ...entry, runId: 'r2' }
    await expect(store.confirmUndo()).rejects.toThrow('清单已更新')
    expect(RunResultService.UndoRunFiles).not.toHaveBeenCalled()
  })
})
