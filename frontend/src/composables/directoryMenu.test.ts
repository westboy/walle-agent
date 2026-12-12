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
  it('shows the Windows external tools in the reference order', () => {
    const options = directoryMenuOptions('windows', true)
    expect(options.map((option) => option.key)).toEqual([
      'zed', 'explorer', 'terminal', 'git_bash', 'divider', 'copy_path',
    ])
    expect(options.find((option) => option.key === 'explorer')?.label).toBe('File Explorer')
    expect(options.find((option) => option.key === 'git_bash')?.label).toBe('Git Bash')
  })

  it('uses native labels and omits Git Bash outside Windows', () => {
    expect(directoryMenuOptions('mac', true).map((option) => option.key)).not.toContain('git_bash')
    expect(directoryMenuOptions('mac', true).find((option) => option.key === 'explorer')?.label).toBe('Finder')
    expect(directoryMenuOptions('linux', true).map((option) => option.key)).not.toContain('git_bash')
    expect(directoryMenuOptions('linux', true).find((option) => option.key === 'terminal')?.label).toBe('终端')
  })

  it('disables every action when the conversation has no workspace', () => {
    const options = directoryMenuOptions('windows', false)
    expect(options.filter((option) => option.type !== 'divider').every((option) => option.disabled)).toBe(true)
  })

  it('opens external tools through the workspace-scoped service', async () => {
    await executeDirectoryMenuAction('zed', 'conversation-1', 'F:/workspace', {
      openTarget: FileService.OpenWorkspaceTarget,
      writeClipboard: vi.fn(),
    })
    expect(FileService.OpenWorkspaceTarget).toHaveBeenCalledWith('conversation-1', 'zed')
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
