<template>
  <section v-if="notice" class="workspace-notice" aria-label="工作区同步通知">
    <strong>工作区已同步</strong>
    <p>{{ notice.summary }}</p>
    <ul v-if="changes.length">
      <li v-for="(change, index) in changes" :key="`${change.kind}:${change.path ?? ''}:${index}`">
        <span>{{ changeLabel(change.kind) }}</span>
        <code v-if="change.path">{{ change.path }}</code>
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ConversationTaskDTO } from '@/api'

const props = defineProps<{ task: ConversationTaskDTO }>()
const notice = computed(() => props.task.workspaceNotice)
const changes = computed(() => {
  const seen = new Set<string>()
  return (notice.value?.changes ?? []).filter(change => {
    const key = JSON.stringify([change.kind, change.path ?? ''])
    if (seen.has(key)) return false
    seen.add(key)
    return true
  })
})

function changeLabel(kind: string): string {
  if (kind === 'file_modified') return '内容已变化'
  if (kind === 'file_deleted' || kind === 'file') return '文件状态已变化'
  if (kind === 'file_type_changed') return '文件类型已变化'
  if (kind === 'worktree') return '工作树内容已变化'
  if (kind === 'git') return 'Git 分支或 HEAD 已变化'
  if (kind === 'index') return '暂存区已变化'
  if (kind === 'untracked') return '未跟踪状态已变化'
  if (kind === 'baseline_changed' || kind === 'rechecked') return '工作区基线已更新'
  return '工作区状态已更新'
}
</script>

<style scoped>
.workspace-notice {
  display: grid;
  gap: var(--w-space-1);
  padding: var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.workspace-notice p { margin: 0; }
.workspace-notice ul { margin: 0; padding-inline-start: var(--w-space-4); }
.workspace-notice code { overflow-wrap: anywhere; }
</style>
