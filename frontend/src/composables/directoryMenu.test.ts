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
  it('下拉只保留通用项目操作，不重复推荐编辑器', () => {
    const apps = {
      editor: 'notepad',
      terminal: 'Windows Terminal',
      codeEditor: { id: 'goland', label: 'GoLand', icon: 'data:image/png;base64,AAAA', language: 'Go' },
      codeEditors: [
        { id: 'goland', label: 'GoLand', icon: 'data:image/png;base64,AAAA', language: 'Go' },
        { id: 'zed', label: 'Zed', icon: 'data:image/png;base64,BBBB' },
      ],
    }
    const options = directoryMenuOptions('windows', true, apps)
    expect(options.map((option) => option.key)).toEqual(['explorer', 'terminal', 'git_bash', 'divider', 'copy_path'])
    expect(options.filter((option) => option.type !== 'divider').map((option) => option.label))
      .toEqual(['File Explorer', 'Windows Terminal', 'Git Bash', '复制路径'])
    expect(options.some((option) => String(option.key).startsWith('code_editor:'))).toBe(false)
    expect(options.some((option) => option.key === 'editor')).toBe(false)
  })

  it('没有推荐编辑器时仍保留通用项目操作，由主按钮回退默认文本编辑器', () => {
    const options = directoryMenuOptions('windows', true, {
      editor: 'notepad',
      terminal: 'Windows Terminal',
      codeEditor: null,
    })
    expect(options.map((option) => option.key)).toEqual(['explorer', 'terminal', 'git_bash', 'divider', 'copy_path'])
  })

  it('系统没有注册终端时省略终端入口', () => {
    const options = directoryMenuOptions('windows', true, { editor: '', terminal: '' })
    expect(options.map((option) => option.key)).toEqual(['explorer', 'git_bash', 'divider', 'copy_path'])
  })

  it('按平台显示文件管理器名称且仅在 Windows 提供 Git Bash', () => {
    const mac = directoryMenuOptions('mac', true, { terminal: 'Terminal' })
    const linux = directoryMenuOptions('linux', true, { terminal: 'xterm' })
    expect(mac.find((option) => option.key === 'explorer')?.label).toBe('Finder')
    expect(linux.find((option) => option.key === 'explorer')?.label).toBe('文件管理器')
    expect(mac.map((option) => option.key)).not.toContain('git_bash')
    expect(linux.map((option) => option.key)).not.toContain('git_bash')
    expect(linux.find((option) => option.key === 'terminal')?.label).toBe('xterm')
  })

  it('通用项目操作优先使用内置图标', () => {
    expect(directoryMenuIcon({ key: 'explorer', icon: 'folder' })).toEqual({ name: 'folder' })
    expect(directoryMenuIcon({ key: 'copy_path', icon: 'copy' })).toEqual({ name: 'copy' })
    expect(directoryMenuIcon({ key: 'copy_path' })).toEqual({ name: 'dots' })
  })

  it('未绑定工作目录时禁用全部通用项目操作', () => {
    const options = directoryMenuOptions('windows', false, {
      editor: 'notepad',
      terminal: 'Windows Terminal',
      codeEditor: { id: 'goland', label: 'GoLand' },
    })
    expect(options.filter((option) => option.type !== 'divider').every((option) => option.disabled)).toBe(true)
  })

  it('识别代码编辑器动作并拒绝空 id', () => {
    expect(isDirectoryMenuAction('code_editor:goland')).toBe(true)
    expect(isDirectoryMenuAction('code_editor:')).toBe(false)
    expect(isDirectoryMenuAction('editor')).toBe(true)
  })

  it('通过工作区服务打开默认外部应用', async () => {
    await executeDirectoryMenuAction('editor', 'conversation-1', 'F:/workspace', {
      openTarget: FileService.OpenWorkspaceTarget,
      openCodeEditor: FileService.OpenWorkspaceInCodeEditor,
      writeClipboard: vi.fn(),
    })
    expect(FileService.OpenWorkspaceTarget).toHaveBeenCalledWith('conversation-1', 'editor')
  })

  it('通过工作区服务打开推荐代码编辑器', async () => {
    vi.mocked(FileService.OpenWorkspaceTarget).mockClear()
    await executeDirectoryMenuAction('code_editor:goland', 'conversation-1', 'F:/workspace', {
      openTarget: FileService.OpenWorkspaceTarget,
      openCodeEditor: FileService.OpenWorkspaceInCodeEditor,
      writeClipboard: vi.fn(),
    })
    expect(FileService.OpenWorkspaceInCodeEditor).toHaveBeenCalledWith('conversation-1', 'goland')
    expect(FileService.OpenWorkspaceTarget).not.toHaveBeenCalled()
  })

  it('复制准确的工作区路径而不启动外部程序', async () => {
    const writeClipboard = vi.fn().mockResolvedValue(undefined)
    await executeDirectoryMenuAction('copy_path', 'conversation-1', 'F:/workspace', {
      openTarget: FileService.OpenWorkspaceTarget,
      openCodeEditor: FileService.OpenWorkspaceInCodeEditor,
      writeClipboard,
    })
    expect(writeClipboard).toHaveBeenCalledWith('F:/workspace')
    expect(FileService.OpenWorkspaceTarget).not.toHaveBeenCalled()
  })

  it('未绑定工作目录时在调用依赖前拒绝动作', async () => {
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
