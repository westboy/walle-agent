import { defineStore } from 'pinia'
import { shallowReactive } from 'vue'
import { ChatService, type MessageProgressDTO, type ProgressPartDTO, type StreamEvent } from '@/api'

export interface ProgressSource {
  conversationId: string
  runId: string
  messageId: string
}

export interface MessageProgressView {
  parts: ProgressPartDTO[]
}

interface DeltaChunk {
  offset: number
  text: string
  bytes: Uint8Array
}

interface PendingSegment {
  sequence: number
  chunks: Map<number, DeltaChunk>
}

interface Entry {
  source: ProgressSource
  version: number
  revision: number
  requestedRevision: number
  parts: ProgressPartDTO[]
  segments: Map<string, PendingSegment>
  terminal: boolean
  refreshing: boolean
  refreshTimer?: number
  recoveryAttempts: number
  refreshAgain: boolean
  hasGap: boolean
}

const encoder = new TextEncoder()
const decoder = new TextDecoder('utf-8', { fatal: true })
const maxPendingChunks = 1_024

function hasIdentity(source: ProgressSource): boolean {
  return !!(source.conversationId && source.runId && source.messageId)
}

function sameSource(left: ProgressSource, right: ProgressSource): boolean {
  return left.messageId === right.messageId && left.conversationId === right.conversationId && left.runId === right.runId
}

export const useMessageProgressStore = defineStore('messageProgress', () => {
  const views = shallowReactive(new Map<string, MessageProgressView>())
  const entries = new Map<string, Entry>()
  const dirtyFrames = new Set<Entry>()
  let frameId: number | undefined

  function getOrCreate(source: ProgressSource): Entry | undefined {
    if (!hasIdentity(source)) return undefined
    const existing = entries.get(source.messageId)
    if (existing) return sameSource(existing.source, source) ? existing : undefined
    const entry: Entry = {
      source: { conversationId: source.conversationId, runId: source.runId, messageId: source.messageId },
      version: 0, revision: -1, requestedRevision: 0, parts: [], segments: new Map(), terminal: false,
      refreshing: false, recoveryAttempts: 0, refreshAgain: false, hasGap: false,
    }
    entries.set(source.messageId, entry)
    return entry
  }

  function view(source: ProgressSource): MessageProgressView | undefined {
    const current = views.get(source.messageId)
    const entry = entries.get(source.messageId)
    return entry && sameSource(entry.source, source) ? current : undefined
  }

  function ingest(source: ProgressSource, snapshot: MessageProgressDTO | null | undefined, terminal = false): void {
    if (!snapshot || !sameSource(source, snapshot) || snapshot.version < 1 || !Number.isSafeInteger(snapshot.revision)) return
    const entry = getOrCreate(source)
    if (!entry) return
    const finalized = 'finalized' in snapshot ? snapshot.finalized === true : terminal
    const ended = finalized && snapshot.revision >= Math.max(entry.revision, entry.requestedRevision)
    if (snapshot.revision > entry.revision) {
      const previousParts = new Map(entry.parts.map((part) => [part.id, part]))
      entry.version = snapshot.version
      entry.revision = snapshot.revision
      entry.parts = [...(snapshot.parts ?? [])].sort((a, b) => a.ordinal - b.ordinal).map((part) => {
        const previous = previousParts.get(part.id)
        // 同一修订的段保留引用，已封存 Markdown 和未变化的工具批次无需更新。
        return previous?.revision === part.revision && previous.sealed === part.sealed ? previous : part
      })
      entry.recoveryAttempts = 0
    }
    if (ended) {
      entry.terminal = true
      entry.segments.clear()
    }
    publish(entry)
  }

  function changed(event: StreamEvent): void {
    const revision = event.payload?.revision
    if (!Number.isSafeInteger(revision) || revision < 1) return
    const entry = getOrCreate(event)
    if (!entry || revision <= Math.max(entry.requestedRevision, entry.revision)) return
    entry.requestedRevision = revision
    entry.recoveryAttempts = 0
    publish(entry)
  }

  function delta(event: StreamEvent): void {
    const { segmentId, text, offset = 0 } = event.payload ?? {}
    if (typeof segmentId !== 'string' || !segmentId || typeof text !== 'string' || !text ||
        !Number.isSafeInteger(offset) || offset < 0) return
    const entry = getOrCreate(event)
    if (!entry || entry.terminal) return
    const persisted = entry.parts.find((part) => part.id === segmentId)
    if (persisted?.sealed) return
    const bytes = encoder.encode(text)
    if (offset + bytes.length <= (persisted?.committedLength ?? 0)) return
    let segment = entry.segments.get(segmentId)
    if (!segment) entry.segments.set(segmentId, segment = { sequence: event.seq, chunks: new Map() })
    segment.sequence = Math.min(segment.sequence, event.seq)
    const duplicate = segment.chunks.get(offset)
    if (duplicate) {
      if (duplicate.text !== text) scheduleRefresh(entry)
      return
    }
    if (segment.chunks.size >= maxPendingChunks) {
      scheduleRefresh(entry)
      return
    }
    segment.chunks.set(offset, { offset, text, bytes })
    entry.recoveryAttempts = 0
    scheduleFrame(entry)
  }

  function scheduleFrame(entry: Entry): void {
    dirtyFrames.add(entry)
    if (frameId !== undefined) return
    frameId = requestAnimationFrame(() => {
      frameId = undefined
      for (const dirty of dirtyFrames) publish(dirty)
      dirtyFrames.clear()
    })
  }

  function appendSuffix(
    segment: PendingSegment, start: number,
  ): { suffix: string; hasGap: boolean } {
    let end = start
    let suffix = ''
    const chunks = [...segment.chunks.values()].sort((a, b) => a.offset - b.offset)
    for (const chunk of chunks) {
      if (chunk.offset + chunk.bytes.length <= start) {
        segment.chunks.delete(chunk.offset)
        continue
      }
      if (chunk.offset > end) return { suffix, hasGap: true }
      if (chunk.offset + chunk.bytes.length <= end) continue
      try {
        suffix += chunk.offset === end ? chunk.text : decoder.decode(chunk.bytes.subarray(end - chunk.offset))
      } catch {
        return { suffix, hasGap: true }
      }
      end = chunk.offset + chunk.bytes.length
    }
    return { suffix, hasGap: false }
  }

  function publish(entry: Entry): void {
    let hasGap = false
    const known = new Set<string>()
    const parts = entry.parts.map((part) => {
      known.add(part.id)
      const segment = entry.segments.get(part.id)
      if (!segment) return part
      if (part.sealed) {
        entry.segments.delete(part.id)
        return part
      }
      const { suffix, hasGap: gap } = appendSuffix(segment, part.committedLength)
      hasGap ||= gap
      return suffix ? { ...part, text: part.text + suffix } : part
    })
    const unplaced = [...entry.segments].filter(([id]) => !known.has(id)).sort(([, a], [, b]) => a.sequence - b.sequence)
    // 首段可先显示连续正文。已有正文或工具后，新片段须等持久化位置，避免越过尚未同步的批次。
    if (!parts.length && unplaced.length > 0 && entry.requestedRevision <= Math.max(0, entry.revision)) {
      const [id, segment] = unplaced[0]
      const { suffix, hasGap: gap } = appendSuffix(segment, 0)
      hasGap ||= gap || unplaced.length > 1
      if (suffix) {
        parts.push({
          id, kind: 'text', text: suffix, thinking: '', ordinal: 0, revision: 0,
          committedLength: 0, sealed: false, breakBefore: false, calls: [],
        })
      }
    } else {
      hasGap ||= unplaced.length > 0
    }
    if (entry.version || entry.segments.size || entry.requestedRevision) views.set(entry.source.messageId, { parts })
    entry.hasGap = hasGap
    if (hasGap || entry.requestedRevision > entry.revision) scheduleRefresh(entry)
  }

  function scheduleRefresh(entry: Entry): void {
    if (entry.refreshing || entry.refreshTimer !== undefined || entry.recoveryAttempts >= 3) return
    entry.refreshTimer = window.setTimeout(() => {
      entry.refreshTimer = undefined
      void refresh(entry)
    }, entry.recoveryAttempts === 0 ? 45 : 180)
  }

  async function refresh(entry: Entry): Promise<void> {
    if (entries.get(entry.source.messageId) !== entry) return
    const { conversationId, runId, messageId } = entry.source
    const terminal = entry.terminal
    entry.refreshing = true
    entry.recoveryAttempts++
    try {
      const snapshot = await ChatService.GetMessageProgress(conversationId, runId, messageId)
      if (entries.get(messageId) === entry) ingest(entry.source, snapshot, terminal)
    } catch {
      // 当前可见片段保留，后续事件或重新打开会话时继续对账。
    } finally {
      entry.refreshing = false
      if (entries.get(messageId) === entry) {
        const again = entry.refreshAgain
        entry.refreshAgain = false
        if (again || entry.hasGap || entry.requestedRevision > entry.revision) scheduleRefresh(entry)
      }
    }
  }

  function finish(source: ProgressSource): void {
    const entry = entries.get(source.messageId)
    if (!entry || !sameSource(entry.source, source)) return
    entry.terminal = true
    entry.recoveryAttempts = 0
    if (entry.refreshing) entry.refreshAgain = true
    scheduleRefresh(entry)
  }

  function forgetConversation(conversationId: string): void {
    for (const [id, entry] of entries) {
      if (entry.source.conversationId !== conversationId) continue
      if (entry.refreshTimer !== undefined) window.clearTimeout(entry.refreshTimer)
      dirtyFrames.delete(entry)
      entries.delete(id)
      views.delete(id)
    }
  }

  return { view, ingest, changed, delta, finish, forgetConversation }
})
