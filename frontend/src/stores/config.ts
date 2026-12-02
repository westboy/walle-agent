/* 配置 Store：Provider 列表 / 端点模板 / 默认模型引用。 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { ConfigService } from '@/api'

export const useConfigStore = defineStore('config', () => {
  const providers = ref<any[]>([])
  const templates = ref<any[]>([])
  const defaultModelRef = ref('')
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
    providers.value = await ConfigService.ListProviders()
    templates.value = await ConfigService.ListProviderTemplates()
    if (!defaultModelRef.value) {
      const first = availableModels()[0]
      if (first) defaultModelRef.value = first.ref
    }
    loaded.value = true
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

  return { providers, templates, defaultModelRef, loaded, availableModels, load, save, remove, test, hasProvider }
})
