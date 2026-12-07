/* 用量报表 Store：从同一份区间快照读取总量、模型、日期与会话汇总。 */
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { UsageService } from '@/api'

/** 区间汇总（与 UsageService.Summary 返回同构，经 @/api 推导）。 */
export type UsageSummary = NonNullable<Awaited<ReturnType<typeof UsageService.Summary>>>
export const useUsageStore = defineStore('usage', () => {
  const summary = ref<UsageSummary | null>(null)
  const conversations = computed(() => summary.value?.byConversation ?? [])
  const loading = ref(false)
  const error = ref('')
  let request = 0
  let range = ''

  /** from/to 是界面选定的 UTC 日，后端统一换算为左闭右开区间。 */
  async function load(from: string, to: string) {
    const attempt = ++request
    const nextRange = from + '|' + to
    if (range !== nextRange) summary.value = null
    range = nextRange
    loading.value = true
    error.value = ''
    try {
      const result = await UsageService.Summary(from, to)
      if (attempt === request) summary.value = result
    } catch (cause: unknown) {
      if (attempt === request) error.value = cause instanceof Error ? cause.message : String(cause)
    } finally {
      if (attempt === request) loading.value = false
    }
  }

  return { summary, conversations, loading, error, load }
})
