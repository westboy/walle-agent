/* 配置 Store：Provider 列表 / 端点模板 / 默认模型引用。 */
import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { ConfigService, type ModelCatalog, type ProviderDTO, type ProviderInput, type ProviderTemplate } from '@/api'
import { accountModels, supportsChatModel } from '../composables/modelCatalog'

export type ExecutionCollapseMode = 'collapsed' | 'active' | 'expanded'
export type ChatFontSize = 'standard' | 'large'

function normalizeChatFontSize(value: string): ChatFontSize {
  return value === 'large' ? 'large' : 'standard'
}

function normalizeExecutionCollapseMode(value: string): ExecutionCollapseMode {
  return value === 'expanded' || value === 'active' ? value : 'collapsed'
}

export const useConfigStore = defineStore('config', () => {
  const providers = ref<ProviderDTO[]>([])
  const templates = ref<ProviderTemplate[]>([])
  const catalog = shallowRef<ModelCatalog | null>(null)
  const defaultModelRef = ref('')
  const executionCollapseMode = ref<ExecutionCollapseMode>('collapsed')
  const aiTitle = ref(false)
  const chatFontSize = ref<ChatFontSize>('standard')
  const loaded = ref(false)

  const models = computed(() => accountModels(providers.value))
  const availableModels = () => models.value.filter(model => supportsChatModel(model.type))
  const availableEmbeddingModels = (currentRef = '') => models.value.filter(model =>
    model.type === 'embedding' || (!model.type && model.ref === currentRef))

  // 仅目录面板调用。先用本地快照，首次打开或手动刷新才联网。
  async function loadCatalog(refresh = false) {
    if (!catalog.value && !refresh) catalog.value = await ConfigService.GetModelCatalog(false)
    if (refresh || !catalog.value?.providers.length) catalog.value = await ConfigService.GetModelCatalog(true)
  }

  async function load() {
    const [providerList, templateList, collapseMode, titleMode, fontSize] = await Promise.all([
      ConfigService.ListProviders(),
      ConfigService.ListProviderTemplates(),
      ConfigService.GetSetting('ui.executionCollapseMode'),
      ConfigService.GetSetting('chat.aiTitle'),
      ConfigService.GetSetting('ui.chatFontSize'),
    ])
    providers.value = providerList
    templates.value = templateList
    executionCollapseMode.value = normalizeExecutionCollapseMode(collapseMode)
    aiTitle.value = titleMode === 'true'
    chatFontSize.value = normalizeChatFontSize(fontSize)
    const chatModels = availableModels()
    if (!chatModels.some(model => model.ref === defaultModelRef.value)) {
      defaultModelRef.value = chatModels[0]?.ref ?? ''
    }
    loaded.value = true
  }

  async function setExecutionCollapseMode(mode: ExecutionCollapseMode): Promise<void> {
    executionCollapseMode.value = mode
    await ConfigService.SetSetting('ui.executionCollapseMode', mode)
  }

  async function setChatFontSize(size: ChatFontSize): Promise<void> {
    await ConfigService.SetSetting('ui.chatFontSize', size)
    chatFontSize.value = size
  }

  async function setAITitle(enabled: boolean) {
    await ConfigService.SetSetting('chat.aiTitle', String(enabled))
    aiTitle.value = enabled
  }

  async function save(p: ProviderInput) {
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

  return { providers, templates, catalog, loadCatalog, defaultModelRef, executionCollapseMode, aiTitle, chatFontSize, loaded,
    availableModels, availableEmbeddingModels, load, setExecutionCollapseMode, setAITitle, setChatFontSize, save, remove, test, hasProvider }
})
