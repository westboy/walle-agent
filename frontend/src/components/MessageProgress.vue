<template>
  <div class="message-progress">
    <template v-for="block in layout" :key="block.id">
      <ProgressText v-if="block.kind === 'text'" :text="block.text" />
      <ProgressToolGroup
        v-else
        :batches="block.batches"
        :conversation-id="conversationId"
        :run-id="runId"
        :message-id="messageId"
        :needs-review="needsReview"
        @view-run="emit('view-run')"
      />
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ProgressPartDTO } from '@/api'
import ProgressText from './ProgressText.vue'
import ProgressToolGroup from './ProgressToolGroup.vue'

const props = defineProps<{
  parts: ProgressPartDTO[]
  conversationId: string
  runId: string
  messageId: string
  needsReview: boolean
}>()
const emit = defineEmits<{ (e: 'view-run'): void }>()

type LayoutBlock =
  | { id: string; kind: 'text'; text: string }
  | { id: string; kind: 'tools'; batches: ProgressPartDTO[] }

const layout = computed<LayoutBlock[]>((previous) => {
  const blocks: LayoutBlock[] = []
  for (const part of props.parts) {
    if (part.kind === 'text') {
      blocks.push({ id: part.id, kind: 'text', text: part.text })
    } else if (part.kind === 'tools') {
      const tail = blocks.at(-1)
      if (tail?.kind === 'tools' && !part.breakBefore) tail.batches.push(part)
      else blocks.push({ id: part.id, kind: 'tools', batches: [part] })
    }
  }
  const old = new Map(previous?.map((block) => [block.id, block]))
  return blocks.map((block) => {
    const cached = old.get(block.id)
    if (block.kind === 'text' && cached?.kind === 'text' && cached.text === block.text) return cached
    if (block.kind === 'tools' && cached?.kind === 'tools' && block.batches.length === cached.batches.length &&
        block.batches.every((part, index) => part === cached.batches[index])) return cached
    return block
  })
})
</script>

<style scoped>
.message-progress { display: grid; gap: var(--w-space-2); min-width: 0; }
</style>
