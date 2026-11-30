/* 用量报表 Store：区间汇总（总量/按模型/按日）+ 会话用量 TopN。
 * 价格为写入时估算（storage.UsageRepo.Create 查 model_prices），报表只读聚合；
 * 未定价模型由后端汇总进 unpricedModels，前端标注提示。 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { UsageService } from '@/api'

/** 区间汇总（与 UsageService.Summary 返回同构，经 @/api 推导）。 */
export type UsageSummary = NonNullable<Awaited<ReturnType<typeof UsageService.Summary>>>
/** 会话用量行（与 UsageService.ByConversation 返回元素同构）。 */
export type ConversationUsage = Awaited<ReturnType<typeof UsageService.ByConversation>>[number]

export const useUsageStore = defineStore('usage', () => {
  const summary = ref<UsageSummary | null>(null)
  const conversations = ref<ConversationUsage[]>([])
  const loading = ref(false)

  /** from/to 为 RFC3339 字符串；后端按 UTC 日界对齐（from 当天 00:00、to 当天 23:59:59）。 */
  async function load(from: string, to: string) {
    loading.value = true
    try {
      const [s, convs] = await Promise.all([
        UsageService.Summary(from, to),
        UsageService.ByConversation(10),
      ])
      summary.value = s
      conversations.value = convs
    } finally {
      loading.value = false
    }
  }

  return { summary, conversations, loading, load }
})
