import { describe, expect, it } from 'vitest'
import type { ConversationSummaryDTO, ConversationTaskDTO } from '@/api'
import {
  acknowledgedCompletionStorageKey,
  completionBaselineStorageKey,
  conversationCompletionBadge,
  isCompletionBadgeAcknowledged,
  isCompletionBaselineSeeded,
  markCompletionBaselineSeeded,
  readAcknowledgedCompletions,
  writeAcknowledgedCompletions,
} from './conversationCompletion'

function summary(overrides: Partial<ConversationSummaryDTO> = {}): ConversationSummaryDTO {
  return {
    id: 'conversation-1',
    latestTaskId: 'task-1',
    latestTaskStatus: 'completed',
    latestTaskRevision: 4,
    ...overrides,
  } as ConversationSummaryDTO
}

function task(overrides: Partial<ConversationTaskDTO> = {}): ConversationTaskDTO {
  return {
    id: 'task-1',
    conversationId: 'conversation-1',
    status: 'completed',
    revision: 4,
    ...overrides,
  } as ConversationTaskDTO
}

describe('conversation completion badge', () => {
  it('uses the latest completed task summary as the acknowledgement token', () => {
    expect(conversationCompletionBadge(summary())).toEqual({
      taskId: 'task-1', revision: 4, token: 'task-1:4',
    })
  })

  it('does not show a completion badge for a non-completed latest task', () => {
    expect(conversationCompletionBadge(summary({ latestTaskStatus: 'running' }))).toBeNull()
    expect(conversationCompletionBadge(summary({ latestTaskId: '' }))).toBeNull()
  })

  it('prefers the live task list over the startup summary', () => {
    expect(conversationCompletionBadge(summary(), [task({ status: 'running', revision: 5 })])).toBeNull()
    expect(conversationCompletionBadge(summary({ latestTaskStatus: 'running' }), [task()])).toEqual({
      taskId: 'task-1', revision: 4, token: 'task-1:4',
    })
  })

  it('does not let a stale task list override a newer summary', () => {
    expect(conversationCompletionBadge(
      summary({ latestTaskId: 'task-new', latestTaskStatus: 'completed', latestTaskRevision: 2 }),
      [task({ id: 'task-old', status: 'completed', revision: 229 })],
    )).toEqual({ taskId: 'task-new', revision: 2, token: 'task-new:2' })

    expect(conversationCompletionBadge(
      summary({ latestTaskStatus: 'running', latestTaskRevision: 5 }),
      [task({ status: 'completed', revision: 4 })],
    )).toBeNull()
  })

  it('uses the live task list when the summary has no task identity', () => {
    expect(conversationCompletionBadge(
      summary({ latestTaskId: '', latestTaskStatus: '', latestTaskRevision: 0 }),
      [task()],
    )).toEqual({ taskId: 'task-1', revision: 4, token: 'task-1:4' })
  })

  it('clears only the acknowledged task revision and shows the next completion again', () => {
    const first = conversationCompletionBadge(summary())!
    expect(isCompletionBadgeAcknowledged(first, first.token)).toBe(true)
    expect(isCompletionBadgeAcknowledged(first, 'task-1:3')).toBe(false)

    const next = conversationCompletionBadge(summary({ latestTaskRevision: 6 }))!
    expect(isCompletionBadgeAcknowledged(next, first.token)).toBe(false)
  })

  it('persists valid acknowledgements and ignores malformed storage', () => {
    const values = new Map<string, string>()
    const storage = {
      getItem: (key: string) => values.get(key) ?? null,
      setItem: (key: string, value: string) => { values.set(key, value) },
    }
    expect(writeAcknowledgedCompletions({ 'conversation-1': 'task-1:4' }, storage)).toBe(true)
    expect(values.get(acknowledgedCompletionStorageKey)).toBe(JSON.stringify({ 'conversation-1': 'task-1:4' }))
    expect(readAcknowledgedCompletions(storage)).toEqual({ 'conversation-1': 'task-1:4' })

    values.set(acknowledgedCompletionStorageKey, '{broken')
    expect(readAcknowledgedCompletions(storage)).toEqual({})
    values.set(acknowledgedCompletionStorageKey, JSON.stringify({ good: 'task:1', bad: 2 }))
    expect(readAcknowledgedCompletions(storage)).toEqual({ good: 'task:1' })
    expect(writeAcknowledgedCompletions({}, {
      getItem: () => null,
      setItem: () => { throw new Error('quota') },
    })).toBe(false)
  })

  it('records the one-time baseline flag and tolerates unavailable storage', () => {
    const values = new Map<string, string>()
    const storage = {
      getItem: (key: string) => values.get(key) ?? null,
      setItem: (key: string, value: string) => { values.set(key, value) },
    }
    expect(isCompletionBaselineSeeded(storage)).toBe(false)
    markCompletionBaselineSeeded(storage)
    expect(values.get(completionBaselineStorageKey)).toBe('1')
    expect(isCompletionBaselineSeeded(storage)).toBe(true)

    expect(readAcknowledgedCompletions(undefined)).toEqual({})
    expect(isCompletionBaselineSeeded(undefined)).toBe(false)
    expect(writeAcknowledgedCompletions({ 'conversation-1': 'task-1:4' }, undefined)).toBe(false)
    markCompletionBaselineSeeded(undefined)
  })
})
