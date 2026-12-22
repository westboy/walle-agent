/* PresetPanel：展示程序内置能力预设，用户只为当前对话选择。 */
<template>
  <div class="preset-panel">
    <p v-if="!convStore.activeId" class="hint">打开对话后可选择能力预设。</p>
    <p v-if="legacyActive" class="legacy-notice">
      当前对话使用旧版预设「{{ legacyActive.name }}」，建议切换到内置能力预设。
    </p>
    <div v-if="loadError" class="load-error" role="alert">
      <span>读取能力预设失败：{{ loadError }}</span>
      <n-button size="tiny" quaternary @click="load">重试</n-button>
    </div>
    <p v-else-if="loading" class="loading">正在加载能力预设…</p>
    <div v-else-if="selectablePresets.length" class="preset-grid">
      <article
        v-for="preset in selectablePresets"
        :key="preset.id"
        class="preset-card"
        :class="{ active: preset.id === activePresetId }"
      >
        <div class="preset-card-head">
          <span class="preset-icon"><Icon :name="preset.icon || 'layers'" /></span>
          <div class="preset-title">
            <strong>{{ preset.name }}</strong>
            <span v-if="preset.id === activePresetId" class="current-badge">本对话使用中</span>
          </div>
        </div>
        <p class="preset-description">{{ preset.description }}</p>
        <div class="preset-capabilities">
          <span v-for="capability in preset.capabilities" :key="capability">{{ capability }}</span>
        </div>
        <div class="preset-card-actions">
          <n-button
            size="tiny"
            :type="preset.id === activePresetId ? 'tertiary' : 'primary'"
            secondary
            :loading="applyingPresetId === preset.id"
            :disabled="!convStore.activeId || preset.id === activePresetId || applyingPresetId !== '' || !!switchReason(preset)"
            :title="switchReason(preset) || '将“' + preset.name + '”应用到当前对话'"
            :aria-label="'将“' + preset.name + '”应用到当前对话'"
            @click="applyPreset(preset)"
          >{{ preset.id === activePresetId ? '使用中' : '使用此预设' }}</n-button>
          <p v-if="preset.id !== activePresetId && switchReason(preset)" class="preset-unavailable">{{ switchReason(preset) }}</p>
        </div>
      </article>
    </div>
    <p v-else class="empty">暂无可用能力预设。</p>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import type { PresetDTO } from '@/api'
import { useConversationStore } from '@/stores/conversation'
import { useGoalStore } from '@/stores/goal'
import { usePlanStore } from '@/stores/plan'
import { usePresetCatalog } from '@/composables/usePresetCatalog'
import { presetSwitchDisabledReason } from '@/composables/usePresetAvailability'
import Icon from './Icon.vue'

const message = useMessage()
const convStore = useConversationStore()
const goalStore = useGoalStore()
const planStore = usePlanStore()
const { presets, selectablePresets, loading, loadError, load } = usePresetCatalog()
const applyingPresetId = ref('')

const activePresetId = computed(() => {
  const conversation = convStore.activeConversation
  return conversation ? conversation.presetId || 'standard' : ''
})
const hasActiveGoal = computed(() => goalStore.goals.some((goal) =>
  ['active', 'paused', 'blocked', 'awaiting_review'].includes(goal.status)))
const availability = computed(() => ({
  activeId: activePresetId.value,
  hasActivePlan: !!planStore.activePlan,
  hasActiveGoal: hasActiveGoal.value,
}))
const legacyActive = computed(() => presets.value.find((preset) =>
  preset.id === activePresetId.value && !preset.selectable))

function switchReason(preset: PresetDTO): string {
  return presetSwitchDisabledReason(preset, availability.value)
}

async function applyPreset(preset: PresetDTO) {
  const reason = switchReason(preset)
  if (reason || applyingPresetId.value || !convStore.activeId || !preset.selectable || preset.id === activePresetId.value) return
  applyingPresetId.value = preset.id
  try {
    await convStore.setConversationPreset(preset.id)
  } catch (error) {
    message.error(`应用能力预设失败：${error instanceof Error ? error.message : String(error)}`)
  } finally {
    applyingPresetId.value = ''
  }
}

onMounted(load)
</script>

<style scoped>
.preset-panel { display: grid; gap: var(--w-space-3); }
.hint, .loading, .empty { margin: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.legacy-notice, .load-error {
  margin: 0;
  padding: var(--w-space-2) var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.load-error { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); }
.preset-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: var(--w-space-3); }
.preset-card {
  display: flex;
  flex-direction: column;
  gap: var(--w-space-2);
  min-width: 0;
  padding: var(--w-space-4);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
}
.preset-card.active { border-color: var(--w-color-primary); }
.preset-card-head { display: flex; align-items: center; gap: var(--w-space-2); }
.preset-icon {
  display: grid;
  place-items: center;
  width: var(--w-space-8);
  height: var(--w-space-8);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-primary-soft);
  color: var(--w-color-primary);
  font-size: var(--w-font-size-lg);
}
.preset-title { display: flex; flex-wrap: wrap; align-items: center; gap: var(--w-space-2); min-width: 0; }
.preset-title strong { font-size: var(--w-font-size-lg); font-weight: 600; }
.current-badge { color: var(--w-color-selected-text); font-size: var(--w-font-size-sm); }
.preset-description { margin: 0; color: var(--w-color-text-2); line-height: 1.6; }
.preset-capabilities { display: flex; flex-wrap: wrap; gap: var(--w-space-1); }
.preset-capabilities span {
  padding: 0 var(--w-space-2);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  line-height: 1.8;
}
.preset-card-actions { display: flex; flex-direction: column; align-items: flex-end; gap: var(--w-space-1); margin-top: auto; }
.preset-unavailable { margin: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); text-align: right; }
@media (max-width: 720px) {
  .preset-grid { grid-template-columns: 1fr; }
}
</style>
