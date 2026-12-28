<template>
  <ProgressText v-if="block.kind === 'text'" :text="block.text" :cacheable="cacheable" />
  <MessageExecutionBlock
    v-else
    :title="title"
    :rail="rail"
    :expanded="expanded"
    :content-revision="contentRevision"
    @update:expanded="emit('update:expanded', $event)"
  >
    <template #default="{ expanded: isExpanded }">
      <template v-for="item in items" :key="item.id">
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
        <template v-else>
          <ProgressToolGroup
            v-if="toolRows(item).length"
            :rows="toolRows(item)"
            :conversation-id="conversationId"
            :run-id="runId"
            :message-id="messageId"
            :needs-review="needsReview"
            :expanded="isExpanded"
            :tool-calls="toolCalls"
            :tool-call-indexes="toolCallIndexes"
            :allow-live-details="allowLiveDetails"
          />
          <FileChangeGroup
            v-if="changesForItem(item).length > 1"
            :files="changesForItem(item)"
            :conversation-id="conversationId"
            :run-id="runId"
            :running="status === 'streaming'"
            @undo="path => emit('undo', path)"
          />
          <template v-else>
            <FileChangeCard
              v-for="change in changesForItem(item)"
              :key="change.source + ':' + change.relativePath"
              :conversation-id="conversationId"
              :run-id="runId"
              :file="change"
              :running="status === 'streaming'"
              @undo="path => emit('undo', path)"
            />
          </template>
        </template>
      </template>
    </template>
  </MessageExecutionBlock>
</template>

<script setup lang="ts">
import type { ExecutionDisplayItem, LayoutBlock } from '@/composables/messageProgressLayout'
import type { ProgressCallRow } from '@/composables/progressTools'
import type { FileChangeSummary } from '@/composables/messageOutputs'
import type { ToolCallState } from '@/stores/conversation'
import FileChangeCard from './FileChangeCard.vue'
import FileChangeGroup from './FileChangeGroup.vue'
import MessageExecutionBlock from './MessageExecutionBlock.vue'
import ProgressText from './ProgressText.vue'
import ProgressToolGroup from './ProgressToolGroup.vue'
import SubagentDisclosure from './SubagentDisclosure.vue'
import ThinkingDisclosure from './ThinkingDisclosure.vue'

const props = defineProps<{
  block: LayoutBlock
  items: ExecutionDisplayItem[]
  title: string
  rail: boolean
  expanded: boolean
  contentRevision?: string
  conversationId: string
  runId: string
  messageId: string
  needsReview: boolean
  status?: string
  cacheable: boolean
  toolCalls?: ToolCallState[]
  toolCallIndexes: Record<string, number>
  allowLiveDetails?: boolean
  changesByItem: Map<string, FileChangeSummary[]>
  coveredCallKeys: Set<string>
}>()
const emit = defineEmits<{
  (e: 'update:expanded', value: boolean): void
  (e: 'undo', path: string): void
}>()

function changesForItem(item: ExecutionDisplayItem): FileChangeSummary[] {
  return item.kind === 'calls' ? props.changesByItem.get(item.id) ?? [] : []
}

function toolRows(item: ExecutionDisplayItem): ProgressCallRow[] {
  if (item.kind !== 'calls') return []
  if (!props.coveredCallKeys.size) return item.run.rows
  return item.run.rows.filter(row => !props.coveredCallKeys.has(`${row.batchId}:${row.call.id}`))
}
</script>
