import type { PartDTO } from '@/api'

export interface ModelRetryEntry {
  id: string
  attempt: number
  error: string
  code: string
}

export function parseModelRetryPayload(payload: unknown): ModelRetryEntry | null {
  if (!payload || typeof payload !== 'object') return null
  const value = payload as Record<string, unknown>
  if (typeof value.id !== 'string' || !value.id.trim()) return null
  if (!Number.isSafeInteger(value.attempt) || Number(value.attempt) < 1) return null
  if (typeof value.error !== 'string' || !value.error.trim()) return null
  return {
    id: value.id.trim(),
    attempt: Number(value.attempt),
    error: value.error.trim(),
    code: typeof value.code === 'string' ? value.code.trim() : '',
  }
}

export function modelRetryEntriesFromParts(parts: PartDTO[]): ModelRetryEntry[] {
  const entries: ModelRetryEntry[] = []
  for (const part of parts) {
    if (part.type !== 'retry') continue
    try {
      const entry = parseModelRetryPayload(JSON.parse(part.content))
      if (entry) entries.push(entry)
    } catch {
      // 历史或损坏的重试片段不影响正文与其他消息记录。
    }
  }
  return entries
}

export function mergeModelRetryEntries(...groups: readonly ModelRetryEntry[][]): ModelRetryEntry[] {
  const merged: ModelRetryEntry[] = []
  const seen = new Set<string>()
  for (const group of groups) {
    for (const entry of group) {
      if (seen.has(entry.id)) continue
      seen.add(entry.id)
      merged.push(entry)
    }
  }
  return merged
}
