import type { HTMLAttributes } from 'vue'
import { FileService } from '@/api'

export type DirectoryPlatform = 'windows' | 'mac' | 'linux' | 'other'
export type DirectoryExternalTarget = 'editor' | 'explorer' | 'terminal' | 'git_bash'
export type DirectoryCodeEditorAction = `code_editor:${string}`
export type DirectoryMenuAction = DirectoryExternalTarget | 'copy_path' | DirectoryCodeEditorAction

export interface DirectoryCodeEditor {
  id: string
  label: string
  icon?: string
  language?: string
}

export interface DirectoryExternalApps {
  editor?: string
  terminal?: string
  codeEditor?: DirectoryCodeEditor | null
  codeEditors?: DirectoryCodeEditor[]
}

export interface DirectoryMenuOption {
  key: DirectoryMenuAction | 'divider'
  label?: string
  icon?: string
  iconImage?: string
  props?: HTMLAttributes
  disabled?: boolean
  type?: 'divider'
}

export interface DirectoryMenuIcon {
  name: string
  image?: string
}

interface DirectoryActionDependencies {
  openTarget: (conversationId: string, target: DirectoryExternalTarget) => Promise<void>
  openCodeEditor: (conversationId: string, editorId: string) => Promise<void>
  writeClipboard: (text: string) => Promise<void>
}

const CODE_EDITOR_PREFIX = 'code_editor:'

export function directoryMenuOptions(
  platform: DirectoryPlatform,
  hasWorkspace: boolean,
  apps?: DirectoryExternalApps | null,
): DirectoryMenuOption[] {
  const disabled = !hasWorkspace
  const explorerLabel = platform === 'windows' ? 'File Explorer' : platform === 'mac' ? 'Finder' : '文件管理器'
  const codeEditors = normalizeDirectoryCodeEditors(apps)
  const recommendedEditor = normalizeDirectoryCodeEditor(apps?.codeEditor)
  const editorLabel = apps ? apps.editor?.trim() : '默认编辑器'
  const terminalLabel = apps ? apps.terminal?.trim() : '默认终端'
  const options: DirectoryMenuOption[] = []
  if (codeEditors.length) {
    for (const codeEditor of codeEditors) {
      const recommended = codeEditor.id === recommendedEditor?.id
      options.push({
        key: `${CODE_EDITOR_PREFIX}${codeEditor.id}`,
        label: codeEditor.label,
        icon: 'file-code',
        iconImage: codeEditor.icon,
        props: {
          title: recommended
            ? (codeEditor.language ? `按 ${codeEditor.language} 项目推荐` : '按本机已安装的代码编辑器推荐')
            : `用 ${codeEditor.label} 打开项目`,
        },
        disabled,
      })
    }
  } else if (editorLabel) {
    options.push({ key: 'editor', label: editorLabel, icon: 'file-code', disabled })
  }
  options.push({ key: 'explorer', label: explorerLabel, icon: 'folder', disabled })
  if (terminalLabel) options.push({ key: 'terminal', label: terminalLabel, icon: 'terminal', disabled })
  if (platform === 'windows') options.push({ key: 'git_bash', label: 'Git Bash', icon: 'git', disabled })
  options.push(
    { key: 'divider', type: 'divider' },
    { key: 'copy_path', label: '复制路径', icon: 'copy', disabled },
  )
  return options
}

function normalizeDirectoryCodeEditors(apps?: DirectoryExternalApps | null): DirectoryCodeEditor[] {
  const candidates = [
    normalizeDirectoryCodeEditor(apps?.codeEditor),
    ...(apps?.codeEditors ?? []).map((editor) => normalizeDirectoryCodeEditor(editor)),
  ]
  const seen = new Set<string>()
  const editors: DirectoryCodeEditor[] = []
  for (const editor of candidates) {
    if (!editor || seen.has(editor.id)) continue
    seen.add(editor.id)
    editors.push(editor)
  }
  return editors
}

function normalizeDirectoryCodeEditor(editor?: DirectoryCodeEditor | null): DirectoryCodeEditor | null {
  const id = editor?.id?.trim() ?? ''
  const label = editor?.label?.trim() ?? ''
  if (!id || !label) return null
  const icon = editor?.icon?.trim() ?? ''
  const language = editor?.language?.trim() ?? ''
  return { id, label, icon: icon || undefined, language: language || undefined }
}

export function directoryMenuIcon(option: DirectoryMenuOption): DirectoryMenuIcon {
  const name = option.icon ?? 'dots'
  return option.iconImage ? { name, image: option.iconImage } : { name }
}

export function isDirectoryMenuAction(value: string | number): value is DirectoryMenuAction {
  const key = String(value)
  if (key.startsWith(CODE_EDITOR_PREFIX)) return key.length > CODE_EDITOR_PREFIX.length
  return ['editor', 'explorer', 'terminal', 'git_bash', 'copy_path'].includes(key)
}

function isCodeEditorAction(action: DirectoryMenuAction): action is DirectoryCodeEditorAction {
  return action.startsWith(CODE_EDITOR_PREFIX) && action.length > CODE_EDITOR_PREFIX.length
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
  if (isCodeEditorAction(action)) {
    await dependencies.openCodeEditor(conversationId, action.slice(CODE_EDITOR_PREFIX.length))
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

export function openDirectoryCodeEditor(conversationId: string, editorId: string): Promise<void> {
  return FileService.OpenWorkspaceInCodeEditor(conversationId, editorId)
}
