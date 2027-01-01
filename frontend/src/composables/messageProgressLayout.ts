import type { ProgressPartDTO } from '@/api'
import type { SubagentState, ToolCallState } from '@/stores/conversation'
import { groupProgressCallRuns, uniqueProgressCalls, type ProgressCallRow, type ProgressCallRun } from './progressTools'
import { orderSubagentsByBatchIndex } from './subagentOrder'

export type ExecutionEvent =
  | { id: string; kind: 'thinking'; text: string; running: boolean }
  | { id: string; kind: 'tools'; part: ProgressPartDTO }
  | { id: string; kind: 'subagent'; subagent: SubagentState }

export type ExecutionLayoutBlock = {
  id: string
  kind: 'execution'
  events: ExecutionEvent[]
  estimatedHeight?: number
}

export type LayoutBlock =
  | { id: string; kind: 'text'; text: string; estimatedHeight?: number }
  | ExecutionLayoutBlock

export type ProgressLayoutInput = {
  parts: ProgressPartDTO[]
  status?: string
  thinkingText?: string
  liveThinkingText?: string
  hasThinking?: boolean
  subagents?: SubagentState[]
}

type ThinkingEvent = Extract<ExecutionEvent, { kind: 'thinking' }>
type SubagentEvent = Extract<ExecutionEvent, { kind: 'subagent' }>

// 执行块内的一行渲染单元：相邻同名调用已归并成计数行，思考与子任务按调用锚点展示。
export type ExecutionDisplayItem =
  | { id: string; kind: 'thinking'; event: ThinkingEvent }
  | { id: string; kind: 'subagent'; event: SubagentEvent }
  | { id: string; kind: 'calls'; run: ProgressCallRun }

// 实时思考随模型输出轮次反复出现；使用固定 key 会抢占已落库思考块的身份。
// 绑定当前最后一个持久片段：正文之后另起的实时块用它作身份，落库时由对账沿用原 key。
export function liveThinkingBlockId(parts: ProgressPartDTO[]): string {
  return `execution:live:${parts.at(-1)?.id ?? 'thinking'}`
}

function thinkingOverlaps(previous: ThinkingEvent, next: ThinkingEvent): boolean {
  if (previous.id === next.id) return true
  const left = previous.text.trim()
  const right = next.text.trim()
  if (!left || !right) return false
  return left.startsWith(right) || right.startsWith(left)
}

function eventMatches(previous: ExecutionEvent, next: ExecutionEvent): boolean {
  if (previous.kind !== next.kind) return false
  if (previous.kind === 'tools' && next.kind === 'tools') return previous.part.id === next.part.id
  if (previous.kind === 'thinking' && next.kind === 'thinking') return thinkingOverlaps(previous, next)
  return previous.kind === 'subagent' && next.kind === 'subagent' &&
    previous.subagent.childRunId === next.subagent.childRunId
}

function blockMatches(previous: ExecutionLayoutBlock, next: ExecutionLayoutBlock): boolean {
  const previousTools = previous.events.filter((event) => event.kind === 'tools')
  const nextTools = next.events.filter((event) => event.kind === 'tools')
  // 两个块都带工具批次时，以稳定批次身份为准；思考文本偶然相似不能跨越不同批次。
  if (previousTools.length && nextTools.length) {
    return nextTools.some((event) => previousTools.some((candidate) =>
      candidate.kind === 'tools' && event.kind === 'tools' && candidate.part.id === event.part.id))
  }
  return next.events.some((event) => previous.events.some((candidate) => eventMatches(candidate, event)))
}

// 布局每次更新都会重新建块；按事件重叠把新块对回上一次的块与步骤身份。
// 实时思考落库、追加工具批次时复用同一 key，避免组件重挂载导致执行块闪动。
export function reconcileExecutionIdentity(blocks: LayoutBlock[], previous?: LayoutBlock[]): void {
  if (!previous?.length) return

  const previousByEventId = new Map<string, { index: number; block: ExecutionLayoutBlock }>()
  const previousTextIndexes = new Map<string, number[]>()
  const textPrefix = new Array<number>(previous.length + 1).fill(0)
  for (let index = 0; index < previous.length; index++) {
    const block = previous[index]
    textPrefix[index + 1] = textPrefix[index] + Number(block.kind === 'text')
    if (block.kind === 'text') {
      const indexes = previousTextIndexes.get(block.id) ?? []
      indexes.push(index)
      previousTextIndexes.set(block.id, indexes)
      continue
    }
    for (const event of block.events) previousByEventId.set(event.id, { index, block })
  }
  const hasTextBetween = (start: number, end: number): boolean => textPrefix[end] - textPrefix[start] > 0

  const matches = new Map<ExecutionLayoutBlock, ExecutionLayoutBlock>()
  let cursor = 0
  for (const block of blocks) {
    if (block.kind === 'text') {
      const boundary = (previousTextIndexes.get(block.id) ?? []).find((index) =>
        index >= cursor && !hasTextBetween(cursor, index)) ?? -1
      cursor = boundary < 0 ? previous.length : boundary + 1
      continue
    }

    // 已落库片段和工具批次都有稳定事件 ID，先走 O(1) 索引；只有实时思考等
    // 身份未稳定的块才保留有限模糊对账，避免长消息每次更新平方扫描。
    let matched: { index: number; block: ExecutionLayoutBlock } | undefined
    for (const event of block.events) {
      const candidate = previousByEventId.get(event.id)
      if (!candidate || candidate.index < cursor || hasTextBetween(cursor, candidate.index)) continue
      matched = candidate
      break
    }
    if (!matched) {
      for (let index = cursor; index < previous.length; index++) {
        const candidate = previous[index]
        // 可见正文是硬边界，不能把正文之后的执行块对回正文之前。
        if (candidate.kind === 'text') break
        if (!blockMatches(candidate, block)) continue
        matched = { index, block: candidate }
        break
      }
    }
    if (matched) {
      matches.set(block, matched.block)
      cursor = matched.index + 1
    }
  }
  if (!matches.size) return

  const usedIds = new Set<string>()
  for (const block of blocks) {
    if (block.kind === 'execution' && !matches.has(block)) usedIds.add(block.id)
  }
  for (const [block, previousBlock] of matches) {
    if (usedIds.has(previousBlock.id)) continue
    block.id = previousBlock.id
    usedIds.add(previousBlock.id)
    const previousEvents = new Map(previousBlock.events.map((event) => [event.id, event]))
    const usedEvents = new Set<ExecutionEvent>()
    for (const event of block.events) {
      const exact = previousEvents.get(event.id)
      const source = exact && !usedEvents.has(exact)
        ? exact
        : previousBlock.events.find((candidate) => !usedEvents.has(candidate) && eventMatches(candidate, event))
      if (!source) continue
      usedEvents.add(source)
      event.id = source.id
    }
  }
}

const visibleProgressText = /[^\s\u200B-\u200D\uFEFF]/

function hasVisibleText(part: ProgressPartDTO): boolean {
  return part.kind === 'text' && visibleProgressText.test(part.text)
}

function sameEvent(left: ExecutionEvent, right: ExecutionEvent): boolean {
  if (left.kind !== right.kind) return false
  if (left.kind === 'thinking' && right.kind === 'thinking') {
    return left.id === right.id && left.text === right.text && left.running === right.running
  }
  if (left.kind === 'tools' && right.kind === 'tools') return left.part === right.part
  return left.kind === 'subagent' && right.kind === 'subagent' && left.subagent === right.subagent
}

// 思考片段不单独撑开摘要行；只有后续工具批次带有持久边界时才开启新组。
// 边界表在布局前一次逆序扫描，避免每个思考片段都向后扫描，形成 O(n²)。
function buildThinkingBoundaryTable(parts: ProgressPartDTO[]): boolean[] {
  const boundaryAfter = new Array<boolean>(parts.length).fill(false)
  let boundary = false
  for (let index = parts.length - 1; index >= 0; index--) {
    boundaryAfter[index] = boundary
    const part = parts[index]
    if (part.kind === 'thinking' || part.kind === 'text' && !hasVisibleText(part)) continue
    boundary = part.kind === 'tools' && part.breakBefore
  }
  return boundaryAfter
}

// 每次数据更新都重建布局；previous 是上一次的计算结果，用于身份对账和对象复用。
export function buildProgressLayout(input: ProgressLayoutInput, previous?: LayoutBlock[]): LayoutBlock[] {
  const blocks: LayoutBlock[] = []
  const ensureExecutionBlock = (id: string, breakBefore = false): ExecutionLayoutBlock => {
    const tail = blocks.at(-1)
    if (tail?.kind === 'execution' && !breakBefore) return tail
    const block: ExecutionLayoutBlock = { id, kind: 'execution', events: [], estimatedHeight: 48 }
    blocks.push(block)
    return block
  }
  const boundaryAlreadyStarted = (): boolean => {
    const tail = blocks.at(-1)
    return tail?.kind === 'execution' && tail.events.length > 0 &&
      tail.events.every((event) => event.kind === 'thinking')
  }
  const ensureThinkingBlock = (id: string, index: number): ExecutionLayoutBlock =>
    ensureExecutionBlock(id, thinkingBoundaryAfter[index] && !boundaryAlreadyStarted())

  const hasOrderedThinking = input.parts.some((part) => part.kind === 'thinking' || part.kind === 'text' && !!part.thinking)
  const thinkingBoundaryAfter = buildThinkingBoundaryTable(input.parts)
  if (!hasOrderedThinking && input.hasThinking && input.thinkingText) {
    ensureExecutionBlock('execution:thinking').events.push({
      id: 'thinking:legacy', kind: 'thinking', text: input.thinkingText, running: input.status === 'streaming',
    })
  }

  for (const [index, part] of input.parts.entries()) {
    if (part.kind === 'thinking') {
      ensureThinkingBlock(`execution:${part.id}`, index).events.push({
        id: `thinking:${part.id}`, kind: 'thinking', text: part.thinking, running: false,
      })
    } else if (part.kind === 'text') {
      if (part.thinking) {
        ensureThinkingBlock(`execution:${part.id}`, index).events.push({
          id: `thinking:${part.id}`, kind: 'thinking', text: part.thinking, running: false,
        })
      }
      if (hasVisibleText(part)) blocks.push({ id: part.id, kind: 'text', text: part.text, estimatedHeight: 160 })
    } else if (part.kind === 'tools') {
      ensureExecutionBlock(`execution:${part.id}`, part.breakBefore && !boundaryAlreadyStarted()).events.push({
        id: `tools:${part.id}`, kind: 'tools', part,
      })
    }
  }

  const unboundSubagents: SubagentState[] = []
  for (const subagent of orderSubagentsByBatchIndex(input.subagents ?? [])) {
    let placed = false
    if (subagent.progressBatchId) {
      for (const block of blocks) {
        if (block.kind !== 'execution') continue
        const index = block.events.findIndex((event) => event.kind === 'tools' && event.part.id === subagent.progressBatchId)
        if (index < 0) continue
        let insertAt = index + 1
        while (insertAt < block.events.length && block.events[insertAt].kind === 'subagent') {
          const event = block.events[insertAt]
          if (event.kind !== 'subagent' || event.subagent.progressBatchId !== subagent.progressBatchId) break
          insertAt++
        }
        block.events.splice(insertAt, 0, { id: `subagent:${subagent.childRunId}`, kind: 'subagent', subagent })
        placed = true
        break
      }
    }
    if (!placed) unboundSubagents.push(subagent)
  }
  if (unboundSubagents.length) {
    // 无锚点历史不能推断所属调用，但至少不得越过可见正文：附在首个正文前的执行块，
    // 没有前置执行块时在正文前单独成块，避免旧事件把子任务永久沉到最终回答下方。
    const firstTextIndex = blocks.findIndex((block) => block.kind === 'text')
    let block: ExecutionLayoutBlock
    if (firstTextIndex < 0) {
      const tail = blocks.at(-1)
      block = tail?.kind === 'execution' ? tail : ensureExecutionBlock('execution:subagents', true)
    } else if (firstTextIndex > 0 && blocks[firstTextIndex - 1].kind === 'execution') {
      block = blocks[firstTextIndex - 1] as ExecutionLayoutBlock
    } else {
      block = { id: 'execution:subagents', kind: 'execution', events: [], estimatedHeight: 48 }
      blocks.splice(firstTextIndex, 0, block)
    }
    for (const subagent of unboundSubagents) {
      block.events.push({ id: `subagent:${subagent.childRunId}`, kind: 'subagent', subagent })
    }
  }

  if (hasOrderedThinking && input.liveThinkingText) {
    const tail = blocks.at(-1)
    if (tail?.kind === 'execution') {
      // 实时思考永远落在当前执行块尾部：思考落库后同块追加思考段，
      // 先拆独立块会在提交瞬间整块消失，看起来就是折叠后再展开。
      const lastEvent = tail.events.at(-1)
      if (lastEvent?.kind === 'thinking') {
        lastEvent.text += input.liveThinkingText
        lastEvent.running = true
      } else {
        // 同一块里的多轮实时思考要用已有序的思考段数区分身份，否则跨轮复用同一个 key。
        const round = tail.events.filter((event) => event.kind === 'thinking').length
        tail.events.push({
          id: `thinking:live:${tail.id}:${round}`, kind: 'thinking', text: input.liveThinkingText, running: true,
        })
      }
    } else {
      const blockId = liveThinkingBlockId(input.parts)
      ensureExecutionBlock(blockId, true).events.push({
        id: `thinking:live:${blockId}`, kind: 'thinking', text: input.liveThinkingText, running: true,
      })
    }
  }

  reconcileExecutionIdentity(blocks, previous)

  const old = new Map(previous?.map((block) => [block.id, block]) ?? [])
  return blocks.map((block) => {
    const cached = old.get(block.id)
    if (block.kind === 'text' && cached?.kind === 'text' && cached.text === block.text) return cached
    if (block.kind === 'execution' && cached?.kind === 'execution' &&
        block.events.length === cached.events.length && block.events.every((event, index) => sameEvent(event, cached.events[index]))) {
      return cached
    }
    return block
  })
}

// 执行块内的展示行：相邻同名调用归并成计数行，子任务按 progressCallId 插到锚点调用之后。
export function buildExecutionItems(block: ExecutionLayoutBlock): ExecutionDisplayItem[] {
  const items: ExecutionDisplayItem[] = []
  const seen = new Set<string>()
  const appendCalls = (rows: ProgressCallRow[]): void => {
    for (const run of groupProgressCallRuns(rows)) {
      const previous = items.at(-1)
      // 思考与子任务会切断归并；只有相邻的同名调用合成一行计数。
      if (previous?.kind === 'calls' && previous.run.tool === run.tool) {
        previous.run.rows.push(...run.rows)
        continue
      }
      items.push({ id: run.key, kind: 'calls', run })
    }
  }

  for (let index = 0; index < block.events.length; index++) {
    const event = block.events[index]
    if (event.kind === 'thinking') {
      items.push({ id: event.id, kind: 'thinking', event })
      continue
    }
    if (event.kind === 'subagent') {
      items.push({ id: event.id, kind: 'subagent', event })
      continue
    }

    const rows = uniqueProgressCalls([event.part]).filter((row) => {
      if (seen.has(row.call.id)) return false
      seen.add(row.call.id)
      return true
    })
    const followingSubagents: SubagentEvent[] = []
    let nextIndex = index + 1
    while (nextIndex < block.events.length && block.events[nextIndex].kind === 'subagent') {
      const candidate = block.events[nextIndex]
      if (candidate.kind === 'subagent') followingSubagents.push(candidate)
      nextIndex++
    }
    const eventByChildRun = new Map(followingSubagents.map((event) => [event.subagent.childRunId, event]))
    const orderedFollowingSubagents = orderSubagentsByBatchIndex(followingSubagents.map((event) => event.subagent))
      .map((subagent) => eventByChildRun.get(subagent.childRunId))
      .filter((event): event is SubagentEvent => event !== undefined)
    followingSubagents.splice(0, followingSubagents.length, ...orderedFollowingSubagents)
    index = nextIndex - 1

    if (!followingSubagents.length) {
      appendCalls(rows)
      continue
    }

    const anchors = followingSubagents.map((subagentEvent, sequence) => {
      const subagent = subagentEvent.subagent
      const matched = subagent.progressCallId
        ? rows.findIndex((row) => row.batchId === subagent.progressBatchId && row.call.id === subagent.progressCallId)
        : -1
      return { event: subagentEvent, sequence, rowIndex: matched < 0 ? rows.length : matched }
    }).sort((left, right) => left.rowIndex - right.rowIndex || left.sequence - right.sequence)

    let cursor = 0
    for (const anchor of anchors) {
      appendCalls(rows.slice(cursor, anchor.rowIndex + 1))
      items.push({ id: anchor.event.id, kind: 'subagent', event: anchor.event })
      cursor = anchor.rowIndex + 1
    }
    appendCalls(rows.slice(cursor))
  }
  return items
}

// 执行块的内容修订：事件增删、思考文本增长、批次或子任务更新时变化。
// 展开区据此跟随最新步骤，用户点开详情造成的高度变化不算新内容。
export function executionContentRevision(block: ExecutionLayoutBlock): string {
  return block.events.map((event) => {
    if (event.kind === 'thinking') return `thinking:${event.id}:${event.text.length}:${Number(event.running)}`
    if (event.kind === 'tools') return `tools:${event.part.id}:${event.part.revision}:${event.part.calls.length}`
    const { childRunId, status, summary } = event.subagent
    return `subagent:${childRunId}:${status}:${summary?.length ?? 0}`
  }).join('|')
}

// 实时调用列表与落库批次没有共享标识，只能按工具名与同名序号对齐。
export function progressCallIndexes(parts: ProgressPartDTO[]): Record<string, number> {
  const counts = new Map<string, number>()
  const indexes: Record<string, number> = {}
  const partsSorted = parts.every((part, index) => index === 0 || parts[index - 1].ordinal <= part.ordinal)
  const orderedParts = partsSorted ? parts : [...parts].sort((left, right) => left.ordinal - right.ordinal)
  for (const part of orderedParts) {
    const callsSorted = part.calls.every((call, index) => index === 0 || part.calls[index - 1].ordinal <= call.ordinal)
    const orderedCalls = callsSorted ? part.calls : [...part.calls].sort((left, right) => left.ordinal - right.ordinal)
    for (const call of orderedCalls) {
      indexes[`${part.id}:${call.id}`] = counts.get(call.tool) ?? 0
      counts.set(call.tool, (counts.get(call.tool) ?? 0) + 1)
    }
  }
  return indexes
}

export function activeProgressToolCall(toolCalls?: ToolCallState[]): ToolCallState | undefined {
  return toolCalls?.find((call) => call.status === 'running') ?? toolCalls?.find((call) => call.status === 'pending')
}

// 已落库调用仍处于活动状态（执行中、排队、等待审批）时，它就是当前步骤。
const activeCallStatuses = new Set(['running', 'queued', 'waiting_approval'])

// 「正在思考…／正在处理…」与当前步骤只跟随真正在运行的步骤，没有时返回空。
export function resolveRunningExecutionBlockId(
  blocks: LayoutBlock[],
  toolCalls: ToolCallState[] | undefined,
  callIndexes: Record<string, number>,
): string | undefined {
  const active = activeProgressToolCall(toolCalls)
  if (active) {
    const index = toolCalls?.filter((call) => call.name === active.name).indexOf(active) ?? 0
    for (const block of blocks) {
      if (block.kind !== 'execution') continue
      const matched = block.events.some((event) => event.kind === 'tools' && event.part.calls.some((call) =>
        call.tool === active.name && callIndexes[`${event.part.id}:${call.id}`] === index))
      if (matched) return block.id
    }
  }
  const persisted = [...blocks].reverse().find((block): block is ExecutionLayoutBlock =>
    block.kind === 'execution' && block.events.some((event) => event.kind === 'tools' &&
      event.part.calls.some((call) => activeCallStatuses.has(call.status))))
  if (persisted) return persisted.id
  const running = [...blocks].reverse().find((block): block is ExecutionLayoutBlock =>
    block.kind === 'execution' && block.events.some((event) => event.kind === 'thinking' && event.running))
  return running?.id
}

// 「仅展开当前步骤」的展开目标不能落空：没有运行中的步骤时退到最后一个执行块。
// 正文开始流式输出时布局尾块是正文，此处若返回空，已展开的块会先折叠、下一批工具落库再展开。
export function lastExecutionBlockId(blocks: LayoutBlock[]): string | undefined {
  for (let index = blocks.length - 1; index >= 0; index--) {
    const block = blocks[index]
    if (block?.kind === 'execution') return block.id
  }
  return undefined
}

// 「仅展开当前步骤」的展开目标：运行中的步骤优先，否则落在最后一个执行块。
export function resolveActiveExecutionBlockId(
  blocks: LayoutBlock[],
  toolCalls: ToolCallState[] | undefined,
  callIndexes: Record<string, number>,
): string | undefined {
  return resolveRunningExecutionBlockId(blocks, toolCalls, callIndexes) ?? lastExecutionBlockId(blocks)
}
