import { computed, ref } from 'vue'

export type ComposerActionMode = 'plan' | 'goal'

const chips = {
  plan: { key: 'plan', label: '计划', icon: 'file-text' },
  goal: { key: 'goal', label: '目标', icon: 'target' },
} as const

export function useComposerActionMode() {
  const selected = ref<ComposerActionMode | null>(null)
  const chip = computed(() => selected.value ? chips[selected.value] : null)
  const planAction = computed(() => selected.value === 'plan')
  const goalAction = computed(() => selected.value === 'goal')

  function select(mode: ComposerActionMode) {
    selected.value = mode
  }

  function clear() {
    selected.value = null
  }

  return { chip, planAction, goalAction, select, clear }
}
