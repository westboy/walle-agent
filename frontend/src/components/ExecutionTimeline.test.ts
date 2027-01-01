// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import type { RunEventDTO } from '@/api'
import type { SubagentState, ToolCallState } from '@/stores/conversation'
import ExecutionTimeline from './ExecutionTimeline.vue'

const apiState = vi.hoisted(() => ({ events: [] as RunEventDTO[] }))

vi.mock('@/api', () => ({
  RunResultService: { GetRunEvents: vi.fn(async () => apiState.events) },
}))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({ openSubagentDetail: vi.fn() }),
}))
vi.mock('./DiffBody.vue', () => ({
  default: (props: { file: { path: string } }) => h('div', { class: 'mock-diff', 'data-diff-path': props.file.path }, '差异正文'),
}))

describe('ExecutionTimeline 整轮状态与单步纠偏区分', () => {
  it('旧消息思考记录同样统一换行和行首空白，避免与新消息排版不一致', async () => {
    const el = await mountTimeline({
      messageStatus: 'done',
      running: false,
      thinkingText: '第一行\r\n 第二行\r\t第三行',
      toolList: [],
      subagents: [],
    })

    el.querySelector<HTMLButtonElement>('.step-toggle')?.click()
    await nextTick()
    expect(el.querySelector('.thinking-code')?.textContent).toBe('第一行\n第二行\n第三行')
  })

  let app: App | undefined
  let host: HTMLDivElement

  beforeEach(() => {
    apiState.events = []
    host = document.createElement('div')
    document.body.append(host)
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    host.remove()
  })

  async function mountTimeline(props: Record<string, unknown>): Promise<HTMLElement> {
    const mergedProps = { forceVisible: true, defaultExpanded: true, toolList: [], subagents: [], ...props }
    app = createApp({
      render: () => h(ExecutionTimeline, mergedProps as unknown as InstanceType<typeof ExecutionTimeline>['$props']),
    })
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    app.mount(host)
    for (let i = 0; i < 4; i++) {
      await Promise.resolve()
      await nextTick()
    }
    return host
  }

  it('历史时间线中的成功文件写入也直接展开本轮 diff，不展示参数和写入回执', async () => {
    const toolList: ToolCallState[] = [{
      toolCallId: 'write-1', name: 'file_write', status: 'done',
      input: { path: 'docs/history.md', content: 'new content' },
      output: '已修改 docs/history.md\n写入回执 operationId=op-history',
    }]
    const el = await mountTimeline({
      conversationId: 'conversation', runId: 'run', messageStatus: 'done', running: false, toolList, subagents: [],
    })
    el.querySelector<HTMLButtonElement>('.step-toggle')?.click()
    await nextTick()
    const detail = el.querySelector('.step-detail')
    expect(detail?.querySelector('.mock-diff')?.getAttribute('data-diff-path')).toBe('docs/history.md')
    expect(detail?.textContent).not.toContain('参数')
    expect(detail?.textContent).not.toContain('operationId')
    expect(detail?.textContent).not.toContain('new content')
  })

  it('整轮已成功结束 messageStatus=done 时，历史单工具报错不把折叠标题染成「执行失败」', async () => {
    const toolList: ToolCallState[] = [
      { toolCallId: 't1', name: 'unknown_tool', input: {}, status: 'error', output: 'tool not found' } as ToolCallState,
    ]
    const el = await mountTimeline({ messageStatus: 'done', running: false, toolList, subagents: [] })

    expect(el.querySelector('.summary-title')?.textContent).toBe('已完成')
    expect(el.querySelector('.summary-status')?.classList.contains('error')).toBe(false)
    expect(el.querySelector('.summary-status')?.classList.contains('done')).toBe(true)

    const badge = el.querySelector('.summary-note')
    expect(badge?.textContent).toContain('过程中 1 项未成功')
    expect(el.querySelector('.summary-failure')).toBeNull()
    expect(el.querySelector('.step-state.error')?.textContent).toBe('失败')
  })

  it('整轮 messageStatus=error 时仍显示「执行失败」与失败徽标', async () => {
    const toolList: ToolCallState[] = [
      { toolCallId: 't1', name: 'shell_exec', input: {}, status: 'error', error: 'exit 1' } as ToolCallState,
    ]
    const el = await mountTimeline({ messageStatus: 'error', running: false, toolList, subagents: [] })
    expect(el.querySelector('.summary-title')?.textContent).toBe('执行失败')
    expect(el.querySelector('.summary-failure')?.textContent).toContain('1 项失败')
  })

  it('子任务未完成显示「未完成」步骤标识，并在折叠摘要中计入局部未成功项', async () => {
    const subagents = [
      { childRunId: 'child-1', childConversationId: 'c-1', brief: '子任务 A', status: 'failed', summary: '子任务未完成：模型超时' },
    ] as SubagentState[]
    const el = await mountTimeline({ messageStatus: 'done', running: false, toolList: [], subagents })
    expect(el.querySelector('.summary-title')?.textContent).toBe('已完成')
    expect(el.querySelector('.summary-note')?.textContent).toContain('过程中 1 项未成功')
    expect(el.querySelector('.summary-failure')).toBeNull()
    const stateEl = el.querySelector('.step-state')
    expect(stateEl?.textContent).toBe('未完成')
    expect(stateEl?.classList.contains('incomplete')).toBe(true)
  })

  it('历史子任务按父调用锚点与 batchIndex 归位，不再统一拼在工具末尾', async () => {
    apiState.events = [
      { type: 'tool_call', payload: { internalCallId: 'call-batch', name: 'task_batch', status: 'done' } },
      {
        type: 'subagent_start',
        payload: {
          childRunId: 'child-b', childConversationId: 'c-b', brief: '任务B',
          progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 1,
        },
      },
      {
        type: 'subagent_start',
        payload: {
          childRunId: 'child-a', childConversationId: 'c-a', brief: '任务A',
          progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 0,
        },
      },
    ] as unknown as RunEventDTO[]

    const el = await mountTimeline({
      conversationId: 'parent-c', runId: 'parent-run', allowHistory: true,
      messageStatus: 'done', running: false, toolList: [], subagents: [], pollWhileRunning: false,
    })

    expect([...el.querySelectorAll('.step-title')].map((node) => node.textContent)).toEqual([
      '批量执行子任务', '任务A', '任务B',
    ])
  })

  it('合并部分实时子任务与历史子任务，不用实时列表遮蔽更完整的历史', async () => {
    apiState.events = [
      { type: 'subagent_start', payload: { childRunId: 'child-history', childConversationId: 'c-history', brief: '历史子任务' } },
      { type: 'subagent_end', payload: { childRunId: 'child-history', status: 'done', summary: '历史完成' } },
    ] as unknown as RunEventDTO[]
    const live = [{
      childRunId: 'child-live', childConversationId: 'c-live', brief: '实时子任务', status: 'running',
    }] as SubagentState[]
    const el = await mountTimeline({
      conversationId: 'parent-c', runId: 'parent-run', allowHistory: true,
      messageStatus: 'done', running: false, toolList: [], subagents: live, pollWhileRunning: false,
    })

    expect([...el.querySelectorAll('.step-title')].map((node) => node.textContent)).toEqual(['历史子任务', '实时子任务'])
  })

  it('工具失败与子任务失败合并计入折叠摘要，不重复计数', async () => {
    const toolList: ToolCallState[] = [
      { toolCallId: 't1', name: 'shell_exec', input: {}, status: 'error', error: 'exit 1' } as ToolCallState,
    ]
    const subagents = [
      { childRunId: 'child-1', childConversationId: 'c-1', brief: '子任务 A', status: 'failed', summary: '子任务未完成：模型超时' },
      { childRunId: 'child-2', childConversationId: 'c-2', brief: '子任务 B', status: 'done', summary: '完成' },
    ] as SubagentState[]
    const el = await mountTimeline({ messageStatus: 'done', running: false, toolList, subagents })
    expect(el.querySelector('.summary-title')?.textContent).toBe('已完成')
    expect(el.querySelector('.summary-note')?.textContent).toContain('过程中 2 项未成功')
    expect(el.querySelector('.summary-failure')).toBeNull()
  })

  it('历史事件恢复 subagent_end 时按 payload.status 置失败并净化摘要，不误染父轮标题', async () => {
    apiState.events = [
      { type: 'subagent_start', payload: { childRunId: 'child-h1', childConversationId: 'c-h1', brief: '历史子任务' } },
      {
        type: 'subagent_end',
        payload: {
          childRunId: 'child-h1',
          status: 'cancelled',
          summary: '【Worktree（b）】ID: wt-h1\ndiff --git a b\n+1\n\n做到一半\n\n[子任务未正常完成：用户取消；以上为该子任务已产生的文本与执行记录，请核对后继续，不要盲目原样重放]',
        },
      },
    ] as unknown as RunEventDTO[]

    const el = await mountTimeline({
      conversationId: 'parent-c', runId: 'parent-run', allowHistory: true,
      messageStatus: 'done', running: false, toolList: [], subagents: [], pollWhileRunning: false,
    })
    expect(el.querySelector('.summary-title')?.textContent).toBe('已完成')
    expect(el.querySelector('.summary-note')?.textContent).toContain('过程中 1 项未成功')
    expect(el.querySelector('.summary-failure')).toBeNull()
    expect(el.querySelector('.step-state')?.textContent).toBe('未完成')

    const stepButton = el.querySelector<HTMLButtonElement>('.step-toggle')
    stepButton?.click()
    await nextTick()
    const detailText = el.querySelector('.step-detail')?.textContent ?? ''
    expect(detailText).toContain('做到一半')
    expect(detailText).toContain('子任务未完成：用户取消')
    expect(detailText).not.toContain('wt-h1')
    expect(detailText).not.toContain('diff --git')
    expect(detailText).not.toContain('不要盲目原样重放')
  })

  it('旧消息思考记录超出固定高度且未滚到底部时显示底部遮罩', async () => {
    vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.classList.contains('thinking-code') ? 600 : 0
    })
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.classList.contains('thinking-code') ? 240 : 0
    })
    try {
      const el = await mountTimeline({
        messageStatus: 'done', running: false, thinkingText: '第一行\n第二行', toolList: [], subagents: [],
      })
      el.querySelector<HTMLButtonElement>('.step-toggle')?.click()
      await nextTick()
      const pre = el.querySelector<HTMLPreElement>('.thinking-code')
      if (!pre) throw new Error('思考正文未渲染')
      pre.scrollTop = 0
      pre.dispatchEvent(new Event('scroll'))
      await nextTick()

      expect(el.querySelector('.thinking-body')?.classList.contains('has-bottom-fade')).toBe(true)
    } finally {
      vi.restoreAllMocks()
    }
  })
})
