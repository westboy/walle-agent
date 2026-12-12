import { describe, expect, it, vi } from 'vitest'
import { FileService } from '@/api'
import {
  directoryMenuOptions,
  executeDirectoryMenuAction,
  type DirectoryMenuAction,
} from './directoryMenu'

vi.mock('@/api', () => ({
  FileService: { OpenWorkspaceTarget: vi.fn().mockResolvedValue(undefined) },
}))

describe('directory menu', () => {
  it('shows registered editor and terminal labels in the reference order', () => {
    const options = directoryMenuOptions('windows', true, {
      editor: 'Visual Studio Code',
      terminal: 'Windows Terminal',
    })
    expect(options.map((option) => option.key)).toEqual([
      'editor', 'explorer', 'terminal', 'git_bash', 'divider', 'copy_path',
    ])
    expect(options.find((option) => option.key === 'editor')?.label).toBe('Visual Studio Code')
    expect(options.find((option) => option.key === 'explorer')?.label).toBe('File Explorer')
    expect(options.find((option) => option.key === 'terminal')?.label).toBe('Windows Terminal')
    expect(options.find((option) => option.key === 'git_bash')?.label).toBe('Git Bash')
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
    const options = directoryMenuOptions('windows', false, { editor: 'Visual Studio Code', terminal: 'Windows Terminal' })
    expect(options.filter((option) => option.type !== 'divider').every((option) => option.disabled)).toBe(true)
  })

  it('opens external tools through the workspace-scoped service', async () => {
    await executeDirectoryMenuAction('editor', 'conversation-1', 'F:/workspace', {
      openTarget: FileService.OpenWorkspaceTarget,
      writeClipboard: vi.fn(),
    })
    expect(FileService.OpenWorkspaceTarget).toHaveBeenCalledWith('conversation-1', 'editor')
  })

  it('copies the exact workspace path without opening an external tool', async () => {
    const writeClipboard = vi.fn().mockResolvedValue(undefined)
    await executeDirectoryMenuAction('copy_path', 'conversation-1', 'F:/workspace', {
      openTarget: FileService.OpenWorkspaceTarget,
      writeClipboard,
    })
    expect(writeClipboard).toHaveBeenCalledWith('F:/workspace')
    expect(FileService.OpenWorkspaceTarget).not.toHaveBeenCalled()
  })

  it('rejects actions before calling dependencies when no workspace is bound', async () => {
    const openTarget = vi.fn()
    const writeClipboard = vi.fn()
    await expect(executeDirectoryMenuAction('terminal' as DirectoryMenuAction, '', '', {
      openTarget,
      writeClipboard,
    })).rejects.toThrow('未绑定工作目录')
    expect(openTarget).not.toHaveBeenCalled()
    expect(writeClipboard).not.toHaveBeenCalled()
  })
})
