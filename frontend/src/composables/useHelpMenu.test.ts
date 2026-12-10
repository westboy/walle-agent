import { describe, expect, it } from 'vitest'
import { aboutHelpText, helpMenuItems, helpRepositoryUrl, shortcutHelpText } from './useHelpMenu'

describe('application help menu', () => {
  it('places usage help, shortcuts and about in a stable order', () => {
    expect(helpRepositoryUrl).toBe('https://gitee.com/westboy/walle-agent')
    expect(helpMenuItems().map((item) => item.key)).toEqual([
      'help-docs',
      'help-shortcuts',
      'help-about',
    ])
    expect(helpMenuItems().map((item) => item.label)).toEqual(['使用帮助', '快捷键', '关于 walle'])
  })

  it('describes Windows shortcuts with Ctrl labels', () => {
    const text = shortcutHelpText(false)
    expect(text).toContain('Ctrl+K')
    expect(text).toContain('Ctrl+B')
    expect(text).toContain('Ctrl+Z')
    expect(text).toContain('Ctrl+Y')
    expect(text).toContain('Ctrl+X / Ctrl+C / Ctrl+V')
    expect(text).toContain('Ctrl+A')
    expect(text).toContain('Enter 发送消息')
    expect(text).toContain('Shift+Enter 换行')
  })

  it('describes macOS shortcuts with Command labels', () => {
    const text = shortcutHelpText(true)
    expect(text).toContain('⌘K')
    expect(text).toContain('⌘B')
    expect(text).toContain('⌘Z')
    expect(text).toContain('⇧⌘Z')
    expect(text).toContain('⌘X / ⌘C / ⌘V')
    expect(text).toContain('⌘A')
  })

  it('identifies the application and links back to its project home', () => {
    const text = aboutHelpText()
    expect(text).toContain('walle')
    expect(text).toContain('住在你电脑里、替你干活的个人智能体')
    expect(text).toContain(helpRepositoryUrl)
  })
})
