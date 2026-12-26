import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { RunArtifactDTO, RunFileDTO } from '@/api'
import {
  canShowOutputSideAction,
  documentPresentation,
  exportMessageOutputFile,
  fileChangeLabel,
  fileChangeNotice,
  isReviewFile,
  messageOutputItems,
  openMessageOutputFile,
  outputTimeLabel,
  revealMessageOutputFile,
  usesExternalOpen,
  type FileChangeSummary,
  type FileOutputItem,
} from './messageOutputs'

const api = vi.hoisted(() => ({
  open: vi.fn(),
  reveal: vi.fn(),
  save: vi.fn(),
  export: vi.fn(),
}))
vi.mock('@/api', () => ({
  FileService: { OpenWorkspaceFile: api.open, RevealWorkspaceFile: api.reveal, ExportWorkspaceFile: api.export },
  Dialogs: { SaveFile: api.save },
}))

function file(relativePath: string, overrides: Partial<RunFileDTO> = {}): RunFileDTO {
  return {
    workspacePath: '/workspace',
    relativePath,
    outsideWorkspace: false,
    source: 'file_write',
    createdAt: '2026-12-09 07:25:00',
    ...overrides,
  }
}

function artifact(artifactId: string, version: number, overrides: Partial<RunArtifactDTO> = {}): RunArtifactDTO {
  return {
    artifactId,
    version,
    title: '报告',
    type: 'markdown',
    conversationId: 'conversation-1',
    createdAt: `2026-12-09 07:25:0${version}`,
    ...overrides,
  }
}

function outputItem(relativePath: string, overrides: Partial<RunFileDTO> = {}): FileOutputItem {
  const item = messageOutputItems([file(relativePath, overrides)], [])[0]
  if (item?.kind !== 'file') throw new Error('expected file output')
  return item
}

beforeEach(() => {
  vi.clearAllMocks()
  api.open.mockResolvedValue(undefined)
  api.reveal.mockResolvedValue(undefined)
  api.save.mockResolvedValue('')
  api.export.mockResolvedValue(undefined)
})

describe('message output presentation', () => {
  it('maps document types to consistent semantic icons', () => {
    expect(documentPresentation('report.md')).toEqual({ label: 'Markdown', icon: 'file-markdown' })
    expect(documentPresentation('main.go')).toEqual({ label: 'GO', icon: 'file-code' })
    expect(documentPresentation('page.html')).toEqual({ label: 'HTML', icon: 'file-code' })
    expect(documentPresentation('brief.pdf')).toEqual({ label: 'PDF', icon: 'file-pdf' })
    expect(documentPresentation('matrix.xlsx')).toEqual({ label: 'Sheet', icon: 'file-table' })
    expect(documentPresentation('deck.pptx')).toEqual({ label: 'Slides', icon: 'file-presentation' })
    expect(documentPresentation('diagram.svg')).toEqual({ label: 'SVG', icon: 'file-image' })
    expect(documentPresentation('archive.zip')).toEqual({ label: 'Archive', icon: 'package' })
    expect(documentPresentation('unknown')).toEqual({ label: '文件', icon: 'file' })
  })

  it('uses artifact type before a misleading filename extension', () => {
    expect(documentPresentation('report.pdf', 'markdown')).toEqual({ label: 'Markdown', icon: 'file-markdown' })
    expect(documentPresentation('page.html', 'html')).toEqual({ label: 'HTML', icon: 'file-code' })
  })

  it('deduplicates files and keeps the latest artifact version from the run', () => {
    const items = messageOutputItems(
      [file('README.md'), file('README.md')],
      [artifact('artifact-1', 1), artifact('artifact-1', 3), artifact('artifact-2', 2)],
    )
    expect(items).toHaveLength(3)
    expect(items.find((item) => item.kind === 'artifact' && item.artifactId === 'artifact-1')).toMatchObject({ version: 3 })
  })

  it('preserves chronological order and outside-workspace state', () => {
    const items = messageOutputItems(
      [file('/outside/report.pdf', { outsideWorkspace: true, createdAt: '2026-12-09 08:00:00' })],
      [artifact('artifact-1', 1, { createdAt: '2026-12-09 07:00:00' })],
    )
    expect(items.map((item) => item.kind)).toEqual(['artifact', 'file'])
    expect(items[1]).toMatchObject({ outsideWorkspace: true, path: '/outside/report.pdf' })
  })

  it('keeps document_render Markdown and Word deliverables out of text changes', () => {
    const markdown = file('output/report.md', { source: 'document_render' })
    const word = file('output/report.docx', { source: 'document_render' })
    const code = file('src/index.ts', { source: 'file_write' })
    expect(isReviewFile(markdown)).toBe(false)
    expect(isReviewFile(word)).toBe(false)
    expect(isReviewFile(code)).toBe(true)
    const items = messageOutputItems([markdown, word, code], [])
    expect(items.filter(item => item.kind === 'file' && !isReviewFile(item.file)).map(item => item.kind === 'file' ? item.path : ''))
      .toEqual(['output/report.md', 'output/report.docx'])
  })

  it('formats UTC instants in local time without changing unknown values', () => {
    const instant = new Date('2026-12-09T07:25:30Z')
    const pad = (value: number) => String(value).padStart(2, '0')
    const expected = `${instant.getFullYear()}-${pad(instant.getMonth() + 1)}-${pad(instant.getDate())} ${pad(instant.getHours())}:${pad(instant.getMinutes())}`
    expect(outputTimeLabel('2026-12-09T07:25:30Z')).toBe(expected)
    expect(outputTimeLabel('2026-12-09 07:25')).toBe('2026-12-09 07:25')
    expect(outputTimeLabel('')).toBe('')
    expect(outputTimeLabel('unknown')).toBe('unknown')
  })
})

describe('file change summary copy', () => {
  function summary(overrides: Partial<FileChangeSummary>): FileChangeSummary {
    return {
      relativePath: 'src/a.ts', source: 'file_write', diffState: 'modified', added: 1, removed: 0,
      recorded: true, outsideWorkspace: false, ...overrides,
    }
  }

  it('标题已表达的状态不再追加逐字重复的副标题说明', () => {
    expect(fileChangeNotice(summary({ diffState: 'unchanged' }))).toBe('')
    expect(fileChangeNotice(summary({ diffState: 'binary' }))).toBe('')
    expect(fileChangeNotice(summary({ diffState: 'too_large' }))).toBe('')
    expect(fileChangeNotice(summary({ diffState: 'excluded' }))).toBe('')
    expect(fileChangeNotice(summary({ diffState: 'modified' }))).toBe('')
    expect(fileChangeLabel(summary({ diffState: 'unchanged' }))).toBe('内容未变化')
  })

  it('未登记行内只给状态标签，解释交给底部唯一降级汇总', () => {
    const unrecorded = summary({ diffState: 'unrecorded', recorded: false })
    expect(fileChangeLabel(unrecorded)).toContain('变更记录暂不可用')
    expect(fileChangeNotice(unrecorded)).toBe('')
  })

  it('保留未保存差异原因这类标题没有表达的信息', () => {
    expect(fileChangeNotice(summary({ diffState: 'diverged' }))).toContain('无法合并为本轮差异')
    expect(fileChangeNotice(summary({ diffState: '' }))).toBe('本轮未保存该文件的差异快照。')
  })
})

describe('deliverable side action eligibility', () => {
  it.each(['docx', 'xlsx', 'pdf', 'pptx', 'odt', 'ods', 'odp', 'DoCx', 'XlSx', 'PdF'])(
    'uses the system default program for .%s',
    (extension) => {
      expect(usesExternalOpen(file(`output/report.${extension}`))).toBe(true)
    },
  )

  it.each(['md', 'html', 'txt', 'docm', 'xlsm', 'pptm', 'doc', 'xls', 'ppt', 'exe'])(
    'keeps .%s out of the external-open whitelist',
    (extension) => {
      expect(usesExternalOpen(file(`output/report.${extension}`))).toBe(false)
    },
  )

  it('never externally opens or offers side actions for project files', () => {
    expect(usesExternalOpen(file('/outside/report.docx', { outsideWorkspace: true }))).toBe(false)
    expect(canShowOutputSideAction(outputItem('output/report.docx', { outsideWorkspace: true }))).toBe(false)
  })

  it('offers side actions for binary file_write and every document_render deliverable', () => {
    expect(canShowOutputSideAction(outputItem('output/report.docx'))).toBe(true)
    expect(canShowOutputSideAction(outputItem('output/report.md', { source: 'document_render' }))).toBe(true)
    expect(canShowOutputSideAction(outputItem('output/report.md'))).toBe(false)
    const version = messageOutputItems([], [artifact('artifact-1', 1)])[0]
    expect(canShowOutputSideAction(version)).toBe(false)
  })
})

describe('deliverable open and reveal actions', () => {
  it('opens a Word deliverable through the injected service with conversation before path', async () => {
    const openFile = vi.fn().mockResolvedValue(undefined)
    const fallbackOpen = vi.fn()
    const item = outputItem('output/report.docx')
    expect(await openMessageOutputFile(item, { conversationId: 'conversation-1', openFile }, fallbackOpen)).toBeNull()
    expect(openFile).toHaveBeenCalledExactlyOnceWith('conversation-1', 'output/report.docx')
    expect(fallbackOpen).not.toHaveBeenCalled()
  })

  it('uses FileService.OpenWorkspaceFile by default for binary deliverables', async () => {
    expect(await openMessageOutputFile(outputItem('output/report.pdf'), { conversationId: 'conversation-1' }, vi.fn())).toBeNull()
    expect(api.open).toHaveBeenCalledExactlyOnceWith('conversation-1', 'output/report.pdf')
  })

  it.each(['md', 'html', 'txt'])('keeps .%s on the existing right-side preview', async (extension) => {
    const openFile = vi.fn()
    const fallbackOpen = vi.fn()
    expect(await openMessageOutputFile(
      outputItem(`output/report.${extension}`),
      { conversationId: 'conversation-1', openFile },
      fallbackOpen,
    )).toBeNull()
    expect(fallbackOpen).toHaveBeenCalledExactlyOnceWith(`output/report.${extension}`)
    expect(openFile).not.toHaveBeenCalled()
  })

  it('does not call a backend before the conversation is ready', async () => {
    const openFile = vi.fn()
    expect(await openMessageOutputFile(outputItem('output/report.docx'), { conversationId: '', openFile }, vi.fn()))
      .toBe('会话尚未就绪')
    expect(openFile).not.toHaveBeenCalled()
  })

  it('returns fixed Chinese open errors without leaking host paths', async () => {
    const result = await openMessageOutputFile(
      outputItem('output/report.docx'),
      { conversationId: 'conversation-1', openFile: vi.fn().mockRejectedValue(new Error('C:\\secret\\report.docx')) },
      vi.fn(),
    )
    expect(result).toBe('无法打开文件：请确认已安装对应文档程序，或在右侧文件树中定位后手动打开。')
    expect(result).not.toContain('secret')
  })

  it('reveals the exact source in the original conversation', async () => {
    const revealFile = vi.fn().mockResolvedValue(undefined)
    expect(await revealMessageOutputFile(outputItem('output/report.docx'), { conversationId: 'conversation-1', revealFile })).toBeNull()
    expect(revealFile).toHaveBeenCalledExactlyOnceWith('conversation-1', 'output/report.docx')
  })

  it('uses FileService.RevealWorkspaceFile by default', async () => {
    expect(await revealMessageOutputFile(outputItem('output/report.docx'), { conversationId: 'conversation-1' })).toBeNull()
    expect(api.reveal).toHaveBeenCalledExactlyOnceWith('conversation-1', 'output/report.docx')
  })

  it('does not reveal without a conversation and sanitizes reveal failures', async () => {
    const revealFile = vi.fn().mockRejectedValue(new Error('C:\\secret\\missing.docx'))
    expect(await revealMessageOutputFile(outputItem('output/report.docx'), { conversationId: '', revealFile }))
      .toBe('会话尚未就绪')
    expect(revealFile).not.toHaveBeenCalled()
    const result = await revealMessageOutputFile(outputItem('output/report.docx'), { conversationId: 'conversation-1', revealFile })
    expect(result).toBe('打开所在文件夹失败：请确认文件未被移动或删除。')
    expect(result).not.toContain('secret')
  })
})

describe('deliverable export actions', () => {
  it.each([
    ['docx', { DisplayName: 'Word 文档', Pattern: '*.docx' }],
    ['xlsx', { DisplayName: 'Excel 工作簿', Pattern: '*.xlsx' }],
    ['pdf', { DisplayName: 'PDF 文件', Pattern: '*.pdf' }],
  ])('offers the matching native save filter for .%s', async (extension, filter) => {
    const saveFileDialog = vi.fn().mockResolvedValue('')
    expect(await exportMessageOutputFile(outputItem(`output/report.${extension}`), { conversationId: 'conversation-1', saveFileDialog }))
      .toEqual({ exported: false, error: null })
    expect(saveFileDialog).toHaveBeenCalledExactlyOnceWith({
      Title: '导出文件', Filename: `report.${extension}`, Filters: [filter],
    })
  })

  it('does not restrict the save filter for other deliverable formats', async () => {
    const saveFileDialog = vi.fn().mockResolvedValue('')
    await exportMessageOutputFile(outputItem('output/report.md', { source: 'document_render' }), { conversationId: 'conversation-1', saveFileDialog })
    expect(saveFileDialog).toHaveBeenCalledExactlyOnceWith({ Title: '导出文件', Filename: 'report.md', Filters: [] })
  })

  it('returns without exporting when the native dialog is cancelled', async () => {
    const exportFile = vi.fn()
    expect(await exportMessageOutputFile(outputItem('output/report.docx'), {
      conversationId: 'conversation-1', saveFileDialog: vi.fn().mockResolvedValue(''), exportFile,
    })).toEqual({ exported: false, error: null })
    expect(exportFile).not.toHaveBeenCalled()
  })

  it('exports with conversation, source and target in the service parameter order', async () => {
    const exportFile = vi.fn().mockResolvedValue(undefined)
    expect(await exportMessageOutputFile(outputItem('output/report.docx'), {
      conversationId: 'conversation-1',
      saveFileDialog: vi.fn().mockResolvedValue('C:\\exports\\copy.docx'),
      exportFile,
    })).toEqual({ exported: true, error: null })
    expect(exportFile).toHaveBeenCalledExactlyOnceWith('conversation-1', 'output/report.docx', 'C:\\exports\\copy.docx')
  })

  it('uses Dialogs.SaveFile and FileService.ExportWorkspaceFile by default', async () => {
    api.save.mockResolvedValue('C:\\exports\\copy.docx')
    expect(await exportMessageOutputFile(outputItem('output/report.docx'), { conversationId: 'conversation-1' }))
      .toEqual({ exported: true, error: null })
    expect(api.save).toHaveBeenCalledOnce()
    expect(api.export).toHaveBeenCalledExactlyOnceWith('conversation-1', 'output/report.docx', 'C:\\exports\\copy.docx')
  })

  it('keeps the clicked conversation, path and filename while the dialog is pending', async () => {
    let finishDialog!: (target: string) => void
    const saveFileDialog = vi.fn(() => new Promise<string>(resolve => { finishDialog = resolve }))
    const exportFile = vi.fn().mockResolvedValue(undefined)
    const deps = { conversationId: 'conversation-1', saveFileDialog, exportFile }
    const item = outputItem('output/original.docx')
    const pending = exportMessageOutputFile(item, deps)
    deps.conversationId = 'conversation-2'
    item.path = 'output/switched.docx'
    item.title = 'switched.docx'
    finishDialog('C:\\exports\\copy.docx')
    expect(await pending).toEqual({ exported: true, error: null })
    expect(saveFileDialog).toHaveBeenCalledExactlyOnceWith({
      Title: '导出文件', Filename: 'original.docx', Filters: [{ DisplayName: 'Word 文档', Pattern: '*.docx' }],
    })
    expect(exportFile).toHaveBeenCalledExactlyOnceWith('conversation-1', 'output/original.docx', 'C:\\exports\\copy.docx')
  })

  it('does not open the dialog before the conversation is ready', async () => {
    const saveFileDialog = vi.fn()
    expect(await exportMessageOutputFile(outputItem('output/report.docx'), { conversationId: '', saveFileDialog }))
      .toEqual({ exported: false, error: '会话尚未就绪' })
    expect(saveFileDialog).not.toHaveBeenCalled()
  })

  it('sanitizes dialog and export failures with the same fixed Chinese message', async () => {
    const expected = '导出失败：请检查目标目录权限、磁盘空间或文件是否被占用。'
    const dialogFailure = await exportMessageOutputFile(outputItem('output/report.docx'), {
      conversationId: 'conversation-1',
      saveFileDialog: vi.fn().mockRejectedValue(new Error('C:\\secret\\dialog')),
    })
    const exportFailure = await exportMessageOutputFile(outputItem('output/report.docx'), {
      conversationId: 'conversation-1',
      saveFileDialog: vi.fn().mockResolvedValue('C:\\secret\\copy.docx'),
      exportFile: vi.fn().mockRejectedValue(new Error('C:\\secret\\copy.docx')),
    })
    expect(dialogFailure).toEqual({ exported: false, error: expected })
    expect(exportFailure).toEqual({ exported: false, error: expected })
    expect(dialogFailure.error).not.toContain('secret')
    expect(exportFailure.error).not.toContain('secret')
  })
})
