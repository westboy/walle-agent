// @vitest-environment happy-dom
import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ConversationTaskDTO } from '@/api'
import TaskDecisionCard from './TaskDecisionCard.vue'

const mocks = vi.hoisted(() => ({
  error: vi.fn(),
  currentRevision: vi.fn(() => true),
  refresh: vi.fn(),
  resolveOperation: vi.fn(),
  end: vi.fn(),
}))

vi.mock('naive-ui', () => ({ useMessage: () => ({ error: mocks.error }) }))
vi.mock('@/stores/conversation', () => ({ useConversationStore: () => ({ busy: false }) }))
vi.mock('@/stores/conversationTasks', () => ({
  useConversationTasksStore: () => ({
    currentRevision: mocks.currentRevision, refresh: mocks.refresh,
    resolveOperation: mocks.resolveOperation, end: mocks.end,
  }),
}))

function makeCircuitTask(overrides: Partial<ConversationTaskDTO> = {}): ConversationTaskDTO {
  return {
    id: 'task-1', conversationId: 'conversation-1', title: '任务', objective: '目标', completionCriteria: '',
    source: 'chat', status: 'ready', stopReason: 'no_progress', revision: 1, activeRunId: '', lastRunId: 'run-1',
    planId: '', goalId: '', checkpointSummary: '',
    progress: { total: 1, completed: 0, inProgress: 1, pending: 0, needsReview: 0 },
    recovery: {
      kind: 'inspect_failure', reasonCode: 'operation_failed_repeated', primaryAction: 'view_run',
      secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'],
    },
    workItems: [], operations: [], ...overrides,
  } as ConversationTaskDTO
}

describe('TaskDecisionCard 紧凑熔断客户端交互', () => {
  let app: App<Element> | undefined
  let host: HTMLElement | undefined

  afterEach(() => {
    app?.unmount()
    host?.remove()
    app = undefined
    host = undefined
  })

  it('默认收起，点击展开；同任务同 Run 刷新保持展开，换 Run 或换任务自动收起', async () => {
    const task = ref(makeCircuitTask())
    host = document.createElement('div')
    document.body.appendChild(host)
    app = createApp({
      render: () => h(TaskDecisionCard, { task: task.value }),
    })
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    app.mount(host)
    await nextTick()

    const compact = () => host!.querySelector<HTMLButtonElement>('.decision-compact')!
    const details = () => host!.querySelector<HTMLElement>('.decision-details')!
    expect(compact().getAttribute('aria-expanded')).toBe('false')
    expect(details().style.display).toBe('none')
    expect(host!.textContent).toContain('同一操作连续三次失败，已暂停自动推进。')
    expect(host!.textContent).not.toContain('执行中断')

    compact().click()
    await nextTick()
    expect(compact().getAttribute('aria-expanded')).toBe('true')
    expect(details().style.display).not.toBe('none')
    expect(details().textContent).toContain('查看执行')
    expect(details().textContent).toContain('补充信息')
    expect(details().textContent).toContain('结束任务')

    // 同 id + 同 lastRunId，仅 revision 变化：保持用户展开选择。
    task.value = { ...task.value, revision: task.value.revision + 1 }
    await nextTick()
    expect(compact().getAttribute('aria-expanded')).toBe('true')

    // lastRunId 变化：重新收起。
    task.value = { ...task.value, lastRunId: 'run-2' }
    await nextTick()
    expect(compact().getAttribute('aria-expanded')).toBe('false')

    // 再展开后切换 task.id：也重新收起。
    compact().click()
    await nextTick()
    expect(compact().getAttribute('aria-expanded')).toBe('true')
    task.value = { ...task.value, id: 'task-2' }
    await nextTick()
    expect(compact().getAttribute('aria-expanded')).toBe('false')
  })
})

describe('TaskDecisionCard 冲突裁决交互', () => {
  let app: App<Element> | undefined
  let host: HTMLElement | undefined

  afterEach(() => {
    app?.unmount()
    host?.remove()
    app = undefined
    host = undefined
    vi.clearAllMocks()
    mocks.currentRevision.mockReturnValue(true)
  })

  function conflictTask(): ConversationTaskDTO {
    const base = makeCircuitTask()
    return {
      ...base,
      status: 'ready',
      recovery: { kind: 'review_operations', reasonCode: 'write_conflict', primaryAction: 'review', secondaryActions: [], allowedActions: ['review', 'view_run', 'end'] },
      operations: [{
        id: 'op-unverified', runId: 'run-1', tool: 'file_write', status: 'failed', scope: 'a.txt',
        evidence: '', retryOf: '', acceptedFailure: false, superseded: false, evidenceStale: false,
        reviewRequired: false, awaitingVerification: false, conflictVersion: 'unverified',
        reviewActions: ['accepted_failure'],
      }],
    } as ConversationTaskDTO
  }

  function mountCard(task: ConversationTaskDTO): void {
    host = document.createElement('div')
    document.body.appendChild(host)
    app = createApp({ render: () => h(TaskDecisionCard, { task }) })
    app.component('NButton', (_, { attrs, slots }) => h('button', attrs, slots.default?.()))
    app.mount(host)
  }

  function buttonByText(text: string): HTMLButtonElement | undefined {
    return Array.from(host!.querySelectorAll('button')).find((el) => el.textContent === text)
  }

  it('unverified 冲突的唯一非结束按钮「接受本次失败」可点击并提交裁决，不再误报状态过期', async () => {
    mocks.resolveOperation.mockResolvedValue(undefined)
    mountCard(conflictTask())
    await nextTick()

    const accept = buttonByText('接受本次失败')
    expect(accept).toBeTruthy()
    expect(buttonByText('允许智能体重试一次')).toBeUndefined()

    accept!.click()
    await nextTick()
    await Promise.resolve()

    expect(mocks.resolveOperation).toHaveBeenCalledTimes(1)
    expect(mocks.resolveOperation.mock.calls[0].slice(1, 3)).toEqual(['op-unverified', 'accepted_failure'])
    expect(mocks.error).not.toHaveBeenCalled()
  })

  it('裁决提交失败时不直出 SQL 英文原文，改弹固定中文提示', async () => {
    mocks.resolveOperation.mockRejectedValue(new Error('sql: database is locked'))
    mountCard(conflictTask())
    await nextTick()

    buttonByText('接受本次失败')!.click()
    await nextTick()
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(mocks.error).toHaveBeenCalledWith('本次处理未能提交，任务状态可能已变化，请再次点击操作。')
  })

  it('本地修订过期时给出再次点击提示并自动刷新，而不是让用户手动刷新页面', async () => {
    mocks.currentRevision.mockReturnValue(false)
    mountCard(conflictTask())
    await nextTick()

    buttonByText('接受本次失败')!.click()
    await nextTick()

    expect(mocks.resolveOperation).not.toHaveBeenCalled()
    expect(mocks.error).toHaveBeenCalledWith('任务状态刚刚更新，请再次点击操作。')
    expect(mocks.refresh).toHaveBeenCalledWith('conversation-1')
  })

  it('review_operations 底部「查看执行」按钮可点击并发出 task-action', async () => {
    const received: string[] = []
    host = document.createElement('div')
    document.body.appendChild(host)
    app = createApp({
      render: () => h(TaskDecisionCard, { task: conflictTask(), onTaskAction: (action: string) => received.push(action) }),
    })
    app.component('NButton', (_, { attrs, slots }) => h('button', attrs, slots.default?.()))
    app.mount(host)
    await nextTick()

    buttonByText('查看执行')!.click()
    expect(received).toEqual(['view_run'])
  })
})
