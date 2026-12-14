import { computed, ref } from 'vue'

const chips = {
  plan: { key: 'plan', label: '计划', icon: 'file-text',
    title: '下一条消息先出计划，确认后实施', placeholder: '描述要交付的结果，Enter 生成只读计划' },
  goal: { key: 'goal', label: '目标', icon: 'target',
    title: '输入目标描述，Enter 直接创建并执行', placeholder: '描述要达成的目标，Enter 直接创建并执行' },
  compare: { key: 'compare', label: '对比模式', icon: 'columns',
    title: '同时比较多个模型的回答，不调用工具', placeholder: '输入消息，将同时发送给所选模型…' },
} as const

export type ComposerActionMode = keyof typeof chips

export function useComposerActionMode() {
  const selected = ref<ComposerActionMode | null>(null)
  const requestId = ref<string | null>(null)
  const chip = computed(() => selected.value ? chips[selected.value] : null)
  const planAction = computed(() => selected.value === 'plan')
  const goalAction = computed(() => selected.value === 'goal')
  const compareMode = computed(() => selected.value === 'compare')
  const compareModels = ref<string[]>([])

  function select(mode: ComposerActionMode | null, currentModel?: string) {
    selected.value = mode
    compareModels.value = mode === 'compare' && currentModel ? [currentModel] : []
    requestId.value = mode === 'goal' ? requestId.value ?? globalThis.crypto.randomUUID() : null
  }

  function clear() {
    select(null)
  }

  return { chip, planAction, goalAction, compareMode, compareModels, requestId, select, clear }
}
