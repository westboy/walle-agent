import { describe, expect, it } from 'vitest'
import type { ConversationTaskDTO, MessageDTO, RunDetailDTO, RunEventDTO, RunSubagentDTO } from '@/api'
import type { SubagentState } from '@/stores/conversation'
import {
  cleanSubagentDisplaySummary,
  mergeSubagentStates,
  subagentStateFromSummary,
  subagentStatusLabel,
  taskOverviewCount,
  taskOverviewComposerLabel,
  taskOverviewCurrentActivity,
  taskOverviewElapsedLabel,
  taskOverviewResults,
  taskOverviewRunId,
  taskOverviewSubagents,
  taskOverviewSubagentsFromEvents,
  subagentMessageProjection,
  workItemDescription,
} from './taskOverview'

function makeTask(overrides: Partial<ConversationTaskDTO> = {}): ConversationTaskDTO {
  return {
    id: 'task-1',
    conversationId: 'conversation-1',
    title: '测试任务',
    objective: '完成测试',
    completionCriteria: '全部完成',
    source: 'chat',
    status: 'running',
    stopReason: '',
    revision: 1,
    activeRunId: 'run-active',
    lastRunId: 'run-last',
    planId: '',
    goalId: '',
    checkpointSummary: '',
    progress: { total: 2, completed: 1, inProgress: 1, pending: 0, needsReview: 0 },
    recovery: {
      kind: 'active',
      reasonCode: '',
      primaryAction: 'view_run',
      secondaryActions: [],
      allowedActions: ['view_run'],
    },
    workItems: [],
    operations: [],
    ...overrides,
  } as ConversationTaskDTO
}

function message(id: string, runId: string, role = 'assistant'): MessageDTO {
  return { id, role, runId, status: 'done', createdAt: '', parts: [] } as MessageDTO
}

function subagent(childRunId: string, brief: string): SubagentState {
  return { childRunId, childConversationId: `child-${childRunId}`, brief, status: 'done' }
}

function workItem(overrides: Partial<ConversationTaskDTO['workItems'][number]> = {}): ConversationTaskDTO['workItems'][number] {
  return {
    id: 'work-1',
    subject: '核对页头控件',
    description: '',
    activeForm: '正在核对页头控件',
    status: 'in_progress',
    needsReview: false,
    createdAt: '',
    updatedAt: '',
    ...overrides,
  }
}

describe('task overview projection', () => {
  it('uses the durable task count and falls back to the checklist length', () => {
    expect(taskOverviewCount(makeTask())).toBe(2)
    expect(taskOverviewCount(makeTask({ progress: undefined, workItems: [{ id: 'one' } as never, { id: 'two' } as never] }))).toBe(2)
    expect(taskOverviewCount(undefined)).toBe(0)
  })

  it('prefers the active run for the current execution summary', () => {
    expect(taskOverviewRunId(makeTask())).toBe('run-active')
    expect(taskOverviewRunId(makeTask({ activeRunId: '' }))).toBe('run-last')
    expect(taskOverviewRunId(makeTask({ activeRunId: '', lastRunId: '' }))).toBe('')
  })

  it('collects subagents only from assistant messages in the selected run', () => {
    const messages = [
      message('other-run', 'run-other'),
      message('assistant-1', 'run-active'),
      message('user-1', 'run-active', 'user'),
      message('assistant-2', 'run-active'),
    ]
    const subagents = {
      'other-run': [subagent('child-other', '其他运行')],
      'assistant-1': [subagent('child-1', '读取文件')],
      'user-1': [subagent('child-user', '不应显示')],
      'assistant-2': [subagent('child-1', '读取文件'), subagent('child-2', '运行测试')],
    }

    expect(taskOverviewSubagents(messages, subagents, 'run-active').map((item) => item.childRunId))
      .toEqual(['child-1', 'child-2'])
    expect(taskOverviewSubagents(messages, subagents, '')).toEqual([])
  })

  it('restores historical subagents without letting duplicate starts reopen finished children', () => {
    const events = [
      { type: 'subagent_start', payload: { childRunId: 'child-1', childConversationId: 'conversation-1', brief: '读取文件' } },
      { type: 'subagent_start', payload: { childRunId: 'child-2', childConversationId: 'conversation-2', brief: '运行测试' } },
      { type: 'subagent_end', payload: { childRunId: 'child-1', summary: '已读取' } },
      { type: 'subagent_start', payload: { childRunId: 'child-1', childConversationId: 'conversation-1', brief: '读取文件' } },
    ] as RunEventDTO[]
    expect(taskOverviewSubagentsFromEvents(events)).toEqual([
      { childRunId: 'child-1', childConversationId: 'conversation-1', brief: '读取文件', status: 'done', summary: '已读取' },
      { childRunId: 'child-2', childConversationId: 'conversation-2', brief: '运行测试', status: 'running' },
    ])
  })

  it('restores an end-only historical subagent instead of dropping it', () => {
    const events = [{
      type: 'subagent_end',
      payload: {
        childRunId: 'child-end-only', childConversationId: 'conversation-end-only', brief: '仅结束事件',
        status: 'failed', failureCode: 'provider_timeout', summary: '子任务未完成：等待模型回复超时，请重试。',
        progressBatchId: 'batch-1', progressCallId: 'call-task', batchIndex: 2,
      },
    }] as unknown as RunEventDTO[]
    expect(taskOverviewSubagentsFromEvents(events)).toEqual([{
      childRunId: 'child-end-only', childConversationId: 'conversation-end-only', brief: '仅结束事件',
      status: 'failed', failureCode: 'provider_timeout', summary: '子任务未完成：等待模型回复超时，请重试。',
      progressBatchId: 'batch-1', progressCallId: 'call-task', batchIndex: 2,
    }])
  })

  it('maps batch summaries and lets terminal state beat running or unknown', () => {
    const summary: RunSubagentDTO = {
      parentRunId: 'parent', childRunId: 'child-1', childConversationId: 'child-conversation',
      brief: '读取文件', status: 'done', summary: '完成摘要', progressBatchId: 'batch-1',
      progressCallId: 'call-task', batchIndex: 0,
    }
    const restored = subagentStateFromSummary(summary)
    const live = { ...restored, status: 'running' as const, summary: undefined }
    const unknown = { ...restored, status: 'unknown' as const, summary: undefined }
    expect(mergeSubagentStates([restored], [live])[0].status).toBe('done')
    expect(mergeSubagentStates([restored], [unknown])[0].status).toBe('done')
    expect(mergeSubagentStates([{ ...restored, status: 'unknown', summary: undefined }], [live])[0].status).toBe('unknown')
    expect(mergeSubagentStates([{ ...restored, progressBatchId: undefined }], [live])[0]).toMatchObject({
      status: 'done', progressBatchId: 'batch-1', progressCallId: 'call-task', batchIndex: 0,
    })
  })

  it('恢复批量子任务的父调用锚点与输入序号，并按输入顺序展示', () => {
    const events = [
      {
        type: 'subagent_start',
        payload: {
          childRunId: 'child-b', childConversationId: 'conversation-b', brief: '任务B',
          progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 1,
        },
      },
      {
        type: 'subagent_start',
        payload: {
          childRunId: 'child-a', childConversationId: 'conversation-a', brief: '任务A',
          progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 0,
        },
      },
      { type: 'subagent_end', payload: { childRunId: 'child-b', status: 'done', summary: '完成B' } },
      { type: 'subagent_end', payload: { childRunId: 'child-a', status: 'done', summary: '完成A' } },
    ] as RunEventDTO[]

    expect(taskOverviewSubagentsFromEvents(events)).toEqual([
      {
        childRunId: 'child-a', childConversationId: 'conversation-a', brief: '任务A', status: 'done', summary: '完成A',
        progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 0,
      },
      {
        childRunId: 'child-b', childConversationId: 'conversation-b', brief: '任务B', status: 'done', summary: '完成B',
        progressBatchId: 'batch-1', progressCallId: 'call-batch', batchIndex: 1,
      },
    ])
  })

  it('projects only the selected child run output and thinking', () => {
    const messages = [
      { ...message('other', 'child-other'), parts: [{ seq: 1, type: 'text', content: '其他输出' }] },
      { ...message('child', 'child-1'), parts: [
        { seq: 1, type: 'thinking', content: '思考' },
        { seq: 2, type: 'text', content: '最终输出' },
      ] },
    ] as MessageDTO[]
    expect(subagentMessageProjection(messages, 'child-1')).toEqual({
      message: messages[1], output: '最终输出', thinking: '思考',
    })
    expect(subagentMessageProjection(messages, 'missing')).toEqual({ message: undefined, output: '', thinking: '' })
  })

  it('propagates child failed status from events and does not let early text mask a later error message', () => {
    const events = [
      { type: 'subagent_start', payload: { childRunId: 'child-1', childConversationId: 'c-1', brief: '子任务' } },
      {
        type: 'subagent_end',
        payload: {
          childRunId: 'child-1',
          status: 'failed',
          summary: '【Worktree（agent/x）】ID: wt-123\ndiff --git a/a.ts b/a.ts\n+修改\n\n已分析文件\n\n[子任务未正常完成：模型请求超时；以上为该子任务已产生的文本与执行记录，请核对后继续，不要盲目原样重放]',
        },
      },
    ] as unknown as RunEventDTO[]
    const [restored] = taskOverviewSubagentsFromEvents(events)
    expect(restored.status).toBe('failed')
    expect(restored.summary).toBe('已分析文件\n\n子任务未完成：模型请求超时')
    expect(restored.summary).not.toContain('不要盲目原样重放')
    expect(restored.summary).not.toContain('wt-123')

    const messages = [
      { ...message('m1', 'child-1'), status: 'done', parts: [{ seq: 1, type: 'text', content: '早期片段' }] },
      { ...message('m2', 'child-1'), status: 'error', parts: [] },
    ] as MessageDTO[]
    const projection = subagentMessageProjection(messages, 'child-1')
    expect(projection.message?.status).toBe('error')
    expect(projection.output).toBe('早期片段')
  })

  it('cleanSubagentDisplaySummary strips legacy wrappers and provides safe fallback', () => {
    expect(cleanSubagentDisplaySummary('干净的摘要。')).toBe('干净的摘要。')
    expect(cleanSubagentDisplaySummary('【Worktree（b）】ID: id-1\n\n')).toBe('子任务执行详情可查看执行记录。')
    expect(cleanSubagentDisplaySummary('【Worktree（b）】ID: id-1\ndiff --git a b\n--- a\n+++ b\n\n正文结果')).toBe('正文结果')
    expect(subagentStatusLabel('failed')).toBe('未完成')
    expect(subagentStatusLabel('done')).toBe('已完成')
    expect(subagentStatusLabel('running')).toBe('运行中')
  })

  it('uses the committed active form for the current activity only while running', () => {
    const task = makeTask({
      workItems: [
        workItem({ id: 'done', status: 'completed', activeForm: '已完成步骤' }),
        workItem({ id: 'active', subject: '核对页头控件', activeForm: '正在核对页头控件与目录菜单' }),
      ],
    })
    expect(taskOverviewCurrentActivity(task)).toBe('正在核对页头控件与目录菜单')
    expect(taskOverviewCurrentActivity(makeTask({
      workItems: [workItem({ subject: '仅显示主题', activeForm: '' })],
    }))).toBe('仅显示主题')
    expect(taskOverviewCurrentActivity(makeTask({
      recovery: {
        kind: 'continue_work', reasonCode: 'iteration_limit', primaryAction: 'continue',
        secondaryActions: [], allowedActions: ['continue'],
      },
      workItems: [workItem({ activeForm: '暂停时的步骤' })],
    }))).toBe('')
  })

  it('keeps compact work items to one line while preserving expanded details', () => {
    const item = workItem({ description: '详细说明', activeForm: '正在核对页头控件' })
    expect(workItemDescription(item, true)).toBe('')
    expect(workItemDescription(item, false)).toBe('正在核对页头控件')
    expect(workItemDescription(workItem({ status: 'completed', description: '完成说明' }), false)).toBe('完成说明')
  })

  it('normalizes actual validations, files, and artifacts without inventing empty results', () => {
    const detail = {
      validations: [
        { id: 'validation-1', itemId: 'build', action: 'npm run build', status: 'passed', summary: '构建通过' },
        { id: 'validation-2', itemId: 'test', action: 'npm test', status: 'failed', summary: '测试失败' },
      ],
      files: [
        { workspacePath: 'F:/workspace', relativePath: 'src/main.ts', outsideWorkspace: false, source: 'file_write', createdAt: '' },
        { workspacePath: 'F:/workspace', relativePath: 'F:/outside.txt', outsideWorkspace: true, source: 'file_write', createdAt: '' },
      ],
      artifacts: [
        { artifactId: 'artifact-1', version: 2, title: '验收报告', type: 'markdown', conversationId: 'conversation-1', createdAt: '' },
      ],
    } as RunDetailDTO

    expect(taskOverviewResults(detail)).toEqual([
      {
        kind: 'validation', id: 'validation:validation-1', title: 'npm run build', status: 'passed',
        statusLabel: '已通过', tone: 'success', summary: '构建通过',
      },
      {
        kind: 'validation', id: 'validation:validation-2', title: 'npm test', status: 'failed',
        statusLabel: '失败', tone: 'danger', summary: '测试失败',
      },
      {
        kind: 'file', id: 'file:F:/workspace:src/main.ts:file_write', title: 'src/main.ts',
        path: 'src/main.ts', outsideWorkspace: false, timeLabel: '',
      },
      {
        kind: 'file', id: 'file:F:/workspace:F:/outside.txt:file_write', title: 'F:/outside.txt',
        path: 'F:/outside.txt', outsideWorkspace: true, timeLabel: '',
      },
      {
        kind: 'artifact', id: 'artifact:artifact-1:2', title: '验收报告',
        artifactId: 'artifact-1', version: 2, type: 'markdown', timeLabel: '',
      },
    ])
    expect(taskOverviewResults(null)).toEqual([])
  })

  it('shows live elapsed time while running and preserves terminal duration', () => {
    expect(taskOverviewElapsedLabel({
      source: 'chat', startedAtMs: 1_000, running: true, elapsedMs: 1_500,
    }, 4_000)).toBe('已用时 3 秒')
    expect(taskOverviewElapsedLabel({
      source: 'chat', startedAtMs: 1_000, running: true, elapsedMs: 5_000,
    }, 4_000)).toBe('已用时 5 秒')
    expect(taskOverviewElapsedLabel({
      source: 'chat', startedAtMs: 1_000, running: false, elapsedMs: 65_000,
    }, 4_000)).toBe('用时 1 分 5 秒')
    expect(taskOverviewElapsedLabel(null, 4_000)).toBe('')
  })

  it('keeps only the latest activity for an active task and hides terminal tasks', () => {
    const active = makeTask({
      status: 'running',
      activeRunId: 'run-1',
      recovery: { kind: 'active', reasonCode: '', primaryAction: 'view_run', secondaryActions: [], allowedActions: ['view_run'] },
      workItems: [workItem({ activeForm: '正在生成项目分析文档' })],
    })
    expect(taskOverviewComposerLabel(active)).toBe('正在生成项目分析文档')
    expect(taskOverviewComposerLabel(makeTask({
      status: 'running',
      activeRunId: 'run-1',
      recovery: { kind: 'active', reasonCode: '', primaryAction: 'view_run', secondaryActions: [], allowedActions: ['view_run'] },
      workItems: [],
    }))).toBe('正在执行任务')
    expect(taskOverviewComposerLabel(makeTask({ status: 'completed', activeRunId: '' }))).toBe('')
    expect(taskOverviewComposerLabel(makeTask({ status: 'ended', activeRunId: '' }))).toBe('')
  })
})
