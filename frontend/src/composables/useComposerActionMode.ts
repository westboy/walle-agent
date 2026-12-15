import { computed, ref } from 'vue'

const chips = {
  plan: { key: 'plan', label: '制定计划', exitLabel: '退出计划模式', icon: 'file-text',
    title: '下一条消息先出计划，确认后实施', placeholder: '你想完成什么？我会先制定计划' },
  goal: { key: 'goal', label: '目标模式', exitLabel: '退出目标模式', icon: 'target',
    title: '提交后可能立即执行多轮，需要你决定时会提示你', placeholder: '描述目标和完成标准，按 Enter 提交' },
  compare: { key: 'compare', label: '多模型对比', exitLabel: '退出多模型对比', icon: 'columns',
    title: '同时比较多个模型的回答，不调用工具', placeholder: '输入问题，对比所选模型的回答' },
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
