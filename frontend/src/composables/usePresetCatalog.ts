import { computed, ref } from 'vue'
import { ConfigService, type PresetDTO } from '@/api'

/* 能力预设目录：输入区与设置页共用加载、错误和重试逻辑。 */
export function usePresetCatalog() {
  const presets = ref<PresetDTO[]>([])
  const loading = ref(true)
  const loadError = ref('')
  let request = 0

  const selectablePresets = computed(() => presets.value
    .filter((preset) => preset.selectable)
    .sort((a, b) => a.order - b.order))

  async function load(): Promise<void> {
    const current = ++request
    loading.value = true
    loadError.value = ''
    try {
      const list = await ConfigService.ListPresets()
      if (current === request) presets.value = list
    } catch (error) {
      if (current === request) loadError.value = error instanceof Error ? error.message : String(error)
    } finally {
      if (current === request) loading.value = false
    }
  }

  function find(id: string): PresetDTO | undefined {
    return presets.value.find((preset) => preset.id === id)
  }

  return { presets, selectablePresets, loading, loadError, load, find }
}
