/* UsageView：用量与成本设置节（设置弹窗内嵌，SettingsDialog「数据」分类）。
 * 原整页的 PageHeader 已改为 .settings-section-head 内联标题（日期范围与刷新按钮收入头部右侧）；
 * 按模型 / 按日 / 会话的 .page-section 分区标签行已删除——分组导航由弹窗左侧分类承担，
 * 统计卡行与三个列表平铺进 .settings-section-body。业务逻辑与交互保持不变（设计 M5 D9）。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <div class="usage-head-row">
        <div class="usage-head-text">
          <h2 class="settings-section-title">用量报表</h2>
          <p class="settings-section-desc">按日期区间查看 Token 用量与成本估算（价格为写入时快照）</p>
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
      <n-alert
        v-if="unpricedModels.length"
        type="warning"
        :bordered="false"
        title="存在未配置价格的模型"
      >
        以下模型的用量成本记为 0（可在价格表补齐）：{{ unpricedModels.join('、') }}
      </n-alert>

      <!-- 统计卡行：总 Token / 总成本 / 涉及模型，横条省略号数字一眼扫完 -->
      <div class="stat-grid">
        <div class="stat-card">
          <div class="stat-head">
            <Icon name="zap" />
            <span class="stat-label">总 Token</span>
          </div>
          <p class="stat-value">{{ totalTokens.toLocaleString() }}</p>
          <p class="stat-sub">输入 {{ (summary?.inputTokens ?? 0).toLocaleString() }} · 输出 {{ (summary?.outputTokens ?? 0).toLocaleString() }}</p>
        </div>
        <div class="stat-card">
          <div class="stat-head">
            <Icon name="chart" />
            <span class="stat-label">总成本（估算）</span>
          </div>
          <p class="stat-value">{{ costText }}</p>
          <p class="stat-sub">{{ summary?.currency || 'CNY' }} · 写入时按价格表估算</p>
        </div>
        <div class="stat-card">
          <div class="stat-head">
            <Icon name="cpu" />
            <span class="stat-label">涉及模型</span>
          </div>
          <p class="stat-value">{{ summary?.byModel.length ?? 0 }}</p>
          <p class="stat-sub">未定价 {{ unpricedModels.length }} 个</p>
        </div>
      </div>

      <!-- 按模型（分区标签已由弹窗分类导航承担，内容平铺） -->
      <div v-if="summary?.byModel.length" class="list-rows">
        <div v-for="m in summary.byModel" :key="`${m.providerId}::${m.model}`" class="list-row">
          <div class="list-row-main">
            <p class="list-row-title model-name" :title="`${m.providerId}::${m.model}`">{{ m.model }}</p>
            <p class="list-row-sub">输入 {{ m.inputTokens.toLocaleString() }} · 输出 {{ m.outputTokens.toLocaleString() }}</p>
          </div>
          <div class="row-metrics">
            <span class="cost-num">{{ fmtCost(m.cost) }}</span>
            <span class="cost-track">
              <span class="cost-bar" :style="{ width: barWidth(m.cost, maxModelCost) }" />
            </span>
          </div>
        </div>
      </div>
      <EmptyState v-else icon="cpu" title="区间内暂无按模型用量" description="调整日期范围，或发起新的模型调用后再查看。" />

      <!-- 按日（分区标签已由弹窗分类导航承担，内容平铺） -->
      <div v-if="summary?.byDay.length" class="list-rows">
        <div v-for="d in summary.byDay" :key="d.day" class="list-row">
          <div class="list-row-main">
            <p class="list-row-title model-name">{{ d.day.slice(0, 10) }}</p>
            <p class="list-row-sub">输入 {{ d.inputTokens.toLocaleString() }} · 输出 {{ d.outputTokens.toLocaleString() }}</p>
          </div>
          <div class="row-metrics">
            <span class="cost-num">{{ fmtCost(d.cost) }}</span>
            <span class="cost-track">
              <span class="cost-bar" :style="{ width: barWidth(d.cost, maxDayCost) }" />
            </span>
          </div>
        </div>
      </div>
      <EmptyState v-else icon="calendar" title="区间内暂无按日用量" description="调整日期范围，或发起新的模型调用后再查看。" />

      <!-- 会话 TopN（分区标签已由弹窗分类导航承担，内容平铺） -->
      <div v-if="usageStore.conversations.length" class="list-rows">
        <div v-for="c in usageStore.conversations" :key="c.conversationId || c.title" class="list-row">
          <div class="list-row-main">
            <p class="list-row-title" :title="c.conversationId">{{ c.title || '未关联会话' }}</p>
            <p class="list-row-sub">输入 {{ c.inputTokens.toLocaleString() }} · 输出 {{ c.outputTokens.toLocaleString() }}</p>
          </div>
          <div class="row-metrics">
            <span class="cost-num">{{ fmtCost(c.cost) }}</span>
            <span class="cost-track">
              <span class="cost-bar" :style="{ width: barWidth(c.cost, maxConvCost) }" />
            </span>
          </div>
        </div>
      </div>
      <EmptyState v-else icon="chat" title="区间内暂无会话用量" description="调整日期范围，或发起新的模型调用后再查看。" />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useUsageStore } from '@/stores/usage'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/Icon.vue'

const usageStore = useUsageStore()

// 默认近 30 天（含今天）
const today = new Date()
const thirtyDaysAgo = new Date(today.getTime() - 29 * 24 * 3600 * 1000)
const fromTs = ref<number | null>(thirtyDaysAgo.getTime())
const toTs = ref<number | null>(today.getTime())

const summary = computed(() => usageStore.summary)
const totalTokens = computed(() => (summary.value?.inputTokens ?? 0) + (summary.value?.outputTokens ?? 0))
const costText = computed(() => `${fmtCost(summary.value?.cost ?? 0)} ${summary.value?.currency || 'CNY'}`)
const unpricedModels = computed(() => summary.value?.unpricedModels ?? [])
const maxModelCost = computed(() => Math.max(...(summary.value?.byModel.map((m) => m.cost) ?? [0]), 0))
const maxDayCost = computed(() => Math.max(...(summary.value?.byDay.map((d) => d.cost) ?? [0]), 0))
const maxConvCost = computed(() => Math.max(...usageStore.conversations.map((c) => c.cost), 0))

function fmtCost(cost: number) {
  return cost.toFixed(4)
}

function barWidth(cost: number, max: number) {
  if (max <= 0 || cost <= 0) return '0%'
  return `${Math.max((cost / max) * 100, 2)}%`
}

/** 时间戳 → RFC3339（UTC 日界对齐由后端兜底，这里显式取当天 00:00 / 23:59:59）。 */
function isoFrom(ts: number) {
  const d = new Date(ts)
  return new Date(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate())).toISOString()
}
function isoTo(ts: number) {
  const d = new Date(ts)
  return new Date(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate(), 23, 59, 59, 999)).toISOString()
}

async function reload() {
  if (fromTs.value == null || toTs.value == null) return
  await usageStore.load(isoFrom(fromTs.value), isoTo(toTs.value))
}

watch([fromTs, toTs], reload)

onMounted(reload)
</script>

<style scoped>
/* 节头行：标题文案居左，日期范围与刷新操作居右（沿用原 PageHeader 的对齐方式） */
.usage-head-row { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-4); }
.usage-head-text { display: flex; flex-direction: column; gap: 2px; min-width: 0; }

/* 统计卡：surface 容器 + 大号等宽数字 + 次级标签，数字列走 mono 便于对齐比较 */
.range-picker { display: flex; align-items: center; gap: var(--w-space-2); flex-shrink: 0; }
.range-sep { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.stat-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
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

/* 行内指标区：成本数字 + 占比横条（条槽用 surface-2，与 surface 容器拉开层次） */
.model-name { font-family: var(--w-font-mono); font-weight: 500; }
.row-metrics {
  display: flex; align-items: center; gap: var(--w-space-2);
  flex-shrink: 0; width: 220px;
}
.cost-num {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-sm);
  min-width: 64px; text-align: right; flex-shrink: 0;
}
.cost-track {
  flex: 1; height: 8px; border-radius: 4px;
  background: var(--w-color-surface-2); overflow: hidden;
}
.cost-bar { display: block; height: 100%; border-radius: 4px; background: var(--w-color-primary); }
</style>
