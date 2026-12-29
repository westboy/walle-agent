/* UsageView：用量与费用设置节，显示同一日期范围内的分组统计。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <div class="usage-head-row">
        <div class="usage-head-text">
          <h2 class="settings-section-title">用量与费用</h2>
          <p class="settings-section-desc">按日期查看各模型的 Token 用量。API Key 费用按调用时的价格估算，订阅账户不折算 API 费用。</p>
        </div>
        <div class="range-picker">
          <n-date-picker v-model:value="fromTs" type="date" size="small" placeholder="开始日期" />
          <span class="range-sep">至</span>
          <n-date-picker v-model:value="toTs" type="date" size="small" placeholder="结束日期" />
          <n-button size="small" quaternary :loading="usageStore.loading" @click="reload">
            <template #icon><Icon name="refresh" /></template>
            刷新
          </n-button>
        </div>
      </div>
    </header>

    <div class="settings-section-body">
      <p v-if="rangeError || usageStore.error" role="alert" class="stat-sub">{{ rangeError || usageStore.error }}</p>
      <n-alert
        v-if="unpricedModels.length"
        type="warning"
        :bordered="false"
        title="存在未配置价格的模型"
      >
        {{ unpricedModels.join('、') }}。费用显示已计价部分。
      </n-alert>

      <!-- 统计卡行：总 Token / 总成本 / 涉及模型，横条省略号数字一眼扫完 -->
      <div class="stat-grid">
        <div class="stat-card">
          <div class="stat-head">
            <Icon name="zap" />
            <span class="stat-label">总 Token</span>
          </div>
          <p class="stat-value">{{ metricNumber(summary?.totalTokens) }}</p>
          <p class="stat-sub">输入 {{ metricNumber(summary?.knownInputTokens) }} · 输出 {{ metricNumber(summary?.knownOutputTokens) }}</p>
        </div>
        <div class="stat-card">
          <div class="stat-head">
            <Icon name="chart" />
            <span class="stat-label">已计价费用（估算）</span>
          </div>
          <ul v-if="summary?.costs.length" class="cost-values">
            <li v-for="cost in summary.costs" :key="cost.currency">{{ metricCost(cost.amount, cost.currency) }}</li>
          </ul>
          <p v-else class="stat-sub">暂无已计价费用</p>
          <p v-if="summary?.unpricedRequests" class="stat-sub">{{ metricNumber(summary.unpricedRequests) }} 次请求未计价</p>
          <p v-if="summary?.subscriptionRequests" class="stat-sub">{{ metricNumber(summary.subscriptionRequests) }} 次订阅账户请求 · API 费用不适用</p>
          <p v-if="(summary?.legacyCostUnknownCurrency ?? 0) > 0" class="stat-sub">
            旧费用估算 {{ metricCost(summary?.legacyCostUnknownCurrency, '') }}（币种未知）
          </p>
          <p v-if="summary?.legacyCostUnknownCurrencyRecords" class="stat-sub">
            币种未知的旧计价记录 {{ metricNumber(summary.legacyCostUnknownCurrencyRecords) }} 条
          </p>
        </div>
        <div class="stat-card">
          <div class="stat-head">
            <Icon name="cpu" />
            <span class="stat-label">记录覆盖</span>
          </div>
          <p class="stat-value">{{ metricNumber(summary?.recordedRequests) }}</p>
          <p class="stat-sub">已记录请求</p>
          <p v-if="summary?.legacyRecords" class="stat-sub">旧用量记录 {{ metricNumber(summary.legacyRecords) }} 条</p>
          <p v-if="summary?.incompleteRequests" class="stat-sub">{{ metricNumber(summary.incompleteRequests) }} 次请求用量未完整上报</p>
        </div>
      </div>

      <!-- 按模型（分区标签已由弹窗分类导航承担，内容平铺） -->
      <div v-if="summary?.byModel.length" class="list-rows">
        <div v-for="m in summary.byModel" :key="`${m.providerId}::${m.model}`" class="list-row">
          <div class="list-row-main">
            <p class="list-row-title model-name" :title="`${m.providerId}::${m.model}`">{{ m.model }}</p>
            <p class="list-row-sub">输入 {{ metricNumber(m.knownInputTokens) }} · 输出 {{ metricNumber(m.knownOutputTokens) }}</p>
          </div>
          <div class="row-metrics">
            <span v-for="cost in m.costs" :key="cost.currency">{{ metricCost(cost.amount, cost.currency) }}</span>
            <span v-if="!m.costs.length">未计价</span>
            <span v-if="m.subscriptionRequests" class="subscription-note">订阅额度内，API 费用不适用</span>
          </div>
        </div>
      </div>
      <EmptyState v-else icon="cpu" title="区间内暂无按模型用量" description="调整日期范围，或发起新的模型调用后再查看。" />

      <!-- 按日（分区标签已由弹窗分类导航承担，内容平铺） -->
      <div v-if="summary?.byDay.length" class="list-rows">
        <div v-for="d in summary.byDay" :key="d.day" class="list-row">
          <div class="list-row-main">
            <p class="list-row-title model-name">{{ d.day.slice(0, 10) }}</p>
            <p class="list-row-sub">输入 {{ metricNumber(d.knownInputTokens) }} · 输出 {{ metricNumber(d.knownOutputTokens) }}</p>
          </div>
          <div class="row-metrics">
            <span v-for="cost in d.costs" :key="cost.currency">{{ metricCost(cost.amount, cost.currency) }}</span>
            <span v-if="!d.costs.length">未计价</span>
            <span v-if="d.subscriptionRequests" class="subscription-note">订阅额度内，API 费用不适用</span>
          </div>
        </div>
      </div>
      <EmptyState v-else icon="calendar" title="区间内暂无按日用量" description="调整日期范围，或发起新的模型调用后再查看。" />

      <!-- 对话 TopN（分区标签已由弹窗分类导航承担，内容平铺） -->
      <div v-if="summary && usageStore.conversations.length" class="list-rows">
        <div v-for="c in usageStore.conversations" :key="c.conversationId || c.title" class="list-row">
          <div class="list-row-main">
            <p class="list-row-title" :title="c.conversationId">{{ c.title || '未关联对话' }}</p>
            <p class="list-row-sub">输入 {{ metricNumber(c.knownInputTokens) }} · 输出 {{ metricNumber(c.knownOutputTokens) }}</p>
          </div>
          <div class="row-metrics">
            <span v-for="cost in c.costs" :key="cost.currency">{{ metricCost(cost.amount, cost.currency) }}</span>
            <span v-if="!c.costs.length">未计价</span>
            <span v-if="c.subscriptionRequests" class="subscription-note">订阅额度内，API 费用不适用</span>
          </div>
        </div>
      </div>
      <EmptyState v-else icon="chat" title="区间内暂无对话用量" description="调整日期范围，或发起新的模型调用后再查看。" />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useUsageStore } from '@/stores/usage'
import { metricCost, metricNumber } from '@/composables/observabilityFormat'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/Icon.vue'

const usageStore = useUsageStore()

// 默认近 30 天（含今天）
const today = new Date()
const thirtyDaysAgo = new Date(today.getTime() - 29 * 24 * 3600 * 1000)
const fromTs = ref<number | null>(thirtyDaysAgo.getTime())
const toTs = ref<number | null>(today.getTime())

const rangeError = computed(() => {
  if (fromTs.value == null || toTs.value == null) return '请选择开始和结束日期。'
  return utcDay(fromTs.value) > utcDay(toTs.value) ? '开始日期须早于或等于结束日期。' : ''
})
const summary = computed(() => rangeError.value ? null : usageStore.summary)
const unpricedModels = computed(() => summary.value?.unpricedModels ?? [])

function utcDay(ts: number) {
  const d = new Date(ts)
  return new Date(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate())).toISOString()
}
async function reload() {
  if (fromTs.value == null || toTs.value == null || rangeError.value) return
  await usageStore.load(utcDay(fromTs.value), utcDay(toTs.value))
}

watch([fromTs, toTs], reload)

onMounted(reload)
</script>

<style scoped>
/* 节头行：标题文案居左，日期范围与刷新操作居右（沿用原 PageHeader 的对齐方式） */
.usage-head-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--w-space-4); }
.usage-head-text { display: flex; flex-direction: column; gap: 2px; min-width: 0; }

/* 统计卡：surface 容器 + 大号等宽数字 + 次级标签，数字列走 mono 便于对齐比较 */
.range-picker { display: flex; flex-wrap: wrap; align-items: center; gap: var(--w-space-2); min-width: 0; }
.range-sep { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.stat-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(200px, 100%), 1fr));
  gap: var(--w-space-3);
}
.stat-card {
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  padding: var(--w-space-4);
  display: flex; flex-direction: column; gap: var(--w-space-1);
}
.stat-head { display: flex; align-items: center; gap: var(--w-space-2); color: var(--w-color-text-3); }
.stat-head .w-icon { font-size: 14px; color: var(--w-color-primary); }
.stat-label { font-size: var(--w-font-size-sm); }
.stat-value {
  font-family: var(--w-font-mono);
  font-size: 24px; font-weight: 600; line-height: 1.2;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.stat-sub { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }

.model-name { font-family: var(--w-font-mono); font-weight: 500; }
.row-metrics, .cost-values { display: grid; gap: var(--w-space-1); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.row-metrics { max-width: 45%; text-align: right; font-size: var(--w-font-size-sm); }
.subscription-note { color: var(--w-color-text-3); }
.cost-values { margin: 0; padding: 0; list-style: none; }
</style>
