import { describe, expect, it } from 'vitest'
import type { PartDTO } from '@/api'
import { mergeModelRetryEntries, modelRetryEntriesFromParts, parseModelRetryPayload } from './modelRetry'

describe('model retry presentation', () => {
  it('parses retry payloads without inventing missing fields', () => {
    expect(parseModelRetryPayload({ id: 'retry-1', attempt: 1, error: 'Connection error.', code: 'provider_network' }))
      .toEqual({ id: 'retry-1', attempt: 1, error: 'Connection error.', code: 'provider_network' })
    expect(parseModelRetryPayload({ id: '', attempt: 0, error: '' })).toBeNull()
    expect(parseModelRetryPayload(null)).toBeNull()
  })

  it('restores retry records from message parts and ignores damaged parts', () => {
    const parts = [
      { seq: 1, type: 'retry', content: JSON.stringify({ id: 'retry-1', attempt: 1, error: 'Connection error.', code: 'provider_network' }) },
      { seq: 2, type: 'text', content: '正文' },
      { seq: 3, type: 'retry', content: '{broken' },
    ] as PartDTO[]
    expect(modelRetryEntriesFromParts(parts)).toEqual([
      { id: 'retry-1', attempt: 1, error: 'Connection error.', code: 'provider_network' },
    ])
  })

  it('merges live and restored retries by durable identity', () => {
    const first = { id: 'retry-1', attempt: 1, error: 'Connection error.', code: 'provider_network' }
    const second = { id: 'retry-2', attempt: 2, error: 'Connection error.', code: 'provider_network' }
    expect(mergeModelRetryEntries([first], [first, second])).toEqual([first, second])
  })
})
