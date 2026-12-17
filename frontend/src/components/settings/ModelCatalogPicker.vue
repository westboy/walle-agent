<template>
  <section class="catalog">
    <header class="toolbar">
      <n-button size="small" quaternary @click="emit('back')">返回</n-button>
      <strong>models.dev 模型目录</strong>
      <span class="muted" v-if="updated">{{ updated }} 同步</span>
      <n-button size="small" secondary :loading="loading" @click="load(true)">
        <template #icon><Icon name="refresh" /></template>刷新
      </n-button>
    </header>
    <p class="muted">仅展示 OpenAI 兼容的对话与嵌入模型。目录不需要密钥，实际可用模型以账号权限为准。</p>
    <p v-if="error" role="alert">{{ error }}{{ providers.length ? '，已保留上次同步的目录。' : '，请刷新重试或返回手动添加。' }}</p>
    <template v-if="source">
      <div class="endpoint">
        <n-button size="small" secondary @click="sourceId = undefined">{{ source.name }} · 更换</n-button>
        <code>{{ source.baseUrl }}</code>
        <span v-if="!fillEndpoint && !matches" class="notice">仅导入模型，保留本地地址</span>
      </div>
      <div class="filters">
        <n-input v-model:value="query" clearable placeholder="搜索模型名称或 ID" aria-label="搜索目录模型" />
        <n-select v-model:value="typeFilter" :options="typeOptions" class="type-filter" aria-label="模型用途" />
      </div>
      <div class="results">
        <label v-for="m in filtered" :key="m.meta.id" class="result" :class="{ checked: selected.includes(m.meta.id) }">
          <input v-model="selected" type="checkbox" :value="m.meta.id" />
          <span class="details">
            <span class="name">{{ m.meta.name }} <small v-if="configured.has(m.meta.id)">更新参数</small></span>
            <code>{{ m.meta.id }}</code>
            <span class="muted">{{ modelTypeLabel(m.meta.type) }}{{ features(m.meta) ? ' · ' + features(m.meta) : '' }}</span>
          </span>
          <span class="limits">
            <span>上下文 {{ limit(m.meta.contextWindow) }} · 输出 {{ limit(m.meta.outputTokenLimit) }}</span>
            <span v-if="m.inputPrice != null && m.outputPrice != null" class="muted">输入 ${{ m.inputPrice }} · 输出 ${{ m.outputPrice }}</span>
          </span>
        </label>
        <p v-if="!filtered.length" class="empty">没有匹配的模型</p>
      </div>
      <footer class="toolbar">
        <span class="muted">参考价为美元 / 百万 Token，未计缓存或阶梯价。</span>
        <n-button type="primary" size="small" :disabled="!selected.length || loading" @click="apply">
          导入所选{{ selected.length ? ' (' + selected.length + ')' : '' }}
        </n-button>
      </footer>
    </template>
    <template v-else-if="providers.length">
      <n-input v-model:value="providerQuery" clearable placeholder="搜索供应商、套餐或地址，如 StepFun" aria-label="搜索目录供应商" />
      <div class="results">
        <button v-for="p in visibleProviders" :key="p.id" type="button" class="result provider" @click="sourceId = p.id">
          <span class="details"><strong>{{ p.name }}</strong><code>{{ p.baseUrl }}</code></span>
          <span class="limits">{{ p.models.length }} 个模型</span>
          <Icon name="chevron-right" />
        </button>
        <p v-if="!visibleProviders.length" class="empty">没有匹配的供应商，可返回手动添加。</p>
      </div>
    </template>
    <p v-else-if="loading" class="empty" role="status">正在获取 models.dev 公开目录…</p>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import type { CatalogProvider, ModelMeta } from '@/api'
import { catalogMatch, effortLabel, modelTypeLabel } from '@/composables/modelCatalog'
import { metricNumber } from '@/composables/observabilityFormat'
import { useConfigStore } from '@/stores/config'
import Icon from '../Icon.vue'

const props = defineProps<{ baseUrl: string; fillEndpoint: boolean; configured: Set<string> }>()
const emit = defineEmits<{ back: []; apply: [source: CatalogProvider, models: ModelMeta[]] }>()
const config = useConfigStore()
const loading = ref(false)
const error = ref('')
const query = ref('')
const providerQuery = ref('')
const typeFilter = ref('all')
const typeOptions = [{ value: 'all', label: '全部用途' }, { value: 'chat', label: '对话' }, { value: 'embedding', label: '嵌入' }]
const selected = ref<string[]>([])
const sourceId = ref<string | undefined>()
const providers = computed(() => config.catalog?.providers ?? [])
const updated = computed(() => config.catalog?.updatedAt ? new Date(config.catalog.updatedAt).toLocaleString('zh-CN') : '')
const visibleProviders = computed(() => {
  const q = providerQuery.value.trim().toLowerCase()
  return providers.value.filter(p => [p.id, p.name, p.baseUrl].some(text => text.toLowerCase().includes(q)))
})
const source = computed(() => providers.value.find(p => p.id === sourceId.value))
const matches = computed(() => source.value && catalogMatch([source.value], props.baseUrl))
const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return source.value?.models.filter(m => {
    if (typeFilter.value !== 'all' && m.meta.type !== typeFilter.value) return false
    return (m.meta.id + ' ' + m.meta.name).toLowerCase().includes(q)
  }) ?? []
})

function limit(value?: number) {
  return value ? metricNumber(value) : '未知'
}

function features(meta: ModelMeta) {
  const labels: Record<string, string> = { tools: '工具', vision: '图像输入', reasoning: '推理' }
  const caps = meta.capabilities.map(key => labels[key] ?? key)
  if (meta.reasoningEfforts?.length) caps.push(meta.reasoningEfforts.map(effortLabel).join(' / '))
  return caps.join(' · ')
}

watch(sourceId, () => { selected.value = []; query.value = '' })
watch(typeFilter, () => { selected.value = [] })
async function load(refresh = false) {
  loading.value = true
  error.value = ''
  try {
    await config.loadCatalog(refresh)
    if (!source.value) sourceId.value = catalogMatch(providers.value, props.baseUrl)
  } catch {
    error.value = '无法同步 models.dev'
  } finally {
    loading.value = false
  }
}
onMounted(() => load())

function apply() {
  if (!source.value) return
  const models = source.value.models.filter(m => selected.value.includes(m.meta.id)).map(m => m.meta)
  emit('apply', source.value, models)
}
</script>

<style scoped>
.catalog { display: flex; flex-direction: column; gap: var(--w-space-3); min-height: 0; height: 100%; }
.toolbar, .endpoint, .filters { display: flex; align-items: center; flex-wrap: wrap; gap: var(--w-space-2); }
.toolbar > :last-child { margin-left: auto; }
.filters { flex-wrap: nowrap; }
.type-filter { flex: 0 0 128px; }
.provider { width: 100%; text-align: left; font: inherit; color: inherit; background: transparent; border: 0; }
.provider strong { font-weight: var(--w-font-weight-medium); }
.provider .w-icon { color: var(--w-color-text-3); }
.muted, code, .limits, .notice, .empty { font-size: var(--w-font-size-xs); color: var(--w-color-text-3); }
code { font-family: var(--w-font-mono); overflow-wrap: anywhere; }
.notice, small { color: var(--w-color-link); }
[role="alert"] { color: var(--w-color-danger-text); }
.results { flex: 1 1 auto; min-height: 135px; overflow-y: auto; border-block: 1px solid var(--w-color-border); }
.result { display: flex; align-items: center; gap: var(--w-space-3); padding: var(--w-space-3) var(--w-space-2); cursor: pointer; }
.result + .result { border-top: 1px solid var(--w-color-border); }
.result:hover { background: var(--w-color-surface-2); }
.checked { background: var(--w-color-primary-soft); }
input { accent-color: var(--w-color-primary); width: 16px; height: 16px; flex: none; }
[data-theme="dark"] input { color-scheme: dark; }
.details, .limits { display: grid; gap: 3px; min-width: 0; overflow-wrap: anywhere; }
.name { font-weight: var(--w-font-weight-medium); }
.limits { flex: 0 0 auto; margin-left: auto; text-align: right; color: var(--w-color-text-2); }
.empty { text-align: center; padding: var(--w-space-8) 0; }
@media (max-width: 760px) {
  .result { display: grid; grid-template-columns: 16px 1fr; }
  .limits { grid-column: 2; text-align: left; margin-left: 0; }
}
</style>
