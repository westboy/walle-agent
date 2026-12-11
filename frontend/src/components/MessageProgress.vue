<template>
  <div class="message-progress">
    <template v-for="block in visibleLayout" :key="block.id">
      <ProgressText v-if="block.kind === 'text'" :text="block.text" />
      <MessageExecutionBlock
        v-else
        :title="blockTitle(block)"
        :rail="stepCount(block) > 1"
        :expanded="isBlockExpanded(block)"
        @update:expanded="setBlockExpanded(block.id, $event)"
      >
        <template #default="{ expanded }">
          <template v-for="event in block.events" :key="event.id">
            <ThinkingDisclosure
              v-if="event.kind === 'thinking'"
              :text="event.text"
              :running="event.running"
            />
            <ProgressToolGroup
              v-else-if="event.kind === 'tools'"
              :batches="[event.part]"
              :conversation-id="conversationId"
              :run-id="runId"
              :message-id="messageId"
              :needs-review="needsReview"
              :show-header="false"
              :expanded="expanded"
              :tool-calls="toolCalls"
              :tool-call-indexes="toolCallIndexes"
              :allow-live-details="allowLiveDetails"
            />
            <SubagentDisclosure
              v-else
              :subagent="event.subagent"
              @view-run="emit('view-run', $event)"
            />
          </template>
        </template>
      </MessageExecutionBlock>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import type { ProgressPartDTO } from '@/api'
import { countUniqueProgressCalls } from '@/composables/progressTools'
import { useConfigStore } from '@/stores/config'
import type { SubagentState, ToolCallState } from '@/stores/conversation'
import MessageExecutionBlock from './MessageExecutionBlock.vue'
import ProgressText from './ProgressText.vue'
import ProgressToolGroup from './ProgressToolGroup.vue'
import SubagentDisclosure from './SubagentDisclosure.vue'
import ThinkingDisclosure from './ThinkingDisclosure.vue'

const props = defineProps<{
  parts: ProgressPartDTO[]
  conversationId: string
  runId: string
  messageId: string
  needsReview: boolean
  thinkingText?: string
  liveThinkingText?: string
  hasThinking?: boolean
  subagents?: SubagentState[]
  status?: string
  runningTitle?: string
  toolCalls?: ToolCallState[]
  allowLiveDetails?: boolean
}>()
const emit = defineEmits<{ (e: 'view-run', runId: string): void }>()
const configStore = useConfigStore()
const expandedOverrides = ref<Record<string, boolean>>({})

function isBlockExpanded(block: ExecutionLayoutBlock): boolean {
  const override = expandedOverrides.value[block.id]
  if (override !== undefined) return override
  if (props.status !== 'streaming') return false
  if (configStore.executionCollapseMode === 'expanded') return true
  if (configStore.executionCollapseMode === 'active') return block.id === activeExecutionBlockId.value
  return false
}

function setBlockExpanded(blockId: string, value: boolean): void {
  expandedOverrides.value[blockId] = value
}

const toolCallIndexes = computed<Record<string, number>>(() => {
  const counts = new Map<string, number>()
  const indexes: Record<string, number> = {}
  for (const part of [...props.parts].sort((left, right) => left.ordinal - right.ordinal)) {
    for (const call of [...part.calls].sort((left, right) => left.ordinal - right.ordinal)) {
      indexes[`${part.id}:${call.id}`] = counts.get(call.tool) ?? 0
      counts.set(call.tool, (counts.get(call.tool) ?? 0) + 1)
    }
  }
  return indexes
})

type ExecutionEvent =
  | { id: string; kind: 'thinking'; text: string; running: boolean }
  | { id: string; kind: 'tools'; part: ProgressPartDTO }
  | { id: string; kind: 'subagent'; subagent: SubagentState }

type ExecutionLayoutBlock = {
  id: string
  kind: 'execution'
  events: ExecutionEvent[]
}
type LayoutBlock =
  | { id: string; kind: 'text'; text: string }
  | ExecutionLayoutBlock

function sameEvent(left: ExecutionEvent, right: ExecutionEvent): boolean {
  if (left.kind !== right.kind) return false
  if (left.kind === 'thinking' && right.kind === 'thinking') {
    return left.id === right.id && left.text === right.text && left.running === right.running
  }
  if (left.kind === 'tools' && right.kind === 'tools') return left.part === right.part
  return left.kind === 'subagent' && right.kind === 'subagent' && left.subagent === right.subagent
}

const layout = computed<LayoutBlock[]>((previous) => {
  const blocks: LayoutBlock[] = []
  const ensureExecutionBlock = (id: string, breakBefore = false): ExecutionLayoutBlock => {
    const tail = blocks.at(-1)
    if (tail?.kind === 'execution' && !breakBefore) return tail
    const block: ExecutionLayoutBlock = { id, kind: 'execution', events: [] }
    blocks.push(block)
    return block
  }

  const hasOrderedThinking = props.parts.some((part) => part.kind === 'thinking' || part.kind === 'text' && !!part.thinking)
  if (!hasOrderedThinking && props.hasThinking && props.thinkingText) {
    ensureExecutionBlock('execution:thinking').events.push({
      id: 'thinking:legacy', kind: 'thinking', text: props.thinkingText, running: props.status === 'streaming',
    })
  }

  for (const part of props.parts) {
    if (part.kind === 'thinking') {
      ensureExecutionBlock(`execution:${part.id}`, true).events.push({
        id: `thinking:${part.id}`, kind: 'thinking', text: part.thinking, running: false,
      })
    } else if (part.kind === 'text') {
      if (part.thinking) {
        ensureExecutionBlock(`execution:${part.id}`, true).events.push({
          id: `thinking:${part.id}`, kind: 'thinking', text: part.thinking, running: false,
        })
      }
      if (part.text) blocks.push({ id: part.id, kind: 'text', text: part.text })
    } else if (part.kind === 'tools') {
      ensureExecutionBlock(`execution:${part.id}`, part.breakBefore).events.push({
        id: `tools:${part.id}`, kind: 'tools', part,
      })
    }
  }

  const unboundSubagents: SubagentState[] = []
  for (const subagent of props.subagents ?? []) {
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
    const tail = blocks.at(-1)
    const block = tail?.kind === 'execution' && tail.events.at(-1)?.kind === 'tools'
      ? tail
      : ensureExecutionBlock('execution:subagents', true)
    for (const subagent of unboundSubagents) {
      block.events.push({ id: `subagent:${subagent.childRunId}`, kind: 'subagent', subagent })
    }
  }

  if (hasOrderedThinking && props.liveThinkingText) {
    const tail = blocks.at(-1)
    const lastEvent = tail?.kind === 'execution' ? tail.events.at(-1) : undefined
    if (tail?.kind === 'execution' && lastEvent?.kind === 'thinking') {
      lastEvent.text += props.liveThinkingText
      lastEvent.running = true
    } else {
      ensureExecutionBlock('execution:live-thinking', true).events.push({
        id: 'thinking:live', kind: 'thinking', text: props.liveThinkingText, running: true,
      })
    }
  }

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
})

const activeToolCall = computed(() => props.toolCalls?.find((call) => call.status === 'running') ??
  props.toolCalls?.find((call) => call.status === 'pending'))
const activeExecutionBlockId = computed(() => {
  const active = activeToolCall.value
  if (active) {
    const index = props.toolCalls?.filter((call) => call.name === active.name).indexOf(active) ?? 0
    for (const part of props.parts) {
      const matched = [...part.calls].sort((left, right) => left.ordinal - right.ordinal).some((call) =>
        call.tool === active.name && toolCallIndexes.value[`${part.id}:${call.id}`] === index,
      )
      if (!matched) continue
      return layout.value.find((block): block is ExecutionLayoutBlock => block.kind === 'execution' &&
        block.events.some((event) => event.kind === 'tools' && event.part.id === part.id))?.id
    }
  }
  const runningThinking = [...layout.value].reverse().find((block): block is ExecutionLayoutBlock => block.kind === 'execution' &&
    block.events.some((event) => event.kind === 'thinking' && event.running))
  if (runningThinking) return runningThinking.id
  const last = layout.value.at(-1)
  return last?.kind === 'execution' ? last.id : undefined
})
const visibleLayout = computed(() => {
  if (props.status !== 'streaming' || configStore.executionCollapseMode !== 'collapsed') return layout.value
  const activeId = activeExecutionBlockId.value
  return layout.value.filter((block) => block.kind === 'text' || block.id === activeId || expandedOverrides.value[block.id] === true)
})

function stepCount(block: ExecutionLayoutBlock): number {
  return block.events.reduce((total, event) =>
    total + (event.kind === 'tools' ? countUniqueProgressCalls([event.part]) : 1), 0)
}

function blockTitle(block: ExecutionLayoutBlock): string {
  if (props.status === 'streaming' && block.id === activeExecutionBlockId.value) {
    if (!activeToolCall.value && block.events.at(-1)?.kind === 'thinking') return '正在思考'
    return props.runningTitle ?? '正在执行'
  }
  const batches = block.events.flatMap((event) => event.kind === 'tools' ? [event.part] : [])
  if (batches.length) return `执行工具 ${countUniqueProgressCalls(batches)} 次`
  if (block.events.some((event) => event.kind === 'subagent')) return '子任务'
  return '执行过程'
}

</script>

<style scoped>
.message-progress { display: grid; gap: var(--w-space-2); min-width: 0; }
</style>
