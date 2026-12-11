<template>
  <section class="goal-evidence-panel" aria-label="目标证据">
    <header>
      <Icon :name="icon" />
      <strong>{{ label }}</strong>
    </header>
    <p>{{ evidence.summary || '暂无摘要' }}</p>
    <p v-if="evidence.kind === 'user_confirmation'" class="goal-evidence-note">这是用户明确确认的记录。</p>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { GoalEvidenceDTO } from '@/api'
import Icon from './Icon.vue'

const props = defineProps<{ evidence: GoalEvidenceDTO }>()
const label = computed(() => {
  switch (props.evidence.kind) {
    case 'run_verification': return '验证记录'
    case 'file': return '文件证据'
    case 'artifact': return '产物证据'
    case 'work_item': return '工作项证据'
    case 'user_confirmation': return '用户确认'
    default: return '目标证据'
  }
})
const icon = computed(() => {
  switch (props.evidence.kind) {
    case 'run_verification': return 'check'
    case 'file': return 'file-text'
    case 'artifact': return 'layers'
    case 'work_item': return 'list'
    case 'user_confirmation': return 'thumb-up'
    default: return 'target'
  }
})
</script>

<style scoped>
.goal-evidence-panel { display: grid; gap: var(--w-space-2); padding: var(--w-space-4); color: var(--w-color-text-2); }
.goal-evidence-panel header { display: flex; align-items: center; gap: var(--w-space-2); color: var(--w-color-text); }
.goal-evidence-panel p { margin: 0; line-height: var(--w-line-height); }
.goal-evidence-note { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
</style>
