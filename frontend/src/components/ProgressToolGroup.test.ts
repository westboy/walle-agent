// @vitest-environment happy-dom
import { createApp, createSSRApp, h, nextTick, type App } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ProgressCallRow } from '@/composables/progressTools'
import type { ToolCallState } from '@/stores/conversation'
import ProgressToolGroup from './ProgressToolGroup.vue'

const state = vi.hoisted(() => ({
  pendingApprovals: [] as Array<Record<string, unknown>>,
  showRunApproval: vi.fn(),
  getProgressToolDetails: vi.fn(),
}))

vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({ pendingApprovals: state.pendingApprovals, showRunApproval: state.showRunApproval }),
}))
vi.mock('@/api', () => ({
  RunResultService: { GetProgressToolDetails: state.getProgressToolDetails },
}))
vi.mock('./DiffBody.vue', () => ({
  default: (props: { file: { path: string } }) => h('div', { class: 'mock-diff', 'data-diff-path': props.file.path }, '差异正文'),
}))

function row(id: string, tool: string, status = 'succeeded', reason = ''): ProgressCallRow {
  return {
    key: `batch:${id}`, batchId: 'batch', revision: 1,
    call: { id, tool, label: tool, status, reason, ordinal: Number(id), revision: 1, started: status !== 'not_executed' && status !== 'waiting_approval' },
  }
}

async function render(rows: ProgressCallRow[], expanded = true, toolCalls?: ToolCallState[]): Promise<string> {
  const app = createSSRApp({
    render: () => h(ProgressToolGroup, {
      rows, conversationId: 'conversation', runId: 'run', messageId: 'message', needsReview: false, expanded, toolCalls,
    }),
  })
  return renderToString(app)
}

describe('同类调用计数行', () => {
  it('两条以上同名调用收成一行计数，默认不铺开单条调用', async () => {
    const html = await render([row('1', 'file_read'), row('2', 'file_read'), row('3', 'file_read')])
    expect(html).toContain('读取文件')
    expect(html).toContain('×3')
    expect(html).toContain('aria-expanded="false"')
    expect(html).not.toContain('batch-calls')
  })

  it('单条调用保持原调用行，不出现计数行', async () => {
    const html = await render([row('1', 'file_read')])
    expect(html).not.toContain('×1')
    expect(html).toContain('batch-calls')
  })

  it('计数行带出需要处理的状态', async () => {
    const html = await render([row('1', 'shell_exec', 'failed'), row('2', 'shell_exec')])
    expect(html).toContain('×2')
    expect(html).toContain('1 项失败')
  })

  it('执行块折叠时不渲染计数行与调用行', async () => {
    const html = await render([row('1', 'file_read'), row('2', 'file_read')], false)
    expect(html).not.toContain('×2')
    expect(html).not.toContain('batch-calls')
  })
})

describe('批量子任务展示', () => {
  it('task_batch 显示批量文案与实际任务数，不与单个子任务卡片同名', async () => {
    const toolCalls: ToolCallState[] = [{
      toolCallId: '1',
      name: 'task_batch',
      status: 'done',
      input: { maxParallel: 3, tasks: [{ brief: '一' }, { brief: '二' }, { brief: '三' }] },
    }]
    const html = await render([row('1', 'task_batch')], true, toolCalls)
    expect(html).toContain('批量执行 3 个子任务')
    expect(html).not.toContain('执行子任务')
  })

  it('历史 task_batch 缺少参数时仍显示批量文案', async () => {
    const html = await render([row('1', 'task_batch')])
    expect(html).toContain('批量执行子任务')
    expect(html).not.toContain('>执行子任务<')
  })
})

describe('工具行原因、分组计数与错误展示', () => {
  let app: App | undefined
  let host: HTMLDivElement | undefined

  afterEach(() => {
    app?.unmount()
    app = undefined
    host?.remove()
    host = undefined
    state.pendingApprovals = []
    state.showRunApproval.mockReset()
    state.getProgressToolDetails.mockReset()
    state.getProgressToolDetails.mockResolvedValue([])
  })

  it('有具体原因的单行只显示原因标签，不再重复渲染未执行或危险红徽标', async () => {
    const html = await render([row('1', 'file_write', 'not_executed', 'rejected')])
    expect(html).toContain('写前被拒绝')
    expect(html).not.toContain('未执行')
    expect(html).not.toContain('batch-state')
  })

  it('无具体原因的 not_executed 使用 not_executed 中性标识而非 denied', async () => {
    const html = await render([row('1', 'file_write', 'not_executed')])
    expect(html).toContain('data-status="not_executed"')
    expect(html).not.toContain('data-status="denied"')
    expect(html).toContain('未执行')
  })

  it('计数行按原因区分未执行调用，不把写前被拒绝、规则阻止与审批拒绝混成一桶', async () => {
    const rows = [
      row('1', 'file_write', 'not_executed', 'rejected'),
      row('2', 'file_write', 'not_executed', 'rejected'),
      row('3', 'file_write', 'not_executed', 'blocked'),
      row('4', 'file_write', 'not_executed', 'denied'),
      row('5', 'file_write', 'not_executed'),
    ]
    const html = await render(rows)
    expect(html).toContain('2 项写前被拒绝')
    expect(html).toContain('1 项受执行规则阻止')
    expect(html).toContain('1 项审批已拒绝')
    expect(html).toContain('1 项未执行')
    expect(html).not.toContain('5 项未执行')
    expect(html).not.toContain('3 项未执行')
    const states = (html.match(/<span class="batch-state"[^>]*>[^<]*<\/span>/g) ?? []).map((part) => part.replace(/<[^>]+>/g, ''))
    expect(states).toEqual(['1 项审批已拒绝', '2 项写前被拒绝', '1 项受执行规则阻止', '1 项未执行'])
  })

  it('组件自身不再渲染审批入口，避免与消息级「查看审批」重复', async () => {
    state.pendingApprovals = [{
      toolCallId: 'tc-1', conversationId: 'conversation', runId: 'run',
      progressBatchId: 'batch', progressCallId: '1', toolName: 'file_write',
    }]
    const html = await render([row('1', 'file_write', 'waiting_approval')])
    expect(html).not.toContain('查看审批')
    expect(html).not.toContain('batch-approvals')
    expect(html).toContain('等待审批')

    host = document.createElement('div')
    document.body.append(host)
    app = createApp({
      render: () => h(ProgressToolGroup, {
        rows: [row('1', 'file_write', 'waiting_approval')],
        conversationId: 'conversation', runId: 'run', messageId: 'message',
        needsReview: false, expanded: true,
      }),
    })
    app.mount(host)
    await nextTick()
    expect(host.textContent).not.toContain('查看审批')
    expect(host.querySelector('.batch-approvals')).toBeNull()
    expect(state.showRunApproval).not.toHaveBeenCalled()
  })

  async function mountOpenDetail(output: string): Promise<HTMLElement> {
    const toolCalls: ToolCallState[] = [{
      toolCallId: '1', name: 'file_write', input: { path: 'src/a.ts' }, status: 'error', output,
    }]
    host = document.createElement('div')
    document.body.append(host)
    app = createApp({
      render: () => h(ProgressToolGroup, {
        rows: [row('1', 'file_write', 'failed')],
        conversationId: 'conversation', runId: 'run', messageId: 'message',
        needsReview: false, expanded: true, toolCalls,
      }),
    })
    app.mount(host)
    await nextTick()
    host.querySelector<HTMLButtonElement>('.call-trigger')?.click()
    await Promise.resolve()
    await nextTick()
    await Promise.resolve()
    await nextTick()
    const details = host.querySelector<HTMLElement>('.call-details')
    expect(details).not.toBeNull()
    return details!
  }

  async function mountFileWriteDetail(toolCalls?: ToolCallState[]): Promise<HTMLElement> {
    host = document.createElement('div')
    document.body.append(host)
    app = createApp({
      render: () => h(ProgressToolGroup, {
        rows: [row('1', 'file_write')],
        conversationId: 'conversation', runId: 'run', messageId: 'message',
        needsReview: false, expanded: true, toolCalls,
      }),
    })
    app.mount(host)
    await nextTick()
    host.querySelector<HTMLButtonElement>('.call-trigger')?.click()
    await Promise.resolve()
    await nextTick()
    await Promise.resolve()
    await nextTick()
    const details = host.querySelector<HTMLElement>('.call-details')
    expect(details).not.toBeNull()
    return details!
  }

  it('成功的文件写入展开后直接显示本轮 diff，不再铺开参数和写入回执', async () => {
    const toolCalls: ToolCallState[] = [{
      toolCallId: '1', name: 'file_write', status: 'done',
      input: { path: 'docs/file-change-display-design.md', content: 'new content' },
      output: '已修改 docs/file-change-display-design.md\n写入回执 operationId=op-1',
    }]
    const details = await mountFileWriteDetail(toolCalls)
    expect(details.querySelector('.mock-diff')?.getAttribute('data-diff-path'))
      .toBe('docs/file-change-display-design.md')
    expect(details.textContent).toContain('文件差异')
    expect(details.textContent).not.toContain('参数')
    expect(details.textContent).not.toContain('结果')
    expect(details.textContent).not.toContain('operationId')
    expect(details.textContent).not.toContain('new content')
    expect(state.getProgressToolDetails).not.toHaveBeenCalled()
  })

  it('历史调用可从已保存参数定位路径并读取 diff，不依赖实时工具状态', async () => {
    state.getProgressToolDetails.mockResolvedValue([{
      callId: '1',
      input: JSON.stringify({ path: 'src/historical.ts', content: 'new content' }),
      output: '已修改 src/historical.ts\n写入回执 operationId=op-2',
    }])
    const details = await mountFileWriteDetail()
    expect(details.querySelector('.mock-diff')?.getAttribute('data-diff-path')).toBe('src/historical.ts')
    expect(details.textContent).not.toContain('operationId')
  })

  it('成功写入但无法定位路径时只给出简短降级说明，不暴露原始参数与回执', async () => {
    state.getProgressToolDetails.mockResolvedValue([{
      callId: '1', input: JSON.stringify({ content: 'new content' }), output: '写入回执 operationId=op-3',
    }])
    const details = await mountFileWriteDetail()
    expect(details.textContent).toContain('未能读取文件差异')
    expect(details.querySelector('.mock-diff')).toBeNull()
    expect(details.textContent).not.toContain('operationId')
    expect(details.textContent).not.toContain('new content')
  })

  it('同名调用展开后不再逐行重复工具名，按钮保留完整可读标签', async () => {
    host = document.createElement('div')
    document.body.append(host)
    app = createApp({
      render: () => h(ProgressToolGroup, {
        rows: [row('1', 'file_read'), row('2', 'file_read')],
        conversationId: 'conversation', runId: 'run', messageId: 'message',
        needsReview: false, expanded: true,
      }),
    })
    app.mount(host)
    await nextTick()
    host.querySelector<HTMLButtonElement>('.call-group-trigger')!.click()
    await nextTick()
    const calls = host.querySelector('.batch-calls')
    expect(calls?.textContent).not.toContain('读取文件')
    expect(host.querySelector('.call-trigger')?.getAttribute('aria-label')).toContain('读取文件')
  })

  it('同名任务更新调用展开后每行显示工作项文字，不只留图标', async () => {
    host = document.createElement('div')
    document.body.append(host)
    const toolCalls: ToolCallState[] = [
      {
        toolCallId: '1', name: 'TaskUpdate', status: 'done',
        input: { taskId: 't1', status: 'in_progress' },
        output: JSON.stringify({ task: { id: 't1', subject: '修复任务行缺少文字', status: 'in_progress' } }),
      },
      {
        toolCallId: '2', name: 'TaskUpdate', status: 'done',
        input: { taskId: 't2', status: 'completed' },
        output: JSON.stringify({ task: { id: 't2', subject: '运行前端测试', status: 'completed' } }),
      },
    ]
    app = createApp({
      render: () => h(ProgressToolGroup, {
        rows: [row('1', 'TaskUpdate'), row('2', 'TaskUpdate')],
        conversationId: 'conversation', runId: 'run', messageId: 'message',
        needsReview: false, expanded: true, toolCalls,
      }),
    })
    app.mount(host)
    await nextTick()
    host.querySelector<HTMLButtonElement>('.call-group-trigger')!.click()
    await nextTick()
    const targets = [...host.querySelectorAll('.call-target')].map((node) => node.textContent)
    expect(targets).toEqual(['修复任务行缺少文字', '运行前端测试'])
    expect(host.querySelector('.call-trigger')?.getAttribute('aria-label')).toContain('修复任务行缺少文字')
  })

  it('半角 [工具调用失败] 包装中只提取第一行 err= 原因，不带后续多行残余', async () => {
    const details = await mountOpenDetail('[工具调用失败] file_write: err=old_text_not_found\nline2 extra')
    expect(details.textContent).toContain('old_text_not_found')
    expect(details.textContent).not.toContain('line2 extra')
    expect(details.textContent).not.toContain('[工具调用失败]')
    expect(details.textContent).not.toContain('src/a.ts\n')
    expect(details.querySelector('.mock-diff')).toBeNull()
  })

  it('全角包装兼容剥离，普通已拒绝前缀保留在结果中不被当作失败吞掉', async () => {
    const fullWidth = await mountOpenDetail('【工具调用失败】 file_write: 权限不足')
    expect(fullWidth.textContent).toContain('权限不足')
    expect(fullWidth.textContent).not.toContain('【')

    app?.unmount()
    host?.remove()
    const rejected = await mountOpenDetail('[工具调用已拒绝] 用户未批准此次写入')
    expect(rejected.textContent).toContain('结果')
    expect(rejected.textContent).toContain('[工具调用已拒绝] 用户未批准此次写入')
  })
})
