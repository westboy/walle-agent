import type { ToolCallState } from '@/stores/conversation'

const TOOL_NAMES: Record<string, string> = {
  unknown_tool: '未知工具',
  file_read: '读取文件',
  file_write: '修改文件',
  document_render: '生成文档',
  dir_list: '查看目录',
  grep: '搜索内容',
  shell_exec: '执行命令',
  web_fetch: '读取网页',
  TaskCreate: '创建任务',
  TaskList: '查看任务',
  TaskGet: '查看任务',
  TaskUpdate: '更新任务',
  TaskComplete: '完成任务',
  task: '执行子任务',
  task_batch: '批量执行子任务',
  run_program: '运行程序',
  load_skill: '加载技能',
  recall_memory: '读取记忆',
  save_memory: '保存记忆',
  knowledge_search: '搜索知识库',
  save_artifact: '保存产物',
  create_tool: '创建工具',
  test_tool: '测试工具',
  register_tool: '注册工具',
  worktree_review: '审查工作树',
  worktree_merge: '合并工作树',
  worktree_discard: '丢弃工作树',
}

const TOOL_ICONS: Record<string, string> = {
  file_read: 'file-text',
  file_write: 'edit',
  dir_list: 'folder-open',
  grep: 'search',
  shell_exec: 'terminal',
  web_fetch: 'globe',
  TaskCreate: 'list',
  TaskList: 'list',
  TaskGet: 'list',
  TaskUpdate: 'edit',
  TaskComplete: 'check',
  task: 'git',
  task_batch: 'layers',
  run_program: 'cpu',
  load_skill: 'book',
  recall_memory: 'database',
  save_memory: 'database',
  knowledge_search: 'search',
  save_artifact: 'package',
  create_tool: 'package',
  test_tool: 'play',
  register_tool: 'package',
  worktree_review: 'git',
  worktree_merge: 'git',
  worktree_discard: 'git',
}

export function toolDisplayName(tool?: string, input?: unknown): string {
  if (!tool) return '工具调用'
  if (tool === 'task_batch') {
    const tasks = parseInput(input)?.tasks
    if (Array.isArray(tasks) && tasks.length > 0) return `批量执行 ${tasks.length} 个子任务`
  }
  return TOOL_NAMES[tool] ?? (tool.startsWith('mcp__') ? 'MCP 工具' : tool)
}

/** 是否存在可靠的展示名称（内置中文映射或 MCP 映射），而不是把英文 key 原样回显。 */
export function hasToolDisplayName(tool?: string): boolean {
  if (!tool) return false
  return Object.prototype.hasOwnProperty.call(TOOL_NAMES, tool) || tool.startsWith('mcp__')
}

export function toolIconName(tool?: string): string {
  if (!tool) return 'dots'
  return TOOL_ICONS[tool] ?? (tool.startsWith('mcp__') ? 'plug' : 'dots')
}

function parseInput(input: unknown): Record<string, unknown> | undefined {
  if (typeof input === 'string') {
    try {
      const parsed: unknown = JSON.parse(input)
      if (parsed && typeof parsed === 'object') return parsed as Record<string, unknown>
    } catch {
      return undefined
    }
  }
  if (input && typeof input === 'object') return input as Record<string, unknown>
  return undefined
}

export function toolInputTarget(input: unknown): string {
  const data = parseInput(input)
  if (!data) return ''
  for (const key of ['path', 'file', 'file_path', 'directory', 'dir', 'command', 'query', 'pattern', 'url']) {
    const value = data[key]
    if (typeof value === 'string' && value.trim()) return value.trim()
  }
  return ''
}

export function toolInputIsSummaryOnly(input: unknown): boolean {
  const data = parseInput(input)
  if (!data) return false
  const keys = Object.keys(data)
  return keys.length === 1 && ['path', 'file', 'file_path', 'directory', 'dir', 'command', 'query', 'pattern', 'url'].includes(keys[0])
}

export function shortToolTarget(target: string): string {
  const normalized = target.replace(/\\/g, '/')
  if (/^https?:\/\//i.test(normalized)) {
    try {
      return new URL(normalized).hostname
    } catch {
      return normalized
    }
  }
  if (/\s/.test(normalized)) return normalized.split(/\s+/)[0] ?? normalized
  return normalized.split('/').filter(Boolean).at(-1) ?? normalized
}

const TASK_UPDATE_ACTIONS: Record<string, string> = {
  pending: '设为待执行',
  in_progress: '设为进行中',
  completed: '标记为已完成',
  deleted: '删除工作项',
}

function textField(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

function taskOutputSubject(output: unknown): string {
  const task = parseInput(output)?.task
  if (!task || typeof task !== 'object') return ''
  return textField((task as Record<string, unknown>).subject)
}

// 任务类工具的输入是工作项字段，没有路径或命令式目标；行内文字取工作项主题，
// 主题未知时退回进行中文本或状态动作，否则同名调用收进计数行后每行只剩图标。
function taskCallTarget(tool: string | undefined, input: unknown, output: unknown): string {
  if (tool !== 'TaskCreate' && tool !== 'TaskGet' && tool !== 'TaskUpdate') return ''
  const data = parseInput(input)
  const subject = textField(data?.subject) || taskOutputSubject(output)
  if (subject) return subject
  if (tool !== 'TaskUpdate' || !data) return ''
  const status = textField(data.status)
  const activeForm = textField(data.activeForm)
  // 进行中文本只在推进为进行中时可信；其它状态以状态动作为准，避免已完成的行仍显示“正在…”。
  if (activeForm && (!status || status === 'in_progress')) return activeForm
  if (status) return TASK_UPDATE_ACTIONS[status] ?? '更新工作项'
  if ('description' in data) return '更新描述'
  if ('activeForm' in data) return '更新进行中文本'
  if ('subject' in data) return '更新主题'
  return ''
}

/** 调用行的行内文字：任务类工具取工作项文字，其余仍取路径、命令等目标并截短。 */
export function toolCallTarget(tool: string | undefined, input: unknown, output?: string): string {
  const task = taskCallTarget(tool, input, output)
  if (task) return task
  const target = toolInputTarget(input)
  return target ? shortToolTarget(target) : ''
}

export function formatDurationMs(value: number): string {
  if (!Number.isFinite(value) || value < 0) return ''
  if (value < 1_000) return `${Math.round(value)} 毫秒`
  const totalSeconds = Math.floor(value / 1_000)
  if (totalSeconds < 60) {
    return value % 1_000 === 0 ? `${totalSeconds} 秒` : `${(value / 1_000).toFixed(1)} 秒`
  }
  const minutes = Math.floor(totalSeconds / 60)
  const seconds = totalSeconds % 60
  if (minutes < 60) return `${minutes} 分${seconds ? ` ${seconds} 秒` : ''}`
  return `${Math.floor(minutes / 60)} 小时${minutes % 60 ? ` ${minutes % 60} 分` : ''}${seconds ? ` ${seconds} 秒` : ''}`
}

export function runningActivityLabel(tool?: string, input?: unknown): string {
  if (!tool) return '正在处理'
  const target = shortToolTarget(toolInputTarget(input))
  const suffix = target ? ` · ${target}` : ''
  switch (tool) {
    case 'file_read': return `正在读取文件${suffix}`
    case 'file_write': return `正在修改文件${suffix}`
    case 'dir_list': return `正在查看目录${suffix}`
    case 'grep': return `正在搜索内容${suffix}`
    case 'shell_exec': return `正在运行命令${suffix}`
    default: return `正在处理 · ${toolDisplayName(tool, input)}${suffix}`
  }
}

export function liveToolCallFor(toolCalls: ToolCallState[] | undefined, tool: string, index: number): ToolCallState | undefined {
  return toolCalls?.filter((call) => call.name === tool)[index]
}
