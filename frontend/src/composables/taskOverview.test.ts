import { describe, expect, it } from 'vitest'
import type { ConversationTaskDTO, MessageDTO } from '@/api'
import type { SubagentState } from '@/stores/conversation'
import { taskOverviewCount, taskOverviewRunId, taskOverviewSubagents } from './taskOverview'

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
})
