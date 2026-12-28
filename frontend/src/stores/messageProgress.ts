import { defineStore } from 'pinia'
import { shallowReactive } from 'vue'
import { ChatService, type MessageProgressDTO, type ProgressPartDTO, type StreamEvent } from '@/api'
import { registerMemoryDiagnostics } from '../composables/memoryDiagnostics'
import { BoundedLRU, estimateProgressPartsBytes, estimateTextBytes, MEMORY_BUDGETS } from '../composables/memoryBudget'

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
  bytes: number
}

interface Entry {
  source: ProgressSource
  version: number
  revision: number
  requestedRevision: number
  parts: ProgressPartDTO[]
  partIndexes: Map<string, number>
  publishedParts: ProgressPartDTO[]
  publishedLengths: Map<string, number>
  partsBytes: number
  pendingBytes: number
  publishedExtraBytes: number
  segments: Map<string, PendingSegment>
  dirtyParts: Set<string>
  terminal: boolean
  loaded: boolean
  terminalSnapshotLoaded: boolean
  refreshing: boolean
  refreshTimer?: number
  recoveryAttempts: number
  refreshAgain: boolean
  hasGap: boolean
}

const encoder = new TextEncoder()
const decoder = new TextDecoder('utf-8', { fatal: true })
const maxPendingChunks = 1_024
const terminalCleanupDelayMs = 30_000
const maxTerminalSources = 256
const maxTrackedConversations = 256

function hasIdentity(source: ProgressSource): boolean {
  return !!(source.conversationId && source.runId && source.messageId)
}

function sameSource(left: ProgressSource, right: ProgressSource): boolean {
  return left.messageId === right.messageId && left.conversationId === right.conversationId && left.runId === right.runId
}

function chunkBytes(chunk: DeltaChunk): number {
  return 32 + estimateTextBytes(chunk.text) + chunk.bytes.byteLength
}

function entryBytes(entry: Entry): number {
  return 128 + entry.partsBytes + entry.pendingBytes + entry.publishedExtraBytes + entry.publishedLengths.size * 32
}

function publishedPartExtraBytes(entry: Entry, part: ProgressPartDTO, index: number): number {
  return entry.parts[index] === part ? 0 : estimateProgressPartsBytes([part])
}

export const useMessageProgressStore = defineStore('messageProgress', () => {
  const views = shallowReactive(new Map<string, MessageProgressView>())
  const entries = new Map<string, Entry>()
  const dirtyFrames = new Set<Entry>()
  const pinnedMessages = new Set<string>()
  const terminalTimers = new Map<string, number>()
  const terminalSources = new Map<string, ProgressSource>()
  const conversationGenerations = new Map<string, number>()
  const pendingLoads = new Map<string, { source: ProgressSource; generation: number }>()
  let frameId: number | undefined

  function clearEntryTimers(entry: Entry): void {
    if (entry.refreshTimer !== undefined) window.clearTimeout(entry.refreshTimer)
    entry.refreshTimer = undefined
    const terminalTimer = terminalTimers.get(entry.source.messageId)
    if (terminalTimer !== undefined) window.clearTimeout(terminalTimer)
    terminalTimers.delete(entry.source.messageId)
  }

  const cache = new BoundedLRU<Entry>({
    budget: MEMORY_BUDGETS.messageProgress,
    estimateBytes: entryBytes,
    onEvict: (messageId, entry) => {
      clearEntryTimers(entry)
      dirtyFrames.delete(entry)
      entries.delete(messageId)
      views.delete(messageId)
      pinnedMessages.delete(messageId)
    },
  })

  function cacheEntry(entry: Entry): boolean {
    cache.set(entry.source.messageId, entry, entryBytes(entry))
    return entries.get(entry.source.messageId) === entry
  }

  function rememberTerminal(source: ProgressSource): void {
    terminalSources.delete(source.messageId)
    terminalSources.set(source.messageId, { ...source })
    while (terminalSources.size > maxTerminalSources) {
      const oldest = terminalSources.keys().next().value
      if (oldest === undefined) break
      terminalSources.delete(oldest)
    }
  }

  function isTerminal(source: ProgressSource): boolean {
    const terminal = terminalSources.get(source.messageId)
    return !!terminal && sameSource(terminal, source)
  }

  function rebuildPartIndexes(entry: Entry): void {
    entry.partIndexes.clear()
    for (let index = 0; index < entry.parts.length; index++) {
      entry.partIndexes.set(entry.parts[index].id, index)
    }
    entry.partsBytes = estimateProgressPartsBytes(entry.parts)
  }

  function resetPublishedParts(entry: Entry): void {
    entry.publishedParts = entry.parts
    entry.publishedLengths = new Map(entry.parts.map(part => [part.id, part.committedLength]))
    entry.publishedExtraBytes = 0
    entry.dirtyParts.clear()
  }

  function pruneSegmentThrough(entry: Entry, segmentId: string, length: number): void {
    const segment = entry.segments.get(segmentId)
    if (!segment) return
    for (const chunk of segment.chunks.values()) {
      if (chunk.offset + chunk.bytes.length > length) continue
      segment.chunks.delete(chunk.offset)
      segment.bytes -= chunkBytes(chunk)
      entry.pendingBytes -= chunkBytes(chunk)
    }
  }

  function queuePublishedTail(entry: Entry, segmentId: string, offset: number, text: string): void {
    if (!text) return
    let segment = entry.segments.get(segmentId)
    if (!segment) {
      entry.segments.set(segmentId, segment = {
        sequence: entry.requestedRevision || entry.revision + 1,
        chunks: new Map(),
        bytes: 0,
      })
    }
    if (segment.chunks.has(offset)) return
    const bytes = encoder.encode(text)
    const chunk: DeltaChunk = { offset, text, bytes }
    segment.chunks.set(offset, chunk)
    segment.bytes += chunkBytes(chunk)
    entry.pendingBytes += chunkBytes(chunk)
    entry.dirtyParts.add(segmentId)
  }

  /** 快照修订可能落后于已展示尾帧；重建前把未落库部分保留为待合并增量。 */
  function mergePublishedTails(entry: Entry, nextParts: ProgressPartDTO[]): boolean {
    const nextById = new Map(nextParts.map(part => [part.id, part]))
    let preserved = false
    for (const previous of entry.publishedParts) {
      const next = nextById.get(previous.id)
      const previousLength = entry.publishedLengths.get(previous.id) ?? previous.committedLength
      if (!next) {
        queuePublishedTail(entry, previous.id, 0, previous.text)
        preserved ||= !!previous.text
        continue
      }
      if (next.sealed && previousLength <= next.committedLength) {
        removeSegment(entry, previous.id)
        continue
      }
      pruneSegmentThrough(entry, previous.id, next.committedLength)
      if (previousLength <= next.committedLength) continue
      const bytes = encoder.encode(previous.text)
      const end = Math.min(previousLength, bytes.length)
      if (end <= next.committedLength) continue
      try {
        queuePublishedTail(entry, previous.id, next.committedLength, decoder.decode(bytes.subarray(next.committedLength, end)))
        preserved = true
      } catch {
        // UTF-8 边界异常时保留原展示，等待下一次完整快照对账。
      }
    }
    return preserved
  }

  function getOrCreate(source: ProgressSource, allowTerminal = false): Entry | undefined {
    if (!hasIdentity(source) || !allowTerminal && isTerminal(source)) return undefined
    const existing = entries.get(source.messageId)
    if (existing) return sameSource(existing.source, source) ? existing : undefined
    const entry: Entry = {
      source: { conversationId: source.conversationId, runId: source.runId, messageId: source.messageId },
      version: 0, revision: -1, requestedRevision: 0, parts: [], partIndexes: new Map(), publishedParts: [],
      publishedLengths: new Map(), partsBytes: 0, pendingBytes: 0, publishedExtraBytes: 0, segments: new Map(), dirtyParts: new Set(), terminal: false,
      loaded: false, terminalSnapshotLoaded: false, refreshing: false, recoveryAttempts: 0, refreshAgain: false, hasGap: false,
    }
    entries.set(source.messageId, entry)
    cache.set(source.messageId, entry, entryBytes(entry), pinnedMessages.has(source.messageId))
    return entries.get(source.messageId) === entry ? entry : undefined
  }

  function view(source: ProgressSource): MessageProgressView | undefined {
    const current = views.get(source.messageId)
    const entry = entries.get(source.messageId)
    return entry && sameSource(entry.source, source) ? current : undefined
  }

  function touch(source: ProgressSource): void {
    const entry = entries.get(source.messageId)
    if (entry && sameSource(entry.source, source)) cache.touch(source.messageId)
  }

  function setPinned(messageId: string, pinned: boolean): void {
    if (pinned) pinnedMessages.add(messageId)
    else pinnedMessages.delete(messageId)
    cache.pin(messageId, pinned)
    if (!pinned) {
      const entry = entries.get(messageId)
      if (entry?.terminal) scheduleTerminalCleanup(entry)
    }
  }

  function removeSegment(entry: Entry, segmentId: string): void {
    const segment = entry.segments.get(segmentId)
    if (!segment) return
    entry.pendingBytes -= segment.bytes
    entry.segments.delete(segmentId)
  }

  function appendSuffix(
    entry: Entry, segment: PendingSegment, start: number,
  ): { suffix: string; hasGap: boolean; end: number } {
    let end = start
    let suffix = ''
    const chunks = [...segment.chunks.values()].sort((a, b) => a.offset - b.offset)
    for (const chunk of chunks) {
      if (chunk.offset + chunk.bytes.length <= start) {
        segment.chunks.delete(chunk.offset)
        segment.bytes -= chunkBytes(chunk)
        entry.pendingBytes -= chunkBytes(chunk)
        continue
      }
      if (chunk.offset > end) return { suffix, hasGap: true, end }
      if (chunk.offset + chunk.bytes.length <= end) {
        segment.chunks.delete(chunk.offset)
        segment.bytes -= chunkBytes(chunk)
        entry.pendingBytes -= chunkBytes(chunk)
        continue
      }
      try {
        suffix += chunk.offset === end ? chunk.text : decoder.decode(chunk.bytes.subarray(end - chunk.offset))
      } catch {
        return { suffix, hasGap: true, end }
      }
      end = chunk.offset + chunk.bytes.length
      segment.chunks.delete(chunk.offset)
      segment.bytes -= chunkBytes(chunk)
      entry.pendingBytes -= chunkBytes(chunk)
    }
    return { suffix, hasGap: false, end }
  }

  function commitView(entry: Entry, hasGap: boolean): void {
    if (!cacheEntry(entry)) return
    views.set(entry.source.messageId, { parts: entry.publishedParts })
    entry.hasGap = hasGap
    if (hasGap || entry.requestedRevision > entry.revision) scheduleRefresh(entry)
  }

  function publish(entry: Entry, full = false): void {
    if (entries.get(entry.source.messageId) !== entry) return
    let hasGap = false

    if (full) {
      const publishedLengths = new Map<string, number>()
      const parts = entry.parts.map((part) => {
        const segment = entry.segments.get(part.id)
        if (!segment) {
          publishedLengths.set(part.id, part.committedLength)
          return part
        }
        const { suffix, hasGap: gap, end } = appendSuffix(entry, segment, part.committedLength)
        publishedLengths.set(part.id, end)
        hasGap ||= gap
        if (!segment.chunks.size) removeSegment(entry, part.id)
        return suffix ? { ...part, text: part.text + suffix } : part
      })
      const unplaced = [...entry.segments].filter(([id]) => !entry.partIndexes.has(id))
        .sort(([, left], [, right]) => left.sequence - right.sequence)
      // 首段可先显示连续正文。已有正文或工具后，新片段须等持久化位置，避免越过尚未同步的批次。
      if (!parts.length && unplaced.length > 0 && entry.requestedRevision <= Math.max(0, entry.revision)) {
        const [id, segment] = unplaced[0]
        const { suffix, hasGap: gap, end } = appendSuffix(entry, segment, 0)
        publishedLengths.set(id, end)
        hasGap ||= gap || unplaced.length > 1
        if (suffix) {
          parts.push({
            id, kind: 'text', text: suffix, thinking: '', ordinal: 0, revision: 0,
            committedLength: 0, sealed: false, breakBefore: false, calls: [],
          })
        }
        if (!segment.chunks.size) removeSegment(entry, id)
      } else {
        hasGap ||= unplaced.length > 0
      }
      entry.publishedParts = parts
      entry.publishedLengths = publishedLengths
      entry.publishedExtraBytes = parts.reduce((total, part, index) =>
        total + publishedPartExtraBytes(entry, part, index), 0)
      entry.dirtyParts.clear()
      commitView(entry, hasGap)
      return
    }

    if (!entry.dirtyParts.size) {
      commitView(entry, entry.hasGap)
      return
    }

    const next = entry.publishedParts.slice()
    const dirty = [...entry.dirtyParts]
    const unplaced = dirty.filter(id => !entry.partIndexes.has(id))
      .sort((left, right) => (entry.segments.get(left)?.sequence ?? 0) - (entry.segments.get(right)?.sequence ?? 0))
    const unplacedSet = new Set(unplaced)

    for (const id of dirty) {
      if (unplacedSet.has(id)) continue
      const index = entry.partIndexes.get(id)
      const segment = entry.segments.get(id)
      entry.dirtyParts.delete(id)
      if (index === undefined || !segment) continue
      const part = next[index] ?? entry.parts[index]
      if (part.sealed) {
        removeSegment(entry, id)
        continue
      }
      const { suffix, hasGap: gap, end } = appendSuffix(
        entry, segment, entry.publishedLengths.get(id) ?? part.committedLength,
      )
      entry.publishedLengths.set(id, end)
      hasGap ||= gap
      const nextPart = suffix ? { ...part, text: part.text + suffix } : part
      entry.publishedExtraBytes += publishedPartExtraBytes(entry, nextPart, index) -
        publishedPartExtraBytes(entry, part, index)
      next[index] = nextPart
      if (!segment.chunks.size) removeSegment(entry, id)
    }

    for (const id of unplaced) {
      entry.dirtyParts.delete(id)
      const segment = entry.segments.get(id)
      if (!segment) continue
      const existingIndex = next.findIndex(part => part.id === id)
      if (existingIndex >= 0) {
        const part = next[existingIndex]
        const { suffix, hasGap: gap, end } = appendSuffix(
          entry, segment, entry.publishedLengths.get(id) ?? 0,
        )
        entry.publishedLengths.set(id, end)
        hasGap ||= gap
        const nextPart = suffix ? { ...part, text: part.text + suffix } : part
        entry.publishedExtraBytes += publishedPartExtraBytes(entry, nextPart, existingIndex) -
          publishedPartExtraBytes(entry, part, existingIndex)
        next[existingIndex] = nextPart
        if (!segment.chunks.size) removeSegment(entry, id)
      } else if (!next.length && entry.requestedRevision <= Math.max(0, entry.revision)) {
        const { suffix, hasGap: gap, end } = appendSuffix(entry, segment, 0)
        entry.publishedLengths.set(id, end)
        hasGap ||= gap || unplaced.length > 1
        if (suffix) {
          next.push({
            id, kind: 'text', text: suffix, thinking: '', ordinal: 0, revision: 0,
            committedLength: 0, sealed: false, breakBefore: false, calls: [],
          })
        }
        if (!segment.chunks.size) removeSegment(entry, id)
      } else {
        hasGap = true
      }
    }

    entry.publishedParts = next
    commitView(entry, hasGap)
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
    const terminal = entry.terminal || isTerminal(entry.source)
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

  function ingest(source: ProgressSource, snapshot: MessageProgressDTO | null | undefined, terminal = false): void {
    if (!snapshot || !sameSource(source, snapshot) || snapshot.version < 1 || !Number.isSafeInteger(snapshot.revision)) return
    const terminalKnown = isTerminal(source)
    const entry = getOrCreate(source, true)
    if (!entry) return
    const finalized = snapshot.finalized === true || terminal || terminalKnown
    const ended = finalized && snapshot.revision >= Math.max(entry.revision, entry.requestedRevision)
    let preservedTail = false
    if (snapshot.revision > entry.revision) {
      entry.version = snapshot.version
      entry.revision = snapshot.revision
      entry.parts = [...(snapshot.parts ?? [])].sort((a, b) => a.ordinal - b.ordinal).map((part) => {
        const previousIndex = entry.partIndexes.get(part.id)
        const previous = previousIndex === undefined ? undefined : entry.parts[previousIndex]
        // 同一修订的段保留引用，已封存 Markdown 和未变化的工具批次无需更新。
        return previous?.revision === part.revision && previous.sealed === part.sealed ? previous : part
      })
      preservedTail = mergePublishedTails(entry, entry.parts)
      rebuildPartIndexes(entry)
      entry.publishedParts = entry.parts
      entry.publishedExtraBytes = 0
      entry.loaded = true
      entry.recoveryAttempts = 0
      publish(entry, true)
    }
    if (ended) {
      rememberTerminal(source)
      entry.terminal = true
      entry.terminalSnapshotLoaded = snapshot.finalized === true
      if (!preservedTail) {
        entry.segments.clear()
        entry.pendingBytes = 0
        resetPublishedParts(entry)
        publish(entry, true)
      }
      scheduleTerminalCleanup(entry)
    }
  }

  function changed(event: StreamEvent): void {
    if (isTerminal(event)) return
    const revision = event.payload?.revision
    if (!Number.isSafeInteger(revision) || revision < 1) return
    const entry = getOrCreate(event)
    if (!entry || revision <= Math.max(entry.requestedRevision, entry.revision)) return
    entry.requestedRevision = revision
    entry.recoveryAttempts = 0
    publish(entry)
  }

  function delta(event: StreamEvent): void {
    if (isTerminal(event)) return
    const { segmentId, text, offset = 0 } = event.payload ?? {}
    if (typeof segmentId !== 'string' || !segmentId || typeof text !== 'string' || !text ||
        !Number.isSafeInteger(offset) || offset < 0) return
    const entry = getOrCreate(event)
    if (!entry || entry.terminal) return
    const persistedIndex = entry.partIndexes.get(segmentId)
    const persisted = persistedIndex === undefined ? undefined : entry.parts[persistedIndex]
    if (persisted?.sealed) return
    const bytes = encoder.encode(text)
    if (offset + bytes.length <= (persisted?.committedLength ?? 0)) return
    let segment = entry.segments.get(segmentId)
    if (!segment) {
      entry.segments.set(segmentId, segment = { sequence: event.seq, chunks: new Map(), bytes: 0 })
    }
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
    const chunk: DeltaChunk = { offset, text, bytes }
    segment.chunks.set(offset, chunk)
    segment.bytes += chunkBytes(chunk)
    entry.pendingBytes += chunkBytes(chunk)
    entry.dirtyParts.add(segmentId)
    entry.recoveryAttempts = 0
    if (!cacheEntry(entry)) return
    scheduleFrame(entry)
  }

  function scheduleTerminalCleanup(entry: Entry): void {
    if (pinnedMessages.has(entry.source.messageId) || terminalTimers.has(entry.source.messageId)) return
    terminalTimers.set(entry.source.messageId, window.setTimeout(() => {
      terminalTimers.delete(entry.source.messageId)
      if (!pinnedMessages.has(entry.source.messageId)) cache.delete(entry.source.messageId)
    }, terminalCleanupDelayMs))
  }

  function finish(source: ProgressSource): void {
    rememberTerminal(source)
    const entry = entries.get(source.messageId)
    if (!entry || !sameSource(entry.source, source)) return
    entry.terminal = true
    entry.recoveryAttempts = 0
    if (entry.refreshing) entry.refreshAgain = true
    scheduleRefresh(entry)
    scheduleTerminalCleanup(entry)
  }

  async function ensure(source: ProgressSource): Promise<void> {
    if (!hasIdentity(source) || pendingLoads.has(source.messageId)) return
    const entry = entries.get(source.messageId)
    if (entry && sameSource(entry.source, source) && entry.loaded && !entry.hasGap &&
        entry.requestedRevision <= entry.revision &&
        (!(entry.terminal || isTerminal(source)) || entry.terminalSnapshotLoaded)) return
    const generation = conversationGenerations.get(source.conversationId) ?? 0
    const request = { source: { ...source }, generation }
    pendingLoads.set(source.messageId, request)
    try {
      const snapshot = await ChatService.GetMessageProgress(source.conversationId, source.runId, source.messageId)
      if (conversationGenerations.get(source.conversationId) ?? 0 !== generation) return
      if (pendingLoads.get(source.messageId) !== request) return
      ingest(source, snapshot, isTerminal(source))
    } catch {
      // 历史详情加载失败不打扰用户，下次进入视口时重试。
    } finally {
      if (pendingLoads.get(source.messageId) === request) pendingLoads.delete(source.messageId)
    }
  }

  function forgetConversation(conversationId: string): void {
    conversationGenerations.set(conversationId, (conversationGenerations.get(conversationId) ?? 0) + 1)
    while (conversationGenerations.size > maxTrackedConversations) {
      const oldest = conversationGenerations.keys().next().value
      if (oldest === undefined) break
      conversationGenerations.delete(oldest)
    }
    for (const [messageId, request] of pendingLoads) {
      if (request.source.conversationId === conversationId) pendingLoads.delete(messageId)
    }
    for (const [id, entry] of entries) {
      if (entry.source.conversationId !== conversationId) continue
      cache.delete(id)
    }
  }

  registerMemoryDiagnostics('messageProgress', () => ({
    entries: entries.size,
    views: views.size,
    bytes: cache.bytes,
    evictions: cache.evictions,
    pinned: pinnedMessages.size,
    refreshTimers: [...entries.values()].filter(entry => entry.refreshTimer !== undefined).length,
    pendingLoads: pendingLoads.size,
    terminalSources: terminalSources.size,
    loaded: [...entries.values()].filter(entry => entry.loaded).length,
    terminalSnapshots: [...entries.values()].filter(entry => entry.terminalSnapshotLoaded).length,
    dirtyParts: [...entries.values()].reduce((total, entry) => total + entry.dirtyParts.size, 0),
    dirtyFrames: dirtyFrames.size,
    maxEntries: cache.budget.maxEntries,
    maxBytes: cache.budget.maxBytes,
  }))

  return { view, touch, setPinned, ingest, changed, delta, finish, forgetConversation, ensure }
})
