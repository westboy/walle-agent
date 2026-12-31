import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { ProgressPartDTO } from '@/api'
import type { FileChangeSummary } from '@/composables/messageOutputs'
import type { ToolCallState } from '@/stores/conversation'
import MessageProgress from './MessageProgress.vue'
import messageProgressSource from './MessageProgress.vue?raw'

const config = vi.hoisted(() => ({ executionCollapseMode: 'collapsed' }))

vi.mock('@/stores/config', () => ({ useConfigStore: () => config }))
vi.mock('@/composables/useMarkdown', () => ({ renderMarkdown: (text: string) => text }))
vi.mock('./ProgressToolGroup.vue', () => ({ default: () => h('div', '工具详情') }))
vi.mock('./FileChangeCard.vue', () => ({ default: () => h('div', '文件变更') }))
vi.mock('./FileChangeGroup.vue', () => ({ default: () => h('div', '文件变更组') }))
vi.mock('./ThinkingDisclosure.vue', () => ({ default: () => h('div', '思考详情') }))
vi.mock('./SubagentDisclosure.vue', () => ({ default: () => null }))

function part(id: string, kind: string, ordinal: number, extra: Partial<ProgressPartDTO> = {}): ProgressPartDTO {
  return {
    id, kind, text: '', thinking: '', ordinal, revision: 1, committedLength: 0,
    sealed: true, breakBefore: false, calls: [], ...extra,
  }
}

function thinking(id: string, ordinal: number): ProgressPartDTO {
  return part(id, 'thinking', ordinal, { thinking: `思考 ${id}` })
}

function tools(
  id: string,
  ordinal: number,
  tool: string,
  extra: Partial<ProgressPartDTO> = {},
): ProgressPartDTO {
  return part(id, 'tools', ordinal, {
    calls: [{
      id: `call-${id}`, tool, label: tool, status: 'succeeded', reason: '',
      ordinal: 0, revision: 1, started: true,
    }],
    ...extra,
  })
}

function text(id: string, ordinal: number, value: string): ProgressPartDTO {
  return part(id, 'text', ordinal, { text: value, committedLength: value.length })
}

async function render(
  parts: ProgressPartDTO[],
  options: { status?: string; collapseMode?: string; toolCalls?: ToolCallState[]; fileChanges?: FileChangeSummary[]; runningTitle?: string; heightCache?: Map<string, number> } = {},
): Promise<string> {
  config.executionCollapseMode = options.collapseMode ?? 'collapsed'
  const app = createSSRApp(MessageProgress, {
    parts,
    conversationId: 'conversation',
    runId: 'run',
    messageId: 'message',
    needsReview: false,
    status: options.status ?? 'done',
    toolCalls: options.toolCalls,
    fileChanges: options.fileChanges,
    runningTitle: options.runningTitle,
    heightCache: options.heightCache,
  })
  return renderToString(app)
}

function executionHeaderCount(html: string): number {
  return (html.match(/class="execution-block-header"/g) ?? []).length
}

describe('执行过程摘要聚合', () => {
  it('连续思考与工具批次合并，只有可见正文才开启下一段', async () => {
    const html = await render([
      thinking('thinking-1', 1),
      tools('batch-1', 2, 'file_read'),
      thinking('thinking-2', 3),
      tools('batch-2', 4, 'shell_exec'),
      text('text-1', 5, '阶段说明'),
      thinking('thinking-3', 6),
      tools('batch-3', 7, 'grep'),
    ])

    expect(executionHeaderCount(html)).toBe(2)
    expect(html).toContain('执行过程（2 次调用）')
    expect(html).toContain('阶段说明')
    expect(html.match(/aria-expanded="false"/g)).toHaveLength(2)
    expect(html).not.toContain('工具详情')
  })

  it('运行中默认展开全部执行块，正文分隔后仍保持展开', async () => {
    const html = await render([
      thinking('thinking-1', 1),
      tools('batch-1', 2, 'file_read'),
      text('text-1', 3, '阶段说明'),
      thinking('thinking-2', 4),
      tools('batch-2', 5, 'shell_exec'),
    ], {
      status: 'streaming',
      collapseMode: 'expanded',
    })

    expect(executionHeaderCount(html)).toBe(2)
    expect(html.match(/aria-expanded="true"/g)).toHaveLength(2)
    expect(html.match(/工具详情/g)).toHaveLength(2)
    expect(html.match(/思考详情/g)).toHaveLength(2)
  })

  it('空白正文不拆开连续执行组', async () => {
    const html = await render([
      thinking('thinking-1', 1),
      tools('batch-1', 2, 'file_read'),
      text('text-blank', 3, '\u200B'),
      thinking('thinking-2', 4),
      tools('batch-2', 5, 'shell_exec'),
    ])

    expect(executionHeaderCount(html)).toBe(1)
    expect(html).toContain('执行过程（2 次调用）')
  })

  it('审批边界前的思考跟随下一批工具，不重复拆出摘要', async () => {
    const approval = tools('batch-1', 1, 'file_read')
    approval.calls[0].status = 'waiting_approval'
    approval.calls[0].started = false

    const html = await render([
      approval,
      thinking('thinking-2', 2),
      thinking('thinking-2b', 3),
      tools('batch-2', 4, 'shell_exec', { breakBefore: true }),
      thinking('thinking-3', 5),
      tools('batch-3', 6, 'grep'),
    ])

    expect(executionHeaderCount(html)).toBe(2)
    expect(html).toContain('执行过程（2 次调用）')
  })

  it('仅展开当前步骤时仍能展开合并后的活动摘要', async () => {
    const html = await render([
      thinking('thinking-1', 1),
      tools('batch-1', 2, 'file_read'),
      thinking('thinking-2', 3),
      tools('batch-2', 4, 'shell_exec'),
    ], {
      status: 'streaming',
      collapseMode: 'active',
      toolCalls: [{
        toolCallId: 'live-shell', name: 'shell_exec', input: {}, status: 'running',
      }],
    })

    expect(executionHeaderCount(html)).toBe(1)
    expect(html).toContain('aria-expanded="true"')
    expect(html.match(/工具详情/g)).toHaveLength(2)
    expect(html.match(/思考详情/g)).toHaveLength(2)
  })

  it('两千以上执行块只渲染虚拟窗口，避免一次创建完整组件树', async () => {
    const parts = Array.from({ length: 2_132 }, (_, index) => tools(`batch-${index}`, index + 1, 'file_read', { breakBefore: true }))
    const html = await render(parts)
    expect(executionHeaderCount(html)).toBeGreaterThan(0)
    expect(executionHeaderCount(html)).toBeLessThanOrEqual(120)
  })

  it('虚拟进度把消息内高度缓存传递给虚拟列表', async () => {
    const parts = Array.from({ length: 81 }, (_, index) => text(`text-${index}`, index + 1, `正文 ${index}`))
    const html = await render(parts, { heightCache: new Map([['text-0', 300]]) })
    expect(html).toContain('height:13100px')
  })

  it('默认折叠时运行中仍显示当前活动标题，不铺开内部命令与思考详情', async () => {
    const html = await render([
      thinking('thinking-1', 1),
      tools('batch-1', 2, 'file_read'),
      text('text-1', 3, '阶段说明'),
      thinking('thinking-2', 4),
      tools('batch-2', 5, 'shell_exec'),
    ], {
      status: 'streaming',
      runningTitle: '正在运行命令 · powershell',
    })

    expect(executionHeaderCount(html)).toBe(2)
    expect(html).toContain('正在运行命令 · powershell')
    expect(html.match(/aria-expanded="false"/g)).toHaveLength(2)
    expect(html).not.toContain('工具详情')
    expect(html).not.toContain('思考详情')
  })
})

describe('执行过程布局契约', () => {
  it('长代码行在内部滚动，不能撑宽消息网格列', () => {
    const rule = messageProgressSource.match(/\.message-progress \{([\s\S]*?)\n\}/)?.[1] ?? ''
    expect(rule).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(rule).toContain('min-width: 0;')
  })
})

describe('同类调用归并', () => {
  it('相邻批次的同名调用归并成一个调用组', async () => {
    const html = await render([
      tools('batch-1', 1, 'file_read'),
      tools('batch-2', 2, 'file_read'),
    ], { status: 'streaming', collapseMode: 'expanded' })
    expect(html.match(/工具详情/g)).toHaveLength(1)
  })

  it('思考与不同工具分隔的同类调用保持独立分组', async () => {
    const html = await render([
      tools('batch-1', 1, 'file_read'),
      thinking('thinking-1', 2),
      tools('batch-2', 3, 'file_read'),
      tools('batch-3', 4, 'grep'),
    ], { status: 'streaming', collapseMode: 'expanded' })
    expect(html.match(/工具详情/g)).toHaveLength(3)
  })
})

describe('执行块滚动区', () => {
  it('展开的执行块正文包在内部滚动容器里，折叠时不渲染', async () => {
    const parts = [thinking('thinking-1', 1), tools('batch-1', 2, 'file_read')]

    const expanded = await render(parts, { status: 'streaming', collapseMode: 'expanded' })
    expect(expanded.match(/class="execution-block-scroll"/g)).toHaveLength(1)
    expect(expanded).toContain('思考详情')
    expect(expanded).toContain('工具详情')

    const collapsed = await render(parts, { status: 'done', collapseMode: 'collapsed' })
    expect(collapsed).not.toContain('execution-block-scroll')
  })
})

describe('执行块内文件变更', () => {
  it('按批次和调用身份插入卡片，无法定位时只在汇总展示', async () => {
    const change: FileChangeSummary = {
      relativePath: 'a.ts', source: 'file_write', diffState: 'modified', added: 1, removed: 1,
      recorded: true, outsideWorkspace: false, batchId: 'batch-1', callId: 'call-batch-1',
    }
    const placed = await render([tools('batch-1', 1, 'file_write')], { status: 'streaming', collapseMode: 'expanded', fileChanges: [change] })
    expect(placed).toContain('文件变更')
    const unplaced = await render([tools('batch-1', 1, 'file_write')], {
      status: 'streaming', collapseMode: 'expanded', fileChanges: [{ ...change, callId: 'another-call' }],
    })
    expect(unplaced).not.toContain('文件变更')
  })

  it('同一路径重复写入保留全部调用归属，不再重复显示工具行', async () => {
    const change: FileChangeSummary = {
      relativePath: 'a.ts', source: 'file_write', diffState: 'modified', added: 2, removed: 1,
      recorded: true, outsideWorkspace: false,
      callRefs: [
        { batchId: 'batch-1', callId: 'call-batch-1' },
        { batchId: 'batch-2', callId: 'call-batch-2' },
      ],
    }
    const html = await render([
      tools('batch-1', 1, 'file_write'),
      tools('batch-2', 2, 'file_write'),
    ], { status: 'streaming', collapseMode: 'expanded', fileChanges: [change] })
    expect(html).toContain('文件变更')
    expect(html).not.toContain('工具详情')
  })

  it('同一执行组多个文件变更收成一条摘要，不铺开多张卡片', async () => {
    const changes: FileChangeSummary[] = ['a.ts', 'b.ts'].map((relativePath, index) => ({
      relativePath, source: 'file_write', diffState: 'modified', added: 1, removed: 1,
      recorded: true, outsideWorkspace: false,
      batchId: 'batch-1', callId: index === 0 ? 'call-batch-1' : 'call-batch-1-1',
    }))
    const batch = tools('batch-1', 1, 'file_write')
    batch.calls.push({
      id: 'call-batch-1-1', tool: 'file_write', label: 'file_write', status: 'succeeded', reason: '',
      ordinal: 1, revision: 1, started: true,
    })
    const html = await render([batch], { status: 'streaming', collapseMode: 'expanded', fileChanges: changes })
    expect(html).toContain('文件变更组')
    expect(html).not.toContain('工具详情')
  })
})
