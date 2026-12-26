import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { RunResultService, type RunFileDTO, type StreamEvent } from '@/api'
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
    running: false, liveFiles: {}, unrecorded: {}, lastFileEventSeq: 0,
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

describe('实时文件变更', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    setActivePinia(createPinia())
    vi.useFakeTimers()
    vi.stubGlobal('window', { setTimeout, clearTimeout })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  function event(seq: number, payload: Record<string, unknown>): StreamEvent {
    return { type: 'run_file_changed', conversationId: 'c', messageId: 'm', runId: 'r', seq, payload, timestamp: seq }
  }

  it('按消息序号去重，同一路径更新累计摘要并保留首次展示位置', async () => {
    const store = useMessageOutputsStore()
    vi.mocked(RunResultService.GetRunOutputs).mockResolvedValue({ files: [], artifacts: [] })
    store.applyLiveChange(event(2, {
      path: 'a.ts', source: 'file_write', state: 'modified', added: 1, removed: 1, recorded: true, batchId: 'batch-1', callId: 'call-1',
    }))
    store.applyLiveChange(event(1, {
      path: 'old.ts', source: 'file_write', state: 'added', added: 9, removed: 0, recorded: true,
    }))
    store.applyLiveChange(event(3, {
      path: 'a.ts', source: 'file_write', state: 'modified', added: 2, removed: 1, recorded: true, batchId: 'batch-2', callId: 'call-2',
    }))
    const entry = store.entries['c:m']
    expect(Object.keys(entry.liveFiles)).toEqual(['file_write:a.ts'])
    expect(entry.liveFiles['file_write:a.ts']).toMatchObject({
      added: 2, removed: 1, batchId: 'batch-1', callId: 'call-1', seq: 3,
      callRefs: [
        { batchId: 'batch-1', callId: 'call-1' },
        { batchId: 'batch-2', callId: 'call-2' },
      ],
    })
    expect(entry.lastFileEventSeq).toBe(3)
    expect(RunResultService.GetRunOutputs).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(200)
    expect(RunResultService.GetRunOutputs).toHaveBeenCalledOnce()
  })

  it('防抖连续写入，终态以持久清单覆盖实时缓存', async () => {
    const store = useMessageOutputsStore()
    vi.mocked(RunResultService.GetRunOutputs).mockResolvedValue({
      files: [{ ...file('a.ts'), diffState: 'added', added: 3, removed: 0 }], artifacts: [],
    })
    store.applyLiveChange(event(1, { path: 'a.ts', source: 'file_write', state: 'added', added: 1, removed: 0, recorded: true }))
    store.applyLiveChange(event(2, { path: 'a.ts', source: 'file_write', state: 'added', added: 2, removed: 0, recorded: true }))
    store.applyLiveChange(event(3, { path: 'a.ts', source: 'file_write', state: 'added', added: 3, removed: 0, recorded: true }))
    await vi.advanceTimersByTimeAsync(200)
    expect(RunResultService.GetRunOutputs).toHaveBeenCalledOnce()
    await store.reconcile('c', 'r', 'm')
    expect(store.entries['c:m'].running).toBe(false)
    expect(store.entries['c:m'].liveFiles['file_write:a.ts']).toMatchObject({ added: 3, removed: 0, recorded: true })
  })

  it('终态对账遇到在途刷新时不会被旧运行状态覆盖', async () => {
    const store = useMessageOutputsStore()
    let resolveFirst!: (value: { files: RunFileDTO[]; artifacts: [] }) => void
    const first = new Promise<{ files: RunFileDTO[]; artifacts: [] }>(resolve => { resolveFirst = resolve })
    vi.mocked(RunResultService.GetRunOutputs)
      .mockReturnValueOnce(first as unknown as ReturnType<typeof RunResultService.GetRunOutputs>)
      .mockResolvedValueOnce({ files: [file('a.ts')], artifacts: [] })
    const initial = store.load('c', 'r', 'm', false, true)
    await Promise.resolve()
    await store.reconcile('c', 'r', 'm')
    resolveFirst({ files: [], artifacts: [] })
    await initial
    await vi.advanceTimersByTimeAsync(0)
    expect(store.entries['c:m'].running).toBe(false)
    expect(store.entries['c:m'].files.map(item => item.relativePath)).toEqual(['a.ts'])
  })

  it('未登记文件只保留会话警告，不伪造为持久文件记录', async () => {
    const store = useMessageOutputsStore()
    vi.mocked(RunResultService.GetRunOutputs).mockResolvedValue({ files: [], artifacts: [] })
    store.applyLiveChange(event(1, { path: 'a.ts', source: 'file_write', state: 'unrecorded', added: 0, removed: 0, recorded: false }))
    expect(store.entries['c:m'].files).toEqual([])
    expect(store.entries['c:m'].unrecorded['file_write:a.ts'].recorded).toBe(false)
    await store.reconcile('c', 'r', 'm')
    expect(store.entries['c:m'].files).toEqual([])
    expect(store.entries['c:m'].unrecorded['file_write:a.ts'].relativePath).toBe('a.ts')
  })
})
