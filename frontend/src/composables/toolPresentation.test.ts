import { describe, expect, it } from 'vitest'
import { hasToolDisplayName, toolDisplayName } from './toolPresentation'

describe('工具展示名称与可靠名称判断', () => {
  it('内置文档生成工具显示中文名', () => {
    expect(toolDisplayName('document_render')).toBe('生成文档')
    expect(hasToolDisplayName('document_render')).toBe(true)
  })

  it('可靠中文映射与 MCP 工具视为有展示名称', () => {
    expect(hasToolDisplayName('file_write')).toBe(true)
    expect(hasToolDisplayName('mcp__github__create_issue')).toBe(true)
    expect(toolDisplayName('mcp__github__create_issue')).toBe('MCP 工具')
  })

  it('未收录英文 key、空值及对象原型属性不视为有可靠展示名称', () => {
    expect(hasToolDisplayName('my_plugin_tool')).toBe(false)
    expect(toolDisplayName('my_plugin_tool')).toBe('my_plugin_tool')
    expect(hasToolDisplayName('')).toBe(false)
    expect(hasToolDisplayName(undefined)).toBe(false)
    expect(hasToolDisplayName('toString')).toBe(false)
    expect(hasToolDisplayName('constructor')).toBe(false)
  })
})
