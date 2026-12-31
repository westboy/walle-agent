<template>
  <div class="message-progress">
    <VirtualProgressList
      v-if="layout.length > 80"
      :items="virtualItems"
      :follow-tail="status === 'streaming'"
      :height-cache="heightCache"
    >
      <template #default="{ item }">
        <MessageProgressBlock
          :block="item"
          :items="displayItemsFor(item)"
          :title="item.kind === 'execution' ? blockTitle(item) : ''"
          :rail="item.kind === 'execution' && stepCount(item) > 1"
          :expanded="item.kind === 'execution' && isBlockExpanded(item)"
          :content-revision="contentRevisionFor(item)"
          :conversation-id="conversationId"
          :run-id="runId"
          :message-id="messageId"
          :needs-review="needsReview"
          :status="status"
          :cacheable="status !== 'streaming'"
          :tool-calls="toolCalls"
          :tool-call-indexes="toolCallIndexes"
          :allow-live-details="allowLiveDetails"
          :changes-by-item="changesByItem"
          :covered-call-keys="coveredCallKeys"
          @update:expanded="setBlockExpanded(item.id, $event)"
          @undo="emit('undo', $event)"
        />
      </template>
    </VirtualProgressList>
    <template v-else>
      <MessageProgressBlock
        v-for="block in layout"
        :key="block.id"
        :block="block"
        :items="displayItemsFor(block)"
        :title="block.kind === 'execution' ? blockTitle(block) : ''"
        :rail="block.kind === 'execution' && stepCount(block) > 1"
        :expanded="block.kind === 'execution' && isBlockExpanded(block)"
        :content-revision="contentRevisionFor(block)"
        :conversation-id="conversationId"
        :run-id="runId"
        :message-id="messageId"
        :needs-review="needsReview"
        :status="status"
        :cacheable="status !== 'streaming'"
        :tool-calls="toolCalls"
        :tool-call-indexes="toolCallIndexes"
        :allow-live-details="allowLiveDetails"
        :changes-by-item="changesByItem"
        :covered-call-keys="coveredCallKeys"
        @update:expanded="setBlockExpanded(block.id, $event)"
        @undo="emit('undo', $event)"
      />
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import type { ProgressPartDTO } from '@/api'
import {
  activeProgressToolCall,
  buildExecutionItems,
  buildProgressLayout,
  executionContentRevision,
  progressCallIndexes,
  resolveActiveExecutionBlockId,
  resolveRunningExecutionBlockId,
  type ExecutionDisplayItem,
  type ExecutionLayoutBlock,
  type LayoutBlock,
} from '@/composables/messageProgressLayout'
import {
  countUniqueProgressCalls,
  progressExecutionSummary,
  uniqueProgressCalls,
} from '@/composables/progressTools'
import { fileChangeKey, type FileChangeSummary } from '@/composables/messageOutputs'
import { useConfigStore } from '@/stores/config'
import type { SubagentState, ToolCallState } from '@/stores/conversation'
import MessageProgressBlock from './MessageProgressBlock.vue'
import VirtualProgressList from './VirtualProgressList.vue'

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
  fileChanges?: FileChangeSummary[]
  heightCache?: Map<string, number>
}>()
const configStore = useConfigStore()
const emit = defineEmits<{ (e: 'undo', path: string): void }>()
const expandedOverrides = ref<Record<string, boolean>>({})
const maxExpandedOverrides = 512

function isBlockExpanded(block: ExecutionLayoutBlock): boolean {
  const override = expandedOverrides.value[block.id]
  if (override !== undefined) return override
  if (props.status !== 'streaming') return false
  if (configStore.executionCollapseMode === 'expanded') return true
  if (configStore.executionCollapseMode === 'active') return block.id === activeExecutionBlockId.value
  return false
}

function setBlockExpanded(blockId: string, value: boolean): void {
  if (expandedOverrides.value[blockId] === undefined && Object.keys(expandedOverrides.value).length >= maxExpandedOverrides) {
    const oldest = Object.keys(expandedOverrides.value)[0]
    if (oldest) delete expandedOverrides.value[oldest]
  }
  expandedOverrides.value[blockId] = value
}

const toolCallIndexes = computed<Record<string, number>>(() => progressCallIndexes(props.parts))

const layout = computed<LayoutBlock[]>((previous) => buildProgressLayout({
  parts: props.parts,
  status: props.status,
  thinkingText: props.thinkingText,
  liveThinkingText: props.liveThinkingText,
  hasThinking: props.hasThinking,
  subagents: props.subagents,
}, previous))

const virtualItems = computed(() => layout.value as Array<LayoutBlock & { estimatedHeight: number }>)

// 每个执行块的展示行和内容修订按块对象缓存：未变化的块沿用原对象，
// 虚拟列表只计算当前挂载的窗口，不为数千个历史块维护派生 Map。
const displayItemCache = new WeakMap<ExecutionLayoutBlock, ExecutionDisplayItem[]>()
const revisionCache = new WeakMap<ExecutionLayoutBlock, string>()
const emptyChangesByItem = new Map<string, FileChangeSummary[]>()
const emptyCoveredCallKeys = new Set<string>()

function displayItemsFor(block: LayoutBlock): ExecutionDisplayItem[] {
  if (block.kind !== 'execution') return []
  const cached = displayItemCache.get(block)
  if (cached) return cached
  const items = buildExecutionItems(block)
  displayItemCache.set(block, items)
  return items
}

function contentRevisionFor(block: LayoutBlock): string | undefined {
  if (block.kind !== 'execution') return undefined
  const cached = revisionCache.get(block)
  if (cached !== undefined) return cached
  const revision = executionContentRevision(block)
  revisionCache.set(block, revision)
  return revision
}

function changeCallKeys(change: FileChangeSummary): Set<string> {
  const refs = change.callRefs?.length
    ? change.callRefs
    : change.batchId && change.callId ? [{ batchId: change.batchId, callId: change.callId }] : []
  return new Set(refs.map(ref => `${ref.batchId}:${ref.callId}`))
}

const fileChangesByCallKey = computed(() => {
  const index = new Map<string, FileChangeSummary[]>()
  for (const change of props.fileChanges ?? []) {
    for (const key of changeCallKeys(change)) {
      const matches = index.get(key) ?? []
      matches.push(change)
      index.set(key, matches)
    }
  }
  return index
})

const changesByItem = computed(() => {
  if (!props.fileChanges?.length) return emptyChangesByItem
  const result = new Map<string, FileChangeSummary[]>()
  const placed = new Set<string>()
  for (const block of layout.value) {
    if (block.kind !== 'execution') continue
    for (const item of displayItemsFor(block)) {
      if (item.kind !== 'calls') continue
      const matches = new Map<string, FileChangeSummary>()
      for (const row of item.run.rows) {
        for (const change of fileChangesByCallKey.value.get(`${row.batchId}:${row.call.id}`) ?? []) {
          const key = fileChangeKey(change)
          if (!placed.has(key)) matches.set(key, change)
        }
      }
      if (!matches.size) continue
      result.set(item.id, [...matches.values()])
      for (const key of matches.keys()) placed.add(key)
    }
  }
  return result
})

// 同一路径的重复写入只保留一张累计变更卡；对应工具行在全球范围去重，避免跨批次重复。
const coveredCallKeys = computed(() => {
  if (!fileChangesByCallKey.value.size) return emptyCoveredCallKeys
  return new Set(fileChangesByCallKey.value.keys())
})

// 执行块内容修订随数据变化：展开区据此跟随最新步骤，用户点开详情不会触发滚动。

const activeToolCall = computed(() => activeProgressToolCall(props.toolCalls))
const runningBlockId = computed(() => resolveRunningExecutionBlockId(layout.value, props.toolCalls, toolCallIndexes.value))
// 展开目标不能落空：正文开始流式输出时布局尾块是正文，返回空会让已展开的块先折叠、下一批工具落库再展开。
const activeExecutionBlockId = computed(() => resolveActiveExecutionBlockId(layout.value, props.toolCalls, toolCallIndexes.value))
// 「正在思考…／正在处理…」只跟随真正在运行的步骤，不跟随展开兜底。
const runningTitleBlockId = computed(() => {
  if (runningBlockId.value) return runningBlockId.value
  const tail = layout.value.at(-1)
  return tail?.kind === 'execution' ? tail.id : undefined
})
function stepCount(block: ExecutionLayoutBlock): number {
  return block.events.reduce((total, event) =>
    total + (event.kind === 'tools' ? countUniqueProgressCalls([event.part]) : 1), 0)
}

function blockTitle(block: ExecutionLayoutBlock): string {
  if (props.status === 'streaming' && block.id === runningTitleBlockId.value) {
    if (!activeToolCall.value && block.events.at(-1)?.kind === 'thinking') return '正在思考…'
    return props.runningTitle ?? '正在处理…'
  }
  const batches = block.events.flatMap((event) => event.kind === 'tools' ? [event.part] : [])
  if (batches.length) return progressExecutionSummary(uniqueProgressCalls(batches), true, true, props.needsReview)
  if (block.events.some((event) => event.kind === 'subagent')) return '子任务'
  return '执行过程'
}

</script>

<style scoped>
.message-progress {
  display: grid;
  /* 长代码行在 pre 内滚动，不能撑宽整列消息。 */
  grid-template-columns: minmax(0, 1fr);
  gap: var(--w-space-2);
  min-width: 0;
}
</style>
