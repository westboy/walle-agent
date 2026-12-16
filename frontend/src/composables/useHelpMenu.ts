export const helpRepositoryUrl = 'https://gitee.com/westboy/walle-agent'
export const appDescription = '住在你电脑里、替你干活的个人智能体'
export const appVersion: string = import.meta.env.WALLE_APP_VERSION

export interface HelpMenuItem {
  key: 'help-docs' | 'help-shortcuts' | 'help-about'
  label: string
}

export function helpMenuItems(): HelpMenuItem[] {
  return [
    { key: 'help-docs', label: '使用帮助' },
    { key: 'help-shortcuts', label: '快捷键' },
    { key: 'help-about', label: '关于 walle' },
  ]
}

export function shortcutHelpText(isMac: boolean): string {
  const mod = isMac ? '⌘' : 'Ctrl+'
  const redo = isMac ? '⇧⌘Z' : 'Ctrl+Y'
  return [
    `${mod}K 打开命令面板`,
    `${mod}B 显示或隐藏侧栏`,
    '',
    'Enter 发送消息',
    'Shift+Enter 换行',
    '',
    `${mod}Z 撤销`,
    `${redo} 重做`,
    `${mod}X / ${mod}C / ${mod}V 剪切 / 复制 / 粘贴`,
    `${mod}A 全选`,
  ].join('\n')
}

export function aboutHelpText(): string {
  return [
    `walle v${appVersion}`,
    appDescription,
    '',
    `项目主页：${helpRepositoryUrl}`,
  ].join('\n')
}
