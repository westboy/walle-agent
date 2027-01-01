import { describe, expect, it } from 'vitest'
import type { ProgressCallDTO, ProgressPartDTO } from '@/api'
import type { SubagentState, ToolCallState } from '@/stores/conversation'
import {
  buildExecutionItems,
  buildProgressLayout,
  executionContentRevision,
  liveThinkingBlockId,
  progressCallIndexes,
  reconcileExecutionIdentity,
  resolveActiveExecutionBlockId,
  resolveRunningExecutionBlockId,
  type LayoutBlock,
} from './messageProgressLayout'

function toolsPart(id: string): ProgressPartDTO {
  return {
    id, kind: 'tools', text: '', thinking: '', ordinal: 1, revision: 1, committedLength: 0,
    sealed: true, breakBefore: false, calls: [],
  }
}

function thinkingPart(id: string, text: string, ordinal: number): ProgressPartDTO {
  return {
    id, kind: 'thinking', text: '', thinking: text, ordinal, revision: 1, committedLength: 0,
    sealed: false, breakBefore: false, calls: [],
  }
}

function textPart(id: string, text: string, ordinal: number): ProgressPartDTO {
  return {
    id, kind: 'text', text, thinking: '', ordinal, revision: 1, committedLength: text.length,
    sealed: true, breakBefore: false, calls: [],
  }
}

function callDTO(id: string, tool: string, ordinal: number, status = 'succeeded'): ProgressCallDTO {
  return { id, tool, label: tool, status, reason: '', ordinal, revision: 1, started: status !== 'queued' }
}

function liveCall(name: string, status: ToolCallState['status'] = 'running'): ToolCallState {
  return { toolCallId: `live-${name}`, name, input: {}, status }
}

function subagentState(childRunId: string, progressCallId?: string, progressBatchId = 'batch-1', batchIndex?: number): SubagentState {
  return {
    childRunId,
    childConversationId: `conversation-${childRunId}`,
    brief: childRunId,
    status: 'running',
    progressBatchId,
    progressCallId,
    batchIndex,
  }
}

function executionItemIds(items: ReturnType<typeof buildExecutionItems>): string[] {
  return items.map((item) => {
    if (item.kind === 'calls') return `calls:${item.run.rows.map((row) => row.call.id).join(',')}`
    if (item.kind === 'subagent') return `subagent:${item.event.subagent.childRunId}`
    return `thinking:${item.event.id}`
  })
}

function layoutIds(blocks: LayoutBlock[]): string[] {
  return blocks.map((block) => `${block.kind}:${block.id}`)
}

function executionBlock(blocks: LayoutBlock[]) {
  const block = blocks.find((candidate) => candidate.kind === 'execution')
  if (block?.kind !== 'execution') throw new Error('missing execution block')
  return block
}

describe('执行过程布局身份', () => {
  it('实时思考落库后复用块与步骤身份，保留展开状态', () => {
    const previous: LayoutBlock[] = [{
      id: 'execution:thinking',
      kind: 'execution',
      events: [{ id: 'thinking:legacy', kind: 'thinking', text: '正在分析', running: true }],
    }]
    const blocks: LayoutBlock[] = [{
      id: 'execution:thinking-1',
      kind: 'execution',
      events: [{ id: 'thinking:thinking-1', kind: 'thinking', text: '正在分析问题', running: true }],
    }]

    reconcileExecutionIdentity(blocks, previous)

    expect(blocks[0]).toMatchObject({
      id: 'execution:thinking',
      events: [{ id: 'thinking:legacy', kind: 'thinking', text: '正在分析问题', running: true }],
    })
  })

  it('文本不匹配时不复用其他思考片段身份', () => {
    const previous: LayoutBlock[] = [{
      id: 'execution:thinking',
      kind: 'execution',
      events: [{ id: 'thinking:legacy', kind: 'thinking', text: '前一段思考', running: true }],
    }]
    const blocks: LayoutBlock[] = [{
      id: 'execution:thinking-2',
      kind: 'execution',
      events: [{ id: 'thinking:thinking-2', kind: 'thinking', text: '后一段思考', running: false }],
    }]

    reconcileExecutionIdentity(blocks, previous)

    expect(blocks[0]).toMatchObject({
      id: 'execution:thinking-2',
      events: [{ id: 'thinking:thinking-2', kind: 'thinking', text: '后一段思考', running: false }],
    })
  })

  it('思考结束后追加工具批次仍复用同一块与思考步骤身份', () => {
    const batch = toolsPart('batch-1')
    const liveBlockId = liveThinkingBlockId([batch])
    const previous: LayoutBlock[] = [{
      id: liveBlockId,
      kind: 'execution',
      events: [{ id: `thinking:live:${liveBlockId}`, kind: 'thinking', text: '正在分析问题', running: false }],
    }]
    const blocks: LayoutBlock[] = [{
      id: 'execution:thinking-1',
      kind: 'execution',
      events: [
        { id: 'thinking:thinking-1', kind: 'thinking', text: '正在分析问题', running: false },
        { id: 'tools:batch-1', kind: 'tools', part: batch },
      ],
    }]

    reconcileExecutionIdentity(blocks, previous)

    expect(blocks[0]).toMatchObject({ id: liveBlockId })
    expect(blocks[0].kind === 'execution' && blocks[0].events.map((event) => event.id))
      .toEqual([`thinking:live:${liveBlockId}`, 'tools:batch-1'])
  })

  it('新增实时思考不抢占已落库思考块的身份', () => {
    const batch = toolsPart('batch-1')
    const previous: LayoutBlock[] = [
      { id: 'execution:batch-1', kind: 'execution', events: [{ id: 'tools:batch-1', kind: 'tools', part: batch }] },
      {
        id: 'execution:live:batch-1',
        kind: 'execution',
        events: [{ id: 'thinking:live:execution:live:batch-1', kind: 'thinking', text: '第二轮思考', running: false }],
      },
    ]
    const nextBatch = toolsPart('batch-2')
    const blocks: LayoutBlock[] = [
      { id: 'execution:batch-1', kind: 'execution', events: [{ id: 'tools:batch-1', kind: 'tools', part: batch }] },
      {
        id: 'execution:thinking-2',
        kind: 'execution',
        events: [{ id: 'thinking:thinking-2', kind: 'thinking', text: '第二轮思考', running: false }],
      },
      {
        id: liveThinkingBlockId([batch, nextBatch]),
        kind: 'execution',
        events: [{ id: 'thinking:live:execution:live:batch-2', kind: 'thinking', text: '第三轮思考', running: true }],
      },
    ]

    reconcileExecutionIdentity(blocks, previous)

    expect(blocks[1]).toMatchObject({ id: 'execution:live:batch-1' })
    expect(blocks[2]).toMatchObject({ id: 'execution:live:batch-2' })
    expect(new Set(blocks.map((block) => block.id)).size).toBe(blocks.length)
  })

  it('可见正文阻止执行块跨边界复用身份', () => {
    const previous: LayoutBlock[] = [
      {
        id: 'execution:thinking-1',
        kind: 'execution',
        events: [{ id: 'thinking:thinking-1', kind: 'thinking', text: '相同思考', running: false }],
      },
      { id: 'text-1', kind: 'text', text: '阶段说明' },
    ]
    const blocks: LayoutBlock[] = [
      { id: 'text-1', kind: 'text', text: '阶段说明' },
      {
        id: 'execution:thinking-2',
        kind: 'execution',
        events: [{ id: 'thinking:thinking-2', kind: 'thinking', text: '相同思考', running: false }],
      },
    ]

    reconcileExecutionIdentity(blocks, previous)

    expect(blocks[1]).toMatchObject({ id: 'execution:thinking-2' })
  })

  it('不同工具批次不因思考文本相似而复用身份', () => {
    const previous: LayoutBlock[] = [{
      id: 'execution:batch-1',
      kind: 'execution',
      events: [
        { id: 'thinking:thinking-1', kind: 'thinking', text: '先检查再执行', running: false },
        { id: 'tools:batch-1', kind: 'tools', part: toolsPart('batch-1') },
      ],
    }]
    const blocks: LayoutBlock[] = [{
      id: 'execution:batch-2',
      kind: 'execution',
      events: [
        { id: 'thinking:thinking-2', kind: 'thinking', text: '先检查再执行下一步', running: false },
        { id: 'tools:batch-2', kind: 'tools', part: toolsPart('batch-2') },
      ],
    }]

    reconcileExecutionIdentity(blocks, previous)

    expect(blocks[0]).toMatchObject({ id: 'execution:batch-2' })
  })

  it('正文分隔后的新执行块不复用上一块身份', () => {
    const previous: LayoutBlock[] = [
      { id: 'execution:batch-1', kind: 'execution', events: [{ id: 'tools:batch-1', kind: 'tools', part: toolsPart('batch-1') }] },
      { id: 'text-1', kind: 'text', text: '阶段说明' },
    ]
    const blocks: LayoutBlock[] = [
      { id: 'text-1', kind: 'text', text: '阶段说明' },
      { id: 'execution:batch-2', kind: 'execution', events: [{ id: 'tools:batch-2', kind: 'tools', part: toolsPart('batch-2') }] },
    ]

    reconcileExecutionIdentity(blocks, previous)

    expect(blocks[1]).toMatchObject({ id: 'execution:batch-2' })
  })
})


describe('流式执行块布局', () => {
  it('工具批次后的实时思考落位当前块，落库时块与步骤身份不变', () => {
    const firstThinking = thinkingPart('thinking-1', '先看代码', 1)
    const batch = toolsPart('batch-1')

    const started = buildProgressLayout({ parts: [firstThinking, batch], status: 'streaming' })
    const blockId = executionBlock(started).id
    const beforeLive = executionBlock(started).events.map((event) => event.id)

    // 下一轮思考先以实时片段出现，尚未落库。
    const live = buildProgressLayout({
      parts: [firstThinking, batch], status: 'streaming', liveThinkingText: '第二轮思考',
    }, started)
    expect(live).toHaveLength(1)
    expect(layoutIds(live)).toEqual(layoutIds(started))
    expect(executionBlock(live).events.map((event) => event.kind)).toEqual(['thinking', 'tools', 'thinking'])
    expect(executionBlock(live).events.at(-1)).toMatchObject({ text: '第二轮思考', running: true })

    // 思考落库：同一块、同一批步骤，实时片段不得消失后再冒出来。
    const persisted = buildProgressLayout({
      parts: [firstThinking, batch, thinkingPart('thinking-2', '第二轮思考', 3)], status: 'streaming',
    }, live)
    expect(persisted).toHaveLength(1)
    expect(executionBlock(persisted).id).toBe(blockId)
    expect(executionBlock(persisted).events.map((event) => event.id)).toEqual(
      executionBlock(live).events.map((event) => event.id),
    )
    expect(executionBlock(persisted).events.map((event) => event.id).slice(0, 2)).toEqual(beforeLive)
    expect(executionBlock(persisted).events.at(-1)).toMatchObject({ text: '第二轮思考', running: false })

    // 后续工具批次继续并入同一块。
    const nextBatch = buildProgressLayout({
      parts: [firstThinking, batch, thinkingPart('thinking-2', '第二轮思考', 3), toolsPart('batch-2')], status: 'streaming',
    }, persisted)
    expect(layoutIds(nextBatch)).toEqual(layoutIds(persisted))
    expect(executionBlock(nextBatch).events).toHaveLength(4)
  })

  it('可见正文之后的实时思考另起执行块，落库后沿用该块身份', () => {
    const answer = {
      id: 'text-1', kind: 'text', text: '阶段说明', thinking: '', ordinal: 2, revision: 1,
      committedLength: 4, sealed: true, breakBefore: false, calls: [],
    } as ProgressPartDTO
    const firstThinking = thinkingPart('thinking-1', '准备回答', 1)

    const before = buildProgressLayout({ parts: [firstThinking, answer], status: 'streaming' })
    expect(layoutIds(before)).toEqual(['execution:execution:thinking-1', 'text:text-1'])

    const live = buildProgressLayout({
      parts: [firstThinking, answer], status: 'streaming', liveThinkingText: '继续分析',
    }, before)
    expect(live).toHaveLength(3)
    const liveBlock = live.at(-1)
    if (liveBlock?.kind !== 'execution') throw new Error('missing live execution block')
    expect(liveBlock.events.map((event) => event.kind)).toEqual(['thinking'])

    const persisted = buildProgressLayout({
      parts: [firstThinking, answer, thinkingPart('thinking-2', '继续分析', 3)], status: 'streaming',
    }, live)
    expect(persisted).toHaveLength(3)
    const persistedBlock = persisted.at(-1)
    if (persistedBlock?.kind !== 'execution') throw new Error('missing persisted execution block')
    expect(persistedBlock.id).toBe(liveBlock.id)
    expect(persistedBlock.events.map((event) => event.id)).toEqual(liveBlock.events.map((event) => event.id))
  })
  it('整轮流式更新只扩展执行块，不出现块消失后再重建', () => {
    const first = thinkingPart('thinking-1', '第一轮思考', 1)
    const batch1 = toolsPart('batch-1')
    const second = thinkingPart('thinking-2', '第二轮思考', 3)
    const batch2 = toolsPart('batch-2')
    const third = thinkingPart('thinking-3', '第三轮思考', 5)
    const answer: ProgressPartDTO = {
      id: 'text-1', kind: 'text', text: '阶段说明', thinking: '', ordinal: 6, revision: 1,
      committedLength: 4, sealed: true, breakBefore: false, calls: [],
    }
    const fourth = thinkingPart('thinking-4', '第四轮思考', 7)
    const batch3 = toolsPart('batch-3')

    const steps: Array<{ parts: ProgressPartDTO[]; liveThinkingText?: string }> = [
      { parts: [], liveThinkingText: '第一轮思考' },
      { parts: [first] },
      { parts: [first], liveThinkingText: '继续' },
      { parts: [first, batch1] },
      { parts: [first, batch1], liveThinkingText: '第二轮思考' },
      { parts: [first, batch1, second] },
      { parts: [first, batch1, second, batch2] },
      { parts: [first, batch1, second, batch2], liveThinkingText: '第三轮思考' },
      { parts: [first, batch1, second, batch2, third] },
      { parts: [first, batch1, second, batch2, third, answer] },
      { parts: [first, batch1, second, batch2, third, answer], liveThinkingText: '第四轮思考' },
      { parts: [first, batch1, second, batch2, third, answer, fourth] },
      { parts: [first, batch1, second, batch2, third, answer, fourth, batch3] },
    ]

    let previous: LayoutBlock[] | undefined
    let executionCount = 0
    for (const step of steps) {
      const blocks = buildProgressLayout({ ...step, status: 'streaming' }, previous)
      const executions = blocks.filter((block) => block.kind === 'execution')
      for (const block of previous ?? []) {
        if (block.kind !== 'execution') continue
        expect(executions.some((candidate) => candidate.id === block.id)).toBe(true)
      }
      // 执行块只增不减：出现过的块身份在后续更新中始终保持。
      expect(executions.length).toBeGreaterThanOrEqual(executionCount)
      executionCount = executions.length
      for (const block of executions) {
        const eventIds = block.events.map((event) => event.id)
        expect(new Set(eventIds).size).toBe(eventIds.length)
      }
      previous = blocks
    }
    expect(executionCount).toBe(2)
  })
})

describe('活动执行块判定', () => {
  it('正文开始流式输出时活动块退到最后一个执行块，不返回空', () => {
    const blocks = buildProgressLayout({
      parts: [thinkingPart('thinking-1', '先看代码', 1), toolsPart('batch-1'), textPart('text-1', '阶段说明', 3)],
      status: 'streaming',
    })

    // 没有运行中的步骤时标题不再显示「正在处理…」，但展开目标必须仍然可判定。
    expect(resolveRunningExecutionBlockId(blocks, [], {})).toBeUndefined()
    expect(resolveActiveExecutionBlockId(blocks, [], {})).toBe(executionBlock(blocks).id)
  })

  it('已落库的活动调用与运行中的实时思考都指向所属执行块', () => {
    const running = toolsPart('batch-1')
    running.calls = [callDTO('call-1', 'file_read', 0, 'running')]
    const blocks = buildProgressLayout({
      parts: [thinkingPart('thinking-1', '先看代码', 1), running, textPart('text-1', '阶段说明', 3)],
      status: 'streaming',
    })
    expect(resolveRunningExecutionBlockId(blocks, [], {})).toBe(executionBlock(blocks).id)

    const thinking = buildProgressLayout({
      parts: [thinkingPart('thinking-1', '先看代码', 1), toolsPart('batch-1')],
      status: 'streaming',
      liveThinkingText: '继续分析',
    })
    expect(resolveRunningExecutionBlockId(thinking, [], {})).toBe(executionBlock(thinking).id)
  })

  it('实时工具调用按工具名与同名序号定位回已落库批次', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('call-1', 'file_read', 0), callDTO('call-2', 'file_read', 1)]
    const parts = [thinkingPart('thinking-1', '先看代码', 1), batch, textPart('text-1', '阶段说明', 3)]
    const blocks = buildProgressLayout({ parts, status: 'streaming' })
    const calls = [liveCall('file_read', 'done'), liveCall('file_read', 'running')]

    expect(resolveRunningExecutionBlockId(blocks, calls, progressCallIndexes(parts)))
      .toBe(executionBlock(blocks).id)
  })

  it('正文与工具批次的整轮流式更新中活动块始终可判定', () => {
    const first = thinkingPart('thinking-1', '先看代码', 1)
    const batch = toolsPart('batch-1')
    const answer = textPart('text-1', '阶段说明', 3)
    const second = thinkingPart('thinking-2', '继续分析', 4)
    const steps: Array<{ parts: ProgressPartDTO[]; liveThinkingText?: string }> = [
      { parts: [], liveThinkingText: '先看代码' },
      { parts: [first] },
      { parts: [first, batch] },
      { parts: [first, batch, answer] },
      { parts: [first, batch, answer], liveThinkingText: '继续分析' },
      { parts: [first, batch, answer, second] },
    ]

    let previous: LayoutBlock[] | undefined
    for (const step of steps) {
      const blocks = buildProgressLayout({ ...step, status: 'streaming' }, previous)
      if (blocks.some((block) => block.kind === 'execution')) {
        expect(resolveActiveExecutionBlockId(blocks, [], {})).toBeDefined()
      }
      previous = blocks
    }
  })
})

describe('执行块展示行归并', () => {
  it('相邻批次的同类调用合成计数行，思考与不同工具保持原顺序', () => {
    const first = toolsPart('batch-1')
    first.calls = [callDTO('call-1', 'file_read', 0), callDTO('call-2', 'file_read', 1)]
    const second = toolsPart('batch-2')
    second.calls = [callDTO('call-3', 'file_read', 0), callDTO('call-4', 'grep', 0)]

    const items = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [thinkingPart('thinking-1', '先看代码', 1), first, second], status: 'streaming',
    })))

    expect(items.map((item) => item.kind)).toEqual(['thinking', 'calls', 'calls'])
    const runs = items.flatMap((item) => item.kind === 'calls' ? [item.run] : [])
    expect(runs.map((run) => `${run.tool} ×${run.rows.length}`)).toEqual(['file_read ×3', 'grep ×1'])
    expect(runs[0].rows.map((row) => row.call.id)).toEqual(['call-1', 'call-2', 'call-3'])
  })

  it('思考与子任务切断同类调用归并', () => {
    const first = toolsPart('batch-1')
    first.calls = [callDTO('call-1', 'file_read', 0)]
    const second = toolsPart('batch-2')
    second.calls = [callDTO('call-2', 'file_read', 0)]

    const items = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [first, thinkingPart('thinking-1', '再看一段', 2), second], status: 'streaming',
    })))

    expect(items.map((item) => item.kind)).toEqual(['calls', 'thinking', 'calls'])
    expect(items.flatMap((item) => item.kind === 'calls' ? [item.run.rows.length] : [])).toEqual([1, 1])
  })

  it('追加同名调用后计数行沿用首条调用的身份', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('call-1', 'file_read', 0)]
    const grown = toolsPart('batch-2')
    grown.calls = [callDTO('call-2', 'file_read', 0)]

    const before = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [batch], status: 'streaming',
    })))
    const after = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [batch, grown], status: 'streaming',
    })))

    expect(after).toHaveLength(1)
    expect(after[0].id).toBe(before[0].id)
    const run = after[0]
    if (run.kind !== 'calls') throw new Error('missing call run')
    expect(run.run.rows).toHaveLength(2)
  })

  it('重复快照不重复计入计数行', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('call-1', 'file_read', 0), callDTO('call-2', 'file_read', 1)]

    const items = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [batch, { ...batch, revision: 2 }], status: 'streaming',
    })))

    expect(items).toHaveLength(1)
    const run = items[0]
    if (run.kind !== 'calls') throw new Error('missing call run')
    expect(run.run.rows).toHaveLength(2)
  })

  it('子任务按 progressCallId 插到对应调用之后，而不是批次末尾', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [
      callDTO('task-1', 'task', 0),
      callDTO('read-1', 'file_read', 1),
      callDTO('batch-1', 'task_batch', 2),
      callDTO('read-2', 'file_read', 3),
    ]

    const items = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [batch],
      status: 'streaming',
      subagents: [
        subagentState('child-batch', 'batch-1'),
        subagentState('child-task', 'task-1'),
      ],
    })))

    expect(executionItemIds(items)).toEqual([
      'calls:task-1',
      'subagent:child-task',
      'calls:read-1',
      'calls:batch-1',
      'subagent:child-batch',
      'calls:read-2',
    ])
  })

  it('同一调用上的多个子任务保持原有顺序', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('batch-1', 'task_batch', 0), callDTO('read-1', 'file_read', 1)]

    const items = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [batch],
      status: 'streaming',
      subagents: [
        subagentState('child-1', 'batch-1'),
        subagentState('child-2', 'batch-1'),
        subagentState('child-3', 'batch-1'),
      ],
    })))

    expect(executionItemIds(items)).toEqual([
      'calls:batch-1',
      'subagent:child-1',
      'subagent:child-2',
      'subagent:child-3',
      'calls:read-1',
    ])
  })

  it('同一 task_batch 调用按 batchIndex 稳定排序，不依赖并发事件到达顺序', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('batch-1', 'task_batch', 0), callDTO('read-1', 'file_read', 1)]
    const blocks = buildProgressLayout({
      parts: [batch, textPart('text-1', '最终回答', 2)],
      status: 'done',
      subagents: [
        subagentState('child-b', 'batch-1', 'batch-1', 1),
        subagentState('child-a', 'batch-1', 'batch-1', 0),
      ],
    })

    expect(layoutIds(blocks)).toEqual(['execution:execution:batch-1', 'text:text-1'])
    expect(executionItemIds(buildExecutionItems(executionBlock(blocks)))).toEqual([
      'calls:batch-1',
      'subagent:child-a',
      'subagent:child-b',
      'calls:read-1',
    ])
  })

  it('无锚点子任务放在首个可见正文之前，不再沉到最终回答下方', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('batch-1', 'task_batch', 0)]
    const unbound = {
      ...subagentState('child-legacy', undefined),
      progressBatchId: undefined,
      progressCallId: undefined,
    }
    const blocks = buildProgressLayout({
      parts: [batch, textPart('text-1', '最终回答', 2)],
      status: 'done',
      subagents: [unbound],
    })

    expect(layoutIds(blocks)).toEqual(['execution:execution:batch-1', 'text:text-1'])
    expect(executionBlock(blocks).events.map((event) => event.kind)).toEqual(['tools', 'subagent'])

    const textFirst = buildProgressLayout({
      parts: [textPart('text-1', '先说明', 1), batch],
      status: 'done',
      subagents: [unbound],
    })
    expect(textFirst.map((block) => block.kind)).toEqual(['execution', 'text', 'execution'])
    expect(textFirst[0].id).toBe('execution:subagents')
  })

  it('子任务切断两侧同类调用的归并', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [
      callDTO('read-1', 'file_read', 0),
      callDTO('read-2', 'file_read', 1),
      callDTO('read-3', 'file_read', 2),
    ]

    const items = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [batch],
      status: 'streaming',
      subagents: [subagentState('child-1', 'read-2')],
    })))

    expect(executionItemIds(items)).toEqual([
      'calls:read-1,read-2',
      'subagent:child-1',
      'calls:read-3',
    ])
  })

  it('调用锚点缺失或无效时回退到批次末尾', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('task-1', 'task', 0), callDTO('read-1', 'file_read', 1)]

    const items = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [batch],
      status: 'streaming',
      subagents: [
        subagentState('child-missing', undefined),
        subagentState('child-unknown', 'missing-call'),
      ],
    })))

    expect(executionItemIds(items)).toEqual([
      'calls:task-1',
      'calls:read-1',
      'subagent:child-missing',
      'subagent:child-unknown',
    ])
  })

  it('重复批次快照中的子任务仍按调用锚点展示且不重复', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('task-1', 'task', 0), callDTO('read-1', 'file_read', 1)]

    const items = buildExecutionItems(executionBlock(buildProgressLayout({
      parts: [batch, { ...batch, revision: 2 }],
      status: 'streaming',
      subagents: [subagentState('child-1', 'task-1')],
    })))

    expect(executionItemIds(items)).toEqual([
      'calls:task-1',
      'subagent:child-1',
      'calls:read-1',
    ])
  })
})

describe('执行块内容修订', () => {
  it('内容不变时修订保持稳定', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('call-1', 'file_read', 0)]
    const input = { parts: [thinkingPart('thinking-1', '先看代码', 1), batch], status: 'streaming' }

    const first = executionBlock(buildProgressLayout(input))
    const second = executionBlock(buildProgressLayout(input))

    expect(executionContentRevision(second)).toBe(executionContentRevision(first))
  })

  it('思考增长与追加工具批次会改变修订', () => {
    const batch = toolsPart('batch-1')
    batch.calls = [callDTO('call-1', 'file_read', 0)]
    const base = executionContentRevision(executionBlock(buildProgressLayout({
      parts: [thinkingPart('thinking-1', '先看代码', 1), batch], status: 'streaming',
    })))

    const grownThinking = executionContentRevision(executionBlock(buildProgressLayout({
      parts: [thinkingPart('thinking-1', '先看代码再改', 1), batch], status: 'streaming',
    })))
    const nextBatch = toolsPart('batch-2')
    nextBatch.calls = [callDTO('call-2', 'grep', 0)]
    const appendedBatch = executionContentRevision(executionBlock(buildProgressLayout({
      parts: [thinkingPart('thinking-1', '先看代码', 1), batch, nextBatch], status: 'streaming',
    })))

    expect(grownThinking).not.toBe(base)
    expect(appendedBatch).not.toBe(base)
  })
})

describe('执行过程布局复杂度', () => {
  it('连续思考的边界判定保持线性扫描', () => {
    const count = 1_500
    let kindReads = 0
    const parts = Array.from({ length: count }, (_, index) => ({
      id: `thinking-${index}`,
      get kind(): 'thinking' { kindReads++; return 'thinking' },
      text: '',
      thinking: `思考 ${index}`,
      ordinal: index + 1,
      revision: 1,
      committedLength: 0,
      sealed: false,
      breakBefore: false,
      calls: [],
    })) as ProgressPartDTO[]
    parts.push({
      id: 'batch-tail',
      get kind(): 'tools' { kindReads++; return 'tools' },
      text: '',
      thinking: '',
      ordinal: count + 1,
      revision: 1,
      committedLength: 0,
      sealed: true,
      breakBefore: true,
      calls: [],
    } as ProgressPartDTO)

    const blocks = buildProgressLayout({ parts, status: 'streaming' })

    expect(blocks).toHaveLength(1)
    expect(kindReads).toBeLessThan(100_000)
  })
})

describe('思考边界表', () => {
  it('普通工具批次会截断更后面的审批边界', () => {
    const blocks = buildProgressLayout({
      parts: [thinkingPart('thinking-1', '先思考', 1), toolsPart('batch-normal'), {
        ...toolsPart('batch-boundary'), breakBefore: true,
      }],
      status: 'streaming',
    })

    expect(blocks).toHaveLength(2)
  })
})
