import { describe, expect, it } from 'vitest'
import { hasToolDisplayName, toolCallTarget, toolDisplayName, toolIconName } from './toolPresentation'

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

  it('单个子任务与批量子任务使用不同名称和图标', () => {
    expect(toolDisplayName('task')).toBe('执行子任务')
    expect(toolIconName('task')).toBe('git')
    expect(toolDisplayName('task_batch')).toBe('批量执行子任务')
    expect(toolIconName('task_batch')).toBe('layers')
  })

  it('批量子任务可读取参数时展示实际任务数', () => {
    expect(toolDisplayName('task_batch', { tasks: [{ brief: '一' }, { brief: '二' }, { brief: '三' }] }))
      .toBe('批量执行 3 个子任务')
    expect(toolDisplayName('task_batch', JSON.stringify({ tasks: [{ brief: '一' }] })))
      .toBe('批量执行 1 个子任务')
    expect(toolDisplayName('task_batch', { tasks: [] })).toBe('批量执行子任务')
    expect(toolDisplayName('task_batch', { tasks: 'invalid' })).toBe('批量执行子任务')
  })
})

describe('调用行的行内文字', () => {
  it('任务更新优先取工作项主题，主题未知时退回状态动作', () => {
    const updated = JSON.stringify({ task: { id: 't1', subject: '修复任务行缺少文字', status: 'completed' } })
    expect(toolCallTarget('TaskUpdate', { taskId: 't1', status: 'completed' }, updated)).toBe('修复任务行缺少文字')
    expect(toolCallTarget('TaskUpdate', { taskId: 't1', status: 'completed' })).toBe('标记为已完成')
    expect(toolCallTarget('TaskUpdate', { taskId: 't1', status: 'in_progress' })).toBe('设为进行中')
    expect(toolCallTarget('TaskUpdate', { taskId: 't1', status: 'pending' })).toBe('设为待执行')
    expect(toolCallTarget('TaskUpdate', { taskId: 't1', status: 'deleted' }, JSON.stringify({ deleted: true, taskId: 't1' })))
      .toBe('删除工作项')
  })

  it('任务更新传了新主题或进行中文本时按可信程度取文字', () => {
    expect(toolCallTarget('TaskUpdate', { taskId: 't1', subject: '新的工作项主题', status: 'pending' })).toBe('新的工作项主题')
    expect(toolCallTarget('TaskUpdate', { taskId: 't1', status: 'in_progress', activeForm: '正在修复任务行文字' }))
      .toBe('正在修复任务行文字')
    // 已完成的更新不再显示过期的“正在…”文本。
    expect(toolCallTarget('TaskUpdate', { taskId: 't1', status: 'completed', activeForm: '正在修复任务行文字' }))
      .toBe('标记为已完成')
    expect(toolCallTarget('TaskUpdate', { taskId: 't1', description: '新的描述' })).toBe('更新描述')
  })

  it('创建与查询任务取工作项主题，带空格的原文不被截成首词', () => {
    expect(toolCallTarget('TaskCreate', { subject: '实现登录流程' })).toBe('实现登录流程')
    expect(toolCallTarget('TaskCreate', { subject: '实现 登录 流程' })).toBe('实现 登录 流程')
    expect(toolCallTarget('TaskGet', { taskId: 't1' }, JSON.stringify({ task: { id: 't1', subject: '实现登录流程' } })))
      .toBe('实现登录流程')
    expect(toolCallTarget('TaskGet', { taskId: 't1' }, JSON.stringify({ task: null }))).toBe('')
  })

  it('非任务工具仍按路径、命令等字段取短目标', () => {
    expect(toolCallTarget('file_read', { path: 'frontend/src/App.vue' })).toBe('App.vue')
    expect(toolCallTarget('shell_exec', { command: 'pnpm --dir frontend test' })).toBe('pnpm')
    expect(toolCallTarget('file_read', {})).toBe('')
    expect(toolCallTarget(undefined, { path: 'a/b.txt' })).toBe('b.txt')
  })
})
