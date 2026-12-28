import { createPinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { ConversationTaskDTO, MessageDTO, PlanDTO } from '@/api'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import MessageList from './MessageList.vue'
import PlanCard from './PlanCard.vue'

vi.mock('naive-ui', () => ({ useMessage: () => ({ success: vi.fn(), error: vi.fn() }) }))
vi.mock('@/api', () => ({ RunResultService: { GetRunDetail: vi.fn() } }))
vi.mock('@/composables/useMarkdown', () => ({ renderMarkdown: (text: string) => text }))
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => ({}) }))
const conversation = vi.hoisted(() => ({
  busy: false,
  contextCompressing: {} as Record<string, boolean>,
  pendingApprovals: [] as Array<Record<string, unknown>>,
}))
vi.mock('@/stores/conversation', () => ({ useConversationStore: () => ({
  get busy() { return conversation.busy },
  contextCompressing: conversation.contextCompressing,
  streaming: {}, thinking: {}, modelRetries: {}, subagents: {}, toolCalls: {},
  get pendingApprovals() { return conversation.pendingApprovals },
  showRunApproval: vi.fn(), getRunMetrics: () => null,
}) }))
vi.mock('@/stores/messageOutputs', () => ({ useMessageOutputsStore: () => ({ entries: {}, load: vi.fn(), reconcile: vi.fn(), setPinned: vi.fn(), touch: vi.fn() }) }))
vi.mock('./ExecutionTimeline.vue', () => ({ default: () => h('span', '执行记录') }))

function message(id: string, role: string, content: string, extra: Partial<MessageDTO> = {}): MessageDTO {
  return { id, role, runId: role === 'assistant' ? id : '', createdAt: '', status: 'done',
    parts: [{ seq: 1, type: 'text', content }], ...extra }
}

const draft = message('gen', 'assistant', '{"goal":"内部计划"}', { planGenerationId: 'p' })
const prompt = '请按已确认的计划实施：\n\n## 目标'
const plan: PlanDTO = {
  id: 'p', conversationId: 'c', status: 'awaiting', currentVersion: 1, generationRunId: 'gen',
  projectId: '', revision: 1, createdAt: '', updatedAt: '', runs: [],
  versions: [{ version: 1, planningRunId: 'gen', createdAt: '', workspacePath: '', workspaceMode: '',
    body: '## 目标\n\n整理项目', config: {}, baseline: {}, structured: {
    goal: '整理项目', dependencies: ['main.go'], steps: [{ title: '梳理入口' }],
  } }],
}

async function render(
  messages: MessageDTO[], plans: PlanDTO[] = [], tasks: ConversationTaskDTO[] = [],
  controls?: { clicks: Array<() => void>; label?: string; onTaskAction?: (action: string, task: ConversationTaskDTO) => void },
) {
  const root = createSSRApp({ render: () => h(MessageList, {
    messages, plans, conversationId: 'c', sending: false, onTaskAction: controls?.onTaskAction,
  }, {
    plan: ({ plan }: { plan: PlanDTO }) => h(PlanCard, { plan }),
  }) })
  const pinia = createPinia()
  root.use(pinia)
  useConversationTasksStore(pinia).lists.c = tasks
  root.component('NButton', (_, { attrs, slots }) => {
    const content = slots.default?.()
    const click = attrs.onClick
    if (typeof click === 'function' && content?.some(node => String(node.children).trim() === (controls?.label ?? '继续执行'))) {
      controls?.clicks.push(() => click())
    }
    return h('button', attrs, content)
  })
  for (const name of ['NTag', 'NPopover', 'NSelect', 'NTooltip']) {
    root.component(name, (_, { slots }) => h('span', slots.default?.()))
  }
  return renderToString(root)
}

function paused(runId: string, title: string, extra: Partial<ConversationTaskDTO> = {}): ConversationTaskDTO {
  return {
    id: 'task-' + runId, conversationId: 'c', title, objective: title + ' 详细内容',
    completionCriteria: '', source: 'chat', status: 'ready', stopReason: 'temporary_failure',
    revision: 1, activeRunId: '', lastRunId: runId, planId: '', goalId: '', checkpointSummary: '',
    progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
    recovery: { kind: 'continue_work', reasonCode: 'internal', primaryAction: 'continue',
      secondaryActions: [], allowedActions: ['continue', 'view_run'] },
    workItems: [], operations: [], ...extra,
  }
}

describe('对话中的任务恢复入口', () => {
  it('只将后台生成的续作指令显示为系统提示，保留用户输入的继续', async () => {
    const html = await render([
      message('u', 'user', '继续'),
      message('a', 'assistant', '处理中'),
      message('auto', 'user', '继续', { autoContinuation: true }),
      message('b', 'assistant', '已处理'),
    ])
    expect(html).toMatch(/class="auto-continuation"[^>]*>自动续作</)
    expect(html.match(/class="bubble"[^>]*>继续</g)).toHaveLength(1)
  })

  it('在助手消息中显示临时上下文压缩状态，不新增续作消息', async () => {
    vi.stubGlobal('window', { setInterval: vi.fn(), clearInterval: vi.fn() })
    conversation.contextCompressing.a = true
    try {
      const html = await render([message('a', 'assistant', '', { status: 'streaming' })])
      expect(html).toContain('正在整理上下文…')
      expect(html).not.toContain('自动续作')
    } finally {
      delete conversation.contextCompressing.a
      vi.unstubAllGlobals()
    }
  })

  it.each([
    ['iteration_limit', '本轮已达到执行上限。'],
    ['no_progress', '模型或工具执行没有新的进展，已暂停任务。'],
  ])('将 %s 显示为可继续的暂停，旧轮次不再保留操作', async (code, reason) => {
    const attempt = message('a', 'assistant', '', { status: 'error', failureCode: code })
    const task = paused('a', '补齐测试', { stopReason: code })
    task.recovery.reasonCode = code
    const html = await render([attempt], [], [task])
    expect(html).toContain('已暂停')
    expect(html.split(reason)).toHaveLength(2)
    expect(html.split('继续执行')).toHaveLength(2)
    expect(html).not.toContain('执行失败')
    expect(html).not.toContain('error-box')
    expect(html).not.toContain('诊断编号')
    const history = await render([attempt, message('b', 'assistant', '已完成')])
    expect(history).toContain(reason)
    expect(history).not.toContain('继续执行')
    expect(history).not.toContain('执行失败')
  })

  it('清单完成后使用整理并完成，不要求用户确认结果', async () => {
    const clicks: Array<() => void> = []
    const onTaskAction = vi.fn()
    const task = paused('a', '整理项目', {
      progress: { total: 3, completed: 3, inProgress: 0, pending: 0, needsReview: 0 },
      recovery: { kind: 'finish_result', reasonCode: '', primaryAction: 'continue',
        secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'] },
    })
    const html = await render([message('a', 'assistant', '已整理')], [], [task], {
      clicks, label: '整理并完成', onTaskAction,
    })
    expect(html).toContain('待完成')
    expect(html).toContain('所有工作项已完成。walle 会核对结果并生成总结，然后完成任务。')
    expect(html).toContain('整理并完成')
    expect(html).not.toContain('继续执行')
    expect(html).not.toContain('确认')
    expect(clicks).toHaveLength(1)
    clicks[0]()
    expect(onTaskAction).toHaveBeenCalledWith('continue', expect.objectContaining({ id: 'task-a' }))
  })

  it('复制完整诊断编号和已知错误码，不带提示词、旧错误或未知文本', async () => {
    const clicks: Array<() => void> = []
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    try {
      const first = 'run-d2ad9d27-0be8-4c06-a38c-c710a3356028'
      await render([
        message('q', 'user', 'private prompt'),
        message(first, 'assistant', '', { status: 'error', failureCode: 'internal' }),
        message('other', 'assistant', '', { status: 'error', failureCode: 'untrusted text' }),
      ], [], [], { clicks, label: '复制诊断信息' })
      expect(clicks).toHaveLength(2)
      for (const click of clicks) await click()
      expect(writeText).toHaveBeenNthCalledWith(1, 'run_id=' + first + '\nfailure_code=internal')
      expect(writeText).toHaveBeenNthCalledWith(2, 'run_id=other')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('失败详情使用持久错误码和本轮编号，屏蔽旧错误片段并保留继续操作', async () => {
    const id = 'run-d2ad9d27-0be8-4c06-a38c-c710a3356028'
    const html = await render([message(id, 'assistant', '', {
      status: 'error', failureCode: 'internal',
      parts: [{ seq: 1, type: 'error', content: 'PRIVATE upstream request' }],
    })], [], [paused(id, '日志测试')])
    expect(html).toContain('诊断编号')
    expect(html).toContain('internal')
    expect(html).toContain('复制诊断信息')
    expect(html).toContain('继续执行')
    expect(html).not.toContain('PRIVATE')
    expect(html).not.toContain('生成失败')
  })

  it('没有编号和错误码的历史失败消息不展示空的技术详情', async () => {
    const html = await render([message('legacy', 'assistant', '', { runId: '', status: 'error' })])
    expect(html).toContain('执行失败')
    expect(html).not.toContain('技术详情')
  })

  it('两次暂停分别跟随原回复，失败提示与继续按钮合并，不重复请求或日志', async () => {
    const html = await render([
      message('a', 'assistant', '第一轮'), message('q', 'user', '新问题'),
      message('b', 'assistant', '', { status: 'error', failureCode: 'internal' }),
    ], [], [paused('b', '原始日志 failure_code=internal'), paused('a', '之前的问题')])
    const [first, second] = html.split('data-message-id="q"')
    expect(first).toContain('data-task-id="task-a"')
    expect(second).toContain('data-task-id="task-b"')
    expect(second.split('本轮执行遇到未预期的错误')).toHaveLength(2)
    expect(second.indexOf('data-task-id="task-b"')).toBeLessThan(second.indexOf('class="message-actions"'))
    expect(html.match(/<button[^>]*>继续执行<\/button>/g)).toHaveLength(2)
    expect(html).not.toContain('之前的问题')
    expect(html).not.toContain('原始日志')
    expect(html).not.toContain('详细内容')
  })

  it('按回复顺序点击继续时传回各自的任务，即使任务列表是倒序', async () => {
    const clicks: Array<() => void> = []
    const onTaskAction = vi.fn()
    await render([
      message('a', 'assistant', '第一轮'), message('b', 'assistant', '', { status: 'error' }),
    ], [], [paused('b', '第二项'), paused('a', '第一项')], { clicks, onTaskAction })
    expect(clicks).toHaveLength(2)
    for (const click of clicks) click()
    expect(onTaskAction).toHaveBeenNthCalledWith(1, 'continue', expect.objectContaining({ id: 'task-a' }))
    expect(onTaskAction).toHaveBeenNthCalledWith(2, 'continue', expect.objectContaining({ id: 'task-b' }))
  })

  it('会话忙碌时禁用已关联和历史任务的继续入口，保留配置入口，空闲后恢复', async () => {
    const messages = [message('a', 'assistant', '第一轮')]
    const tasks = [paused('a', '第一项'), paused('old', '历史任务'), paused('config', '配置检查', {
      recovery: { kind: 'fix_configuration', reasonCode: 'provider_quota', primaryAction: 'open_settings',
        secondaryActions: [], allowedActions: ['open_settings'] },
    })]
    const disabledContinue = /<button[^>]* disabled[^>]*>继续执行<\/button>/g
    conversation.busy = true
    try {
      const html = await render(messages, [], tasks)
      expect(html.match(disabledContinue)).toHaveLength(2)
      expect(html).toContain('检查模型配置')
      expect(html).not.toMatch(/<button[^>]* disabled[^>]*>检查模型配置/)
    } finally {
      conversation.busy = false
    }
    const idle = await render(messages, [], tasks)
    expect(idle.match(/<button[^>]*>继续执行<\/button>/g)).toHaveLength(2)
    expect(idle).not.toMatch(disabledContinue)
  })

  it('只在最后一次执行展示，跳过正在生成、已结束、计划、目标和其他会话的任务', async () => {
    const tasks = [
      paused('b', '续作'), paused('stream', '生成中'), paused('done', '已完成', { status: 'completed' }),
      paused('plan', '计划', { planId: 'p' }), paused('goal', '目标', { goalId: 'g' }),
      paused('other', '外部', { conversationId: 'other' }),
    ]
    vi.stubGlobal('window', { setInterval: vi.fn() })
    try {
      const html = await render([message('a', 'assistant', '旧回复'), message('b', 'assistant', '续作回复'),
        message('stream', 'assistant', '', { status: 'streaming' })], [], tasks)
      expect(html.match(/data-task-id=/g)).toHaveLength(1)
      expect(html.indexOf('data-task-id="task-b"')).toBeGreaterThan(html.indexOf('续作回复'))
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('找不到来源的历史任务保留可展开入口，不误挂到最新回复', async () => {
    const html = await render([message('a', 'assistant', '普通回复')], [], [paused('legacy', '历史任务')])
    expect(html).toContain('其他待处理任务')
    expect(html).toContain('data-task-id="task-legacy"')
    expect(html).toContain('历史任务')
    expect(html).not.toContain('详细内容')
  })

  it('保留操作核验与配置入口，不给受阻任务添加继续按钮或重复报错', async () => {
    const review = paused('a', '操作检查', {
      status: 'needs_review',
      recovery: { kind: 'review_operations', reasonCode: 'unknown_effect', primaryAction: 'review',
        secondaryActions: [], allowedActions: ['review'] },
      operations: [{ id: 'op', runId: 'a', tool: 'file_write', scope: 'report.md', evidence: '等待核对',
        status: 'unknown', retryOf: '', acceptedFailure: false, superseded: false, evidenceStale: false, reviewRequired: true, awaitingVerification: false }],
    })
    const config = paused('b', '配置检查', {
      recovery: { kind: 'fix_configuration', reasonCode: 'provider_quota', primaryAction: 'open_settings',
        secondaryActions: [], allowedActions: ['open_settings'] },
    })
    const html = await render([message('a', 'assistant', '写入中断'),
      message('b', 'assistant', '', { status: 'error', failureCode: 'provider_quota' })], [], [review, config])
    expect(html).toContain('report.md')
    expect(html).toContain('已生效')
    expect(html).toContain('未生效')
    expect(html).toContain('允许重试')
    expect(html).toContain('检查模型配置')
    expect(html.match(/模型账户余额或可用额度不足/g)).toHaveLength(1)
    expect(html).not.toContain('继续执行')
  })

  it('非熔断内部执行失败恢复完整错误诊断，同时只提供诊断和补充入口', async () => {
    const task = paused('a', '内部失败', {
      status: 'ready', stopReason: 'temporary_failure',
      recovery: { kind: 'inspect_failure', reasonCode: 'internal', primaryAction: 'view_run',
        secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'] },
    })
    const html = await render([
      message('a', 'assistant', '', { status: 'error', failureCode: 'internal' }),
    ], [], [task])
    expect(html).toContain('查看执行')
    expect(html).toContain('补充信息')
    expect(html).toContain('error-box')
    expect(html).toContain('本轮执行遇到未预期的错误')
    expect(html.split('本轮执行遇到未预期的错误')).toHaveLength(2)
    expect(html).not.toContain('error-heading')
    expect(html).not.toContain('执行失败')
    expect(html).toContain('技术详情')
    expect(html).not.toContain('继续执行')
    expect(html).not.toContain('允许重试')
  })

  it('非熔断用量持久化失败只显示一份说明并保留诊断代码', async () => {
    const task = paused('a', '用量失败', {
      status: 'ready', stopReason: 'temporary_failure',
      recovery: { kind: 'inspect_failure', reasonCode: 'usage_persistence', primaryAction: 'view_run',
        secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'] },
    })
    const html = await render([
      message('a', 'assistant', '', { status: 'error', failureCode: 'usage_persistence' }),
    ], [], [task])
    expect(html).toContain('usage_persistence')
    expect(html).toContain('无法保存本轮模型用量记录')
    expect(html).not.toContain('计量')
    expect(html).not.toContain('error-heading')
    expect(html).toContain('error-box')
    expect(html).toContain('技术详情')
    expect(html).toContain('查看执行')
    expect(html).toContain('补充信息')
    expect(html).not.toContain('继续执行')
    expect(html).not.toContain('允许重试')
  })

  it('审批入口在消息级可见、使用中文工具名且不随执行块折叠消失', async () => {
    conversation.pendingApprovals = [{
      toolCallId: 'tc-1', conversationId: 'c', runId: 'a', toolName: 'file_write',
      progressBatchId: 'batch-1', progressCallId: 'tc-1',
    }]
    try {
      const html = await render([
        message('a', 'assistant', '等待审批内容', { status: 'done' }),
      ])
      expect(html).toContain('查看审批 · 修改文件')
      expect(html).not.toContain('查看审批 · file_write')
    } finally {
      conversation.pendingApprovals = []
    }
  })

  it('上下文超出限制显示为暂停说明，不顶执行失败红框', async () => {
    const code = 'context_window_exceeded'
    const attempt = message('a', 'assistant', '', { status: 'error', failureCode: code })
    const task = paused('a', '长上下文任务', { stopReason: 'temporary_failure' })
    task.recovery.reasonCode = code
    const html = await render([attempt], [], [task])
    expect(html).toContain('内容超出模型的上下文限制')
    expect(html).not.toContain('执行失败')
    expect(html).not.toContain('error-box')
  })

  it('真熔断只显示一条轻量暂停提示，任务推进到新 Run 后旧回复不再重复挂载任务卡', async () => {
    const task = paused('a', '熔断任务', {
      status: 'ready', stopReason: 'no_progress',
      recovery: { kind: 'inspect_failure', reasonCode: 'operation_failed_repeated', primaryAction: 'view_run',
        secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'] },
    })
    const messages = [
      message('a', 'assistant', '', { status: 'done', failureCode: '' }),
      message('b', 'assistant', '第二轮回复', { status: 'done' }),
    ]
    const firstHtml = await render(messages, [], [task])
    expect(firstHtml).toContain('同一操作连续三次失败，已暂停自动推进。')
    expect(firstHtml).not.toContain('执行失败')
    expect(firstHtml).not.toContain('error-box')
    expect(firstHtml.match(/data-task-id="task-a"/g)).toHaveLength(1)

    // 同一任务同一 lastRunId 的响应式刷新不增加卡片数。
    const refreshed = { ...task, revision: task.revision + 1 }
    const refreshedHtml = await render(messages, [], [refreshed])
    expect(refreshedHtml.match(/data-task-id="task-a"/g)).toHaveLength(1)

    // 推进到新 Run 后，旧回复不再挂当前卡，底部 unlinked 也不重复出现同一任务 ID。
    const advanced = {
      ...task, lastRunId: 'b', status: 'ready', activeRunId: '',
      recovery: { kind: 'continue_work', reasonCode: '', primaryAction: 'continue', secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'] },
    } as ConversationTaskDTO
    const advancedHtml = await render(messages, [], [advanced])
    expect(advancedHtml.match(/data-task-id="task-a"/g)).toHaveLength(1)
    expect(advancedHtml.indexOf('data-task-id="task-a"')).toBeGreaterThan(advancedHtml.indexOf('第二轮回复'))
  })

  it('已完成任务最后一次执行失败时不展示继续或重试卡片', async () => {
    const task = paused('a', '已完成', {
      status: 'completed', stopReason: '',
      recovery: { kind: 'none', reasonCode: 'internal', primaryAction: 'view_run',
        secondaryActions: [], allowedActions: ['view_run'] },
    })
    const html = await render([
      message('a', 'assistant', '', { status: 'error', failureCode: 'internal' }),
    ], [], [task])
    expect(html).not.toContain('data-task-id=')
    expect(html).not.toContain('继续执行')
    expect(html).not.toContain('允许重试')
  })
})

describe('goal turns', () => {
  it('keeps the first objective and labels only persisted system turns', async () => {
    const html = await render([
      message('goal-user-1', 'user', '整理项目并验证', { goalId: 'g', goalTurn: 1 }),
      message('goal-assistant-1', 'assistant', '第一轮结果'),
      message('goal-user-2', 'user', '【目标】整理项目并验证\n【当前进度】已完成 1 轮。', { goalId: 'g', goalTurn: 2, goalSystemTurn: true }),
      message('goal-assistant-2', 'assistant', '第二轮结果'),
    ])
    expect(html).toContain('整理项目并验证')
    expect(html).toContain('目标进度 · 第 2 轮')
    expect(html).not.toContain('【当前进度】')
  })
})

describe('会话中的计划', () => {
  it('在生成回复处显示结构化计划，确认只显示版本，保留实施结果', async () => {
    const html = await render([
      message('q', 'user', '梳理项目'), draft,
      message('confirm', 'user', prompt, { planImplementationVersion: 1 }),
      message('impl', 'assistant', '实施结果'),
    ], [{ ...plan, status: 'cancelled', generationRunId: 'impl' }])
    expect(html).toContain('执行记录')
    expect(html).toContain('梳理入口')
    expect(html).toContain('main.go')
    expect(html).toContain('确认并实施计划 v1')
    expect(html).toContain('实施结果')
    expect(html.indexOf('梳理入口')).toBeLessThan(html.indexOf('data-message-id="confirm"'))
    expect(html.indexOf('复制本轮计划 v1')).toBeGreaterThan(html.indexOf('梳理入口'))
    expect(html).not.toContain('内部计划')
    expect(html).not.toContain('## 目标')
  })
  it('计划详情晚到时不闪现协议正文，普通 Markdown 和 JSON 原样保留', async () => {
    const html = await render([draft, message('user', 'user', prompt), message('answer', 'assistant', '{"goal":"普通回答"}')])
    expect(html).not.toContain('内部计划')
    expect(html).toContain('## 目标')
    expect(html).toContain('普通回答')
  })
  it('重开包含多条计划的会话时各自保留卡片和版本归属', async () => {
    const second = message('gen2', 'assistant', '另一条计划原文', { planGenerationId: 'p2' })
    const html = await render([draft, message('request', 'user', '第二件事'), second], [
      { ...plan, id: 'p2', generationRunId: 'gen2', versions: [{ ...plan.versions[0], planningRunId: 'gen2' }] },
      { ...plan, status: 'cancelled' },
    ])
    const [before, after] = html.split('data-message-id="request"')
    expect(before).toContain('data-plan-id="p"')
    expect(after).toContain('data-plan-id="p2"')
    expect(html.match(/确认并实施</g)).toHaveLength(1)
  })
  it('细化后每条计划只展示一张卡，未收到生成消息时仍可审阅', async () => {
    const next = message('next', 'assistant', '细化原文', { planGenerationId: 'p' })
    const refined = { ...plan, generationRunId: 'next', currentVersion: 2, versions: [
      ...plan.versions, { ...plan.versions[0], version: 2, planningRunId: 'next' },
    ] }
    const html = await render([draft, message('q', 'user', '补充测试'), next], [refined])
    expect(html.match(/data-plan-id="p"/g)).toHaveLength(1)
    expect(html).toContain('已生成计划 v1')
    expect(html.indexOf('data-message-id="q"')).toBeLessThan(html.indexOf('梳理入口'))
    expect(html).not.toContain('细化原文')
    expect(await render([message('q', 'user', '开始')], [plan])).toContain('确认并实施')
  })
})
