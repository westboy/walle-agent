import { describe, expect, it, vi } from 'vitest'
import { FileService } from '@/api'
import {
  directoryMenuIcon,
  directoryMenuOptions,
  executeDirectoryMenuAction,
  isDirectoryMenuAction,
  type DirectoryMenuAction,
} from './directoryMenu'

vi.mock('@/api', () => ({
  FileService: {
    OpenWorkspaceTarget: vi.fn().mockResolvedValue(undefined),
    OpenWorkspaceInCodeEditor: vi.fn().mockResolvedValue(undefined),
  },
}))

describe('directory menu', () => {
  it('shows the recommended editor first and keeps other detected editors with their app icons', () => {
    const options = directoryMenuOptions('windows', true, {
      editor: 'notepad',
      terminal: 'Windows Terminal',
      codeEditor: { id: 'goland', label: 'GoLand', icon: 'data:image/png;base64,AAAA', language: 'Go' },
      codeEditors: [
        { id: 'goland', label: 'GoLand', icon: 'data:image/png;base64,AAAA', language: 'Go' },
        { id: 'zed', label: 'Zed', icon: 'data:image/png;base64,BBBB' },
      ],
    })
    expect(options.map((option) => option.key)).toEqual([
      'code_editor:goland', 'code_editor:zed', 'explorer', 'terminal', 'git_bash', 'divider', 'copy_path',
    ])
    const editor = options.find((option) => option.key === 'code_editor:goland')
    expect(editor?.label).toBe('GoLand')
    expect(editor?.iconImage).toBe('data:image/png;base64,AAAA')
    expect(editor?.props).toEqual({ title: '按 Go 项目推荐' })
    expect(options.find((option) => option.key === 'code_editor:zed')?.label).toBe('Zed')
    expect(options.find((option) => option.key === 'code_editor:zed')?.iconImage).toBe('data:image/png;base64,BBBB')
    expect(options.some((option) => option.key === 'editor')).toBe(false)
  })

  it('merges the recommendation with the detected list and removes duplicate or invalid entries', () => {
    const options = directoryMenuOptions('windows', true, {
      editor: 'notepad',
      terminal: '',
      codeEditor: { id: 'goland', label: 'GoLand', icon: 'data:image/png;base64,AAAA', language: 'Go' },
      codeEditors: [
        { id: 'zed', label: 'Zed' },
        { id: 'goland', label: 'GoLand' },
        { id: ' ', label: '无效编辑器' },
        { id: 'cursor', label: '' },
      ],
    })
    expect(options.filter((option) => String(option.key).startsWith('code_editor:')).map((option) => option.key))
      .toEqual(['code_editor:goland', 'code_editor:zed'])
  })

  it('falls back to the default text editor when no code editor is recommended', () => {
    const options = directoryMenuOptions('windows', true, { editor: 'notepad', terminal: 'Windows Terminal', codeEditor: null })
    expect(options.map((option) => option.key)).toEqual(['editor', 'explorer', 'terminal', 'git_bash', 'divider', 'copy_path'])
    expect(options.find((option) => option.key === 'editor')?.label).toBe('notepad')
  })

  it('ignores code editor entries without id or label', () => {
    const options = directoryMenuOptions('windows', true, {
      editor: 'notepad',
      terminal: 'Windows Terminal',
      codeEditor: { id: ' ', label: 'GoLand' },
    })
    expect(options.map((option) => option.key)).toEqual(['editor', 'explorer', 'terminal', 'git_bash', 'divider', 'copy_path'])
  })

  it('omits the language tooltip for a general recommendation without app icon', () => {
    const options = directoryMenuOptions('windows', true, {
      editor: 'notepad',
      terminal: '',
      codeEditor: { id: 'zed', label: 'Zed' },
    })
    const editor = options.find((option) => option.key === 'code_editor:zed')
    expect(editor?.props).toEqual({ title: '按本机已安装的代码编辑器推荐' })
    expect(editor?.iconImage).toBeUndefined()
  })

  it('prefers the app icon image over the built-in icon', () => {
    expect(directoryMenuIcon({ key: 'code_editor:goland', icon: 'file-code', iconImage: 'data:image/png;base64,AAAA' }))
      .toEqual({ name: 'file-code', image: 'data:image/png;base64,AAAA' })
    expect(directoryMenuIcon({ key: 'copy_path', icon: 'copy' })).toEqual({ name: 'copy' })
    expect(directoryMenuIcon({ key: 'copy_path' })).toEqual({ name: 'dots' })
  })

  it('hides editor and terminal entries when the system has no registered app', () => {
    const options = directoryMenuOptions('windows', true, { editor: '', terminal: '' })
    expect(options.map((option) => option.key)).toEqual(['explorer', 'git_bash', 'divider', 'copy_path'])
  })

  it('uses native labels and omits Git Bash outside Windows', () => {
    expect(directoryMenuOptions('mac', true, { editor: 'TextEdit', terminal: 'Terminal' }).map((option) => option.key)).not.toContain('git_bash')
    expect(directoryMenuOptions('mac', true, { editor: 'TextEdit', terminal: 'Terminal' }).find((option) => option.key === 'explorer')?.label).toBe('Finder')
    expect(directoryMenuOptions('linux', true, { editor: 'Text Editor', terminal: 'xterm' }).map((option) => option.key)).not.toContain('git_bash')
    expect(directoryMenuOptions('linux', true, { editor: 'Text Editor', terminal: 'xterm' }).find((option) => option.key === 'terminal')?.label).toBe('xterm')
  })

  it('disables every action when the conversation has no workspace', () => {
    const options = directoryMenuOptions('windows', false, {
      editor: 'Visual Studio Code',
      terminal: 'Windows Terminal',
      codeEditor: { id: 'goland', label: 'GoLand', icon: 'data:image/png;base64,AAAA', language: 'Go' },
    })
    expect(options.filter((option) => option.type !== 'divider').every((option) => option.disabled)).toBe(true)
  })

  it('recognizes code editor action keys and rejects empty ids', () => {
    expect(isDirectoryMenuAction('code_editor:goland')).toBe(true)
    expect(isDirectoryMenuAction('code_editor:')).toBe(false)
    expect(isDirectoryMenuAction('editor')).toBe(true)
  })

  it('opens external tools through the workspace-scoped service', async () => {
    await executeDirectoryMenuAction('editor', 'conversation-1', 'F:/workspace', {
      openTarget: FileService.OpenWorkspaceTarget,
      openCodeEditor: FileService.OpenWorkspaceInCodeEditor,
      writeClipboard: vi.fn(),
    })
    expect(FileService.OpenWorkspaceTarget).toHaveBeenCalledWith('conversation-1', 'editor')
  })

  it('opens the recommended code editor through the workspace-scoped service', async () => {
    vi.mocked(FileService.OpenWorkspaceTarget).mockClear()
    await executeDirectoryMenuAction('code_editor:goland', 'conversation-1', 'F:/workspace', {
      openTarget: FileService.OpenWorkspaceTarget,
      openCodeEditor: FileService.OpenWorkspaceInCodeEditor,
      writeClipboard: vi.fn(),
    })
    expect(FileService.OpenWorkspaceInCodeEditor).toHaveBeenCalledWith('conversation-1', 'goland')
    expect(FileService.OpenWorkspaceTarget).not.toHaveBeenCalled()
  })

  it('copies the exact workspace path without opening an external tool', async () => {
    const writeClipboard = vi.fn().mockResolvedValue(undefined)
    await executeDirectoryMenuAction('copy_path', 'conversation-1', 'F:/workspace', {
      openTarget: FileService.OpenWorkspaceTarget,
      openCodeEditor: FileService.OpenWorkspaceInCodeEditor,
      writeClipboard,
    })
    expect(writeClipboard).toHaveBeenCalledWith('F:/workspace')
    expect(FileService.OpenWorkspaceTarget).not.toHaveBeenCalled()
  })

  it('rejects actions before calling dependencies when no workspace is bound', async () => {
    const openTarget = vi.fn()
    const openCodeEditor = vi.fn()
    const writeClipboard = vi.fn()
    await expect(executeDirectoryMenuAction('terminal' as DirectoryMenuAction, '', '', {
      openTarget,
      openCodeEditor,
      writeClipboard,
    })).rejects.toThrow('未绑定工作目录')
    expect(openTarget).not.toHaveBeenCalled()
    expect(openCodeEditor).not.toHaveBeenCalled()
    expect(writeClipboard).not.toHaveBeenCalled()
  })
})
