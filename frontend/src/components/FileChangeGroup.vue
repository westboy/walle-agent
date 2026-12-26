/* FileChangeGroup：把同一执行组内的多个文件变更收成一条可展开摘要，默认保持执行流紧凑。 */
<template>
  <section class="file-change-group">
    <button
      type="button"
      class="group-toggle"
      :aria-expanded="expanded"
      @click="expanded = !expanded"
    >
      <Icon :name="hasUnrecorded ? 'info' : 'check'" class="group-icon" :class="{ muted: hasUnrecorded }" />
      <span class="group-label">{{ label }}</span>
      <DiffCount v-if="total" v-bind="total" />
      <Icon :name="expanded ? 'chevron-down' : 'chevron-right'" class="group-chevron" />
    </button>
    <div v-if="expanded" class="group-files">
      <FileChangeCard
        v-for="file in files"
        :key="file.source + ':' + file.relativePath"
        :conversation-id="conversationId"
        :run-id="runId"
        :file="file"
        :running="running"
        :hide-label="hideChildLabel"
        @undo="path => emit('undo', path)"
      />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { hasPatch, type FileChangeSummary } from '@/composables/messageOutputs'
import DiffCount from './DiffCount.vue'
import FileChangeCard from './FileChangeCard.vue'
import Icon from './Icon.vue'

const props = defineProps<{
  files: FileChangeSummary[]
  conversationId: string
  runId: string
  running: boolean
}>()
const emit = defineEmits<{ (e: 'undo', path: string): void }>()

const expanded = ref(false)
const hasUnrecorded = computed(() => props.files.some(file => !file.recorded))
const allAdded = computed(() => props.files.every(file => file.recorded && file.diffState === 'added'))
const allModified = computed(() => props.files.every(file => file.recorded && file.diffState === 'modified'))
const hideChildLabel = computed(() => allAdded.value || allModified.value)
const label = computed(() => {
  const count = props.files.length
  if (hasUnrecorded.value) return `已写入 ${count} 个文件`
  if (allAdded.value) return `已新增 ${count} 个文件`
  if (allModified.value) return `已修改 ${count} 个文件`
  return `文件变更 · ${count} 个文件`
})
const total = computed(() => {
  if (!props.files.length || !props.files.every(file => hasPatch(file))) return null
  return props.files.reduce((sum, file) => ({
    added: sum.added + file.added,
    removed: sum.removed + file.removed,
  }), { added: 0, removed: 0 })
})
</script>

<style scoped>
.file-change-group { min-width: 0; }
.group-toggle {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-width: 0;
  min-height: 30px;
  padding: 2px 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-sm);
  text-align: left;
  cursor: pointer;
}
.group-toggle:hover .group-label { color: var(--w-color-link); }
.group-toggle:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.group-icon { flex-shrink: 0; color: var(--w-color-success-text); }
.group-icon.muted { color: var(--w-color-text-3); }
.group-label { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.group-toggle .diff-count { margin-inline-start: auto; }
.group-chevron { flex-shrink: 0; color: var(--w-color-text-3); font-size: 14px; }
.group-files { display: grid; gap: 2px; margin-top: 2px; }
</style>
