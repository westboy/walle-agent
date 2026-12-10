/* 配置 Store：Provider 列表 / 端点模板 / 默认模型引用。 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { ConfigService } from '@/api'

export type ExecutionCollapseMode = 'collapsed' | 'active' | 'expanded'

function normalizeExecutionCollapseMode(value: string): ExecutionCollapseMode {
  return value === 'active' || value === 'expanded' ? value : 'collapsed'
}

export const useConfigStore = defineStore('config', () => {
  const providers = ref<any[]>([])
  const templates = ref<any[]>([])
  const defaultModelRef = ref('')
  const executionCollapseMode = ref<ExecutionCollapseMode>('collapsed')
  const loaded = ref(false)

  // 所有可用模型：[{ref: "providerId::modelId", label}]
  const availableModels = () =>
    providers.value
      .filter((p) => p.enabled)
      .flatMap((p) =>
        (p.models ?? []).map((m: any) => ({
          ref: `${p.id}::${m.id}`,
          label: `${p.name} · ${m.name}`,
          providerName: p.name,
          modelName: m.name,
          reasoningEfforts: m.reasoningEfforts ?? [],
          reasoningEffort: m.reasoningEffort ?? '',
        })),
      )

  async function load() {
    const [providerList, templateList, collapseMode] = await Promise.all([
      ConfigService.ListProviders(),
      ConfigService.ListProviderTemplates(),
      ConfigService.GetSetting('ui.executionCollapseMode'),
    ])
    providers.value = providerList
    templates.value = templateList
    executionCollapseMode.value = normalizeExecutionCollapseMode(collapseMode)
    if (!defaultModelRef.value) {
      const first = availableModels()[0]
      if (first) defaultModelRef.value = first.ref
    }
    loaded.value = true
  }

  async function setExecutionCollapseMode(mode: ExecutionCollapseMode): Promise<void> {
    executionCollapseMode.value = mode
    await ConfigService.SetSetting('ui.executionCollapseMode', mode)
  }

  async function save(p: any) {
    await ConfigService.SaveProvider(p)
    await load()
  }

  async function remove(id: string) {
    await ConfigService.DeleteProvider(id)
    await load()
  }

  async function test(id: string) {
    return ConfigService.TestProvider(id)
  }

  const hasProvider = () => providers.value.length > 0

  return { providers, templates, defaultModelRef, executionCollapseMode, loaded, availableModels, load, setExecutionCollapseMode, save, remove, test, hasProvider }
})
