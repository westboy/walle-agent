import { FileService } from '@/api'

export type DirectoryPlatform = 'windows' | 'mac' | 'linux' | 'other'
export type DirectoryExternalTarget = 'zed' | 'explorer' | 'terminal' | 'git_bash'
export type DirectoryMenuAction = DirectoryExternalTarget | 'copy_path'

export interface DirectoryMenuOption {
  key: DirectoryMenuAction | 'divider'
  label?: string
  icon?: string
  disabled?: boolean
  type?: 'divider'
}

interface DirectoryActionDependencies {
  openTarget: (conversationId: string, target: DirectoryExternalTarget) => Promise<void>
  writeClipboard: (text: string) => Promise<void>
}

export function directoryMenuOptions(platform: DirectoryPlatform, hasWorkspace: boolean): DirectoryMenuOption[] {
  const disabled = !hasWorkspace
  const explorerLabel = platform === 'windows' ? 'File Explorer' : platform === 'mac' ? 'Finder' : '文件管理器'
  const terminalLabel = platform === 'windows' ? 'Terminal' : '终端'
  const options: DirectoryMenuOption[] = [
    { key: 'zed', label: 'Zed', icon: 'file-code', disabled },
    { key: 'explorer', label: explorerLabel, icon: 'folder', disabled },
    { key: 'terminal', label: terminalLabel, icon: 'terminal', disabled },
  ]
  if (platform === 'windows') options.push({ key: 'git_bash', label: 'Git Bash', icon: 'git', disabled })
  options.push(
    { key: 'divider', type: 'divider' },
    { key: 'copy_path', label: '复制路径', icon: 'copy', disabled },
  )
  return options
}

export function isDirectoryMenuAction(value: string | number): value is DirectoryMenuAction {
  return ['zed', 'explorer', 'terminal', 'git_bash', 'copy_path'].includes(String(value))
}

export async function executeDirectoryMenuAction(
  action: DirectoryMenuAction,
  conversationId: string,
  workspacePath: string,
  dependencies: DirectoryActionDependencies,
): Promise<void> {
  if (!conversationId || !workspacePath) throw new Error('当前对话未绑定工作目录')
  if (action === 'copy_path') {
    await dependencies.writeClipboard(workspacePath)
    return
  }
  await dependencies.openTarget(conversationId, action)
}

export async function copyDirectoryPath(path: string): Promise<void> {
  if (!navigator.clipboard?.writeText) throw new Error('无法访问剪贴板，请检查系统权限')
  await navigator.clipboard.writeText(path)
}

export function openDirectoryTarget(conversationId: string, target: DirectoryExternalTarget): Promise<void> {
  return FileService.OpenWorkspaceTarget(conversationId, target)
}
