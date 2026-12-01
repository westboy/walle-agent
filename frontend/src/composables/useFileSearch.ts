import { onBeforeUnmount, ref, watch, type Ref } from 'vue'
import { FileService, type FileEntryDTO } from '@/api'

export function useFileSearch(query: Ref<string>) {
  const results = ref<FileEntryDTO[]>([])
  const loading = ref(false)
  let timer: ReturnType<typeof setTimeout> | undefined
  let requestId = 0

  watch(query, (value) => {
    if (timer) clearTimeout(timer)
    const keyword = value.trim()
    const currentRequest = ++requestId
    if (!keyword) {
      results.value = []
      loading.value = false
      return
    }

    loading.value = true
    timer = setTimeout(async () => {
      try {
        const items = await FileService.SearchFiles(keyword)
        if (currentRequest === requestId) results.value = items
      } catch {
        if (currentRequest === requestId) results.value = []
      } finally {
        if (currentRequest === requestId) loading.value = false
      }
    }, 150)
  }, { immediate: true })

  onBeforeUnmount(() => {
    if (timer) clearTimeout(timer)
    requestId++
  })

  return { results, loading }
}
