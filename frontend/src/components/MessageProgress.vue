<template>
  <div class="message-progress">
    <template v-for="block in layout" :key="block.id">
      <ProgressText v-if="block.kind === 'text'" :text="block.text" />
      <MessageExecutionBlock
        v-else
        :title="blockTitle(block)"
        :rail="stepCount(block) > 1"
        :expanded="isBlockExpanded(block)"
        :content-revision="blockRevisions.get(block.id)"
        @update:expanded="setBlockExpanded(block.id, $event)"
      >
        <template #default="{ expanded }">
          <template v-for="item in displayItems.get(block.id) ?? []" :key="item.id">
            <ThinkingDisclosure
              v-if="item.kind === 'thinking'"
              :text="item.event.text"
              :running="item.event.running"
            />
            <SubagentDisclosure
              v-else-if="item.kind === 'subagent'"
              :subagent="item.event.subagent"
              :conversation-id="conversationId"
            />
            <ProgressToolGroup
              v-else
              :rows="item.run.rows"
              :conversation-id="conversationId"
              :run-id="runId"
              :message-id="messageId"
              :needs-review="needsReview"
              :expanded="expanded"
              :tool-calls="toolCalls"
              :tool-call-indexes="toolCallIndexes"
              :allow-live-details="allowLiveDetails"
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
import { countUniqueProgressCalls, progressExecutionSummary, uniqueProgressCalls } from '@/composables/progressTools'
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

const toolCallIndexes = computed<Record<string, number>>(() => progressCallIndexes(props.parts))

const layout = computed<LayoutBlock[]>((previous) => buildProgressLayout({
  parts: props.parts,
  status: props.status,
  thinkingText: props.thinkingText,
  liveThinkingText: props.liveThinkingText,
  hasThinking: props.hasThinking,
  subagents: props.subagents,
}, previous))

// 每个执行块的展示行按块 id 缓存：同类调用归并成计数行，思考与子任务保持原顺序。
const displayItems = computed(() => {
  const items = new Map<string, ExecutionDisplayItem[]>()
  for (const block of layout.value) {
    if (block.kind === 'execution') items.set(block.id, buildExecutionItems(block))
  }
  return items
})

// 执行块内容修订随数据变化：展开区据此跟随最新步骤，用户点开详情不会触发滚动。
const blockRevisions = computed(() => {
  const revisions = new Map<string, string>()
  for (const block of layout.value) {
    if (block.kind === 'execution') revisions.set(block.id, executionContentRevision(block))
  }
  return revisions
})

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
.message-progress { display: grid; gap: var(--w-space-2); min-width: 0; }
</style>
