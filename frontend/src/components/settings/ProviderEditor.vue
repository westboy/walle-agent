<template>
  <ModelCatalogPicker v-if="browsing" :base-url="form.baseUrl" :fill-endpoint="fillEndpoint"
    :configured="configured" @back="browsing = false" @apply="importSelection" />
  <section v-else class="editor">
    <header class="toolbar">
      <n-button size="small" quaternary @click="emit('close')">返回</n-button>
      <strong>{{ account ? '编辑供应商' : '添加供应商' }}</strong>
      <n-tag size="small" :bordered="false">OpenAI 兼容</n-tag>
      <span class="spacer"></span>
      <span class="muted">{{ form.enabled ? '已启用' : '已停用' }}</span>
      <n-switch v-model:value="form.enabled" size="small" aria-label="启用供应商" />
      <n-button size="small" type="primary" :loading="saving" @click="save">保存</n-button>
    </header>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div class="fields">
      <label>供应商名称
        <n-input v-model:value="form.name" placeholder="例如 StepFun 工作账号" />
      </label>
      <label v-if="!account">内置模板
        <n-select v-model:value="template" :options="templateOptions" placeholder="自定义" @update:value="applyTemplate" />
      </label>
      <div v-else class="account-id">账号 ID <code>{{ account.id }}</code></div>
      <label class="wide">接口地址
        <n-input v-model:value="form.baseUrl" placeholder="https://api.example.com/v1" />
      </label>
      <label class="wide">API 密钥
        <n-input v-model:value="form.apiKey" type="password" show-password-on="click" autocomplete="off"
          :placeholder="account?.hasKey ? '已保存在系统安全存储，留空保持不变' : '保存到系统安全存储，本地免密端点可留空'" />
      </label>
    </div>
    <div class="toolbar">
      <strong>模型</strong><span class="muted">{{ rows.length }} 个</span>
      <span class="spacer"></span>
      <n-button size="small" secondary @click="browsing = true">
        <template #icon><Icon name="download" /></template>从 models.dev 导入
      </n-button>
      <n-button size="small" @click="rows.push(draftModel())">手动添加</n-button>
    </div>
    <div class="models">
      <div v-if="!rows.length" class="empty muted">从目录导入模型参数，或手动填写模型 ID 和上下文。</div>
      <div v-else class="grid headings muted"><span>模型 ID</span><span>用途</span><span>上下文</span><span>显示名</span></div>
      <div v-for="(row, i) in rows" :key="i" class="model">
        <div class="grid">
          <n-input v-model:value="row.id" size="small" placeholder="模型 ID" aria-label="模型 ID" />
          <n-select :value="row.type || null" :options="modelTypes" size="small" aria-label="模型用途"
            placeholder="旧版未分类（按对话兼容）" @update:value="row.type = $event" />
          <n-input-number v-model:value="row.contextWindow" :min="1" :precision="0" :show-button="false"
            size="small" placeholder="未知" aria-label="上下文上限" />
          <n-input v-model:value="row.name" size="small" placeholder="同模型 ID" aria-label="显示名" />
          <div class="buttons">
            <n-button quaternary size="tiny" aria-label="模型参数" title="输入、输出与推理强度"
              :aria-expanded="expanded === row" :type="expanded === row ? 'primary' : 'default'" @click="expanded = expanded === row ? null : row">
              <template #icon><Icon name="sliders" /></template>
            </n-button>
            <n-button quaternary size="tiny" aria-label="移除模型" title="移除模型" @click="rows.splice(i, 1)">
              <template #icon><Icon name="trash" /></template>
            </n-button>
          </div>
        </div>
        <div v-if="expanded === row" class="fields advanced">
          <label>独立输入上限
            <n-input-number v-model:value="row.inputTokenLimit" size="small" :min="1" :precision="0" :show-button="false" placeholder="未知" />
          </label>
          <label>输出上限
            <n-input-number v-model:value="row.outputTokenLimit" size="small" :min="1" :precision="0" :show-button="false" placeholder="未知" />
          </label>
          <label>支持的推理等级
            <n-select :value="row.reasoningEfforts" :options="effortOptions" size="small" multiple
              placeholder="未声明" @update:value="setEfforts(row, $event)" />
          </label>
          <label>默认推理等级
            <n-select :value="row.reasoningEffort || null" :disabled="!row.reasoningEfforts.length"
              :options="row.reasoningEfforts.map(value => ({ value, label: effortLabel(value) }))"
              clearable size="small" placeholder="由供应商决定" @update:value="row.reasoningEffort = $event ?? ''" />
          </label>
          <label>图片输入
            <n-select v-model:value="row.imageOverride" size="small" :options="imageOptions(row)" />
          </label>
          <label>其他能力
            <n-select :value="row.capabilities.filter(c => c !== 'vision')" :options="capabilities" multiple size="small"
              placeholder="未声明" @update:value="row.capabilities = row.capabilities.filter(c => c === 'vision').concat($event)" />
          </label>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import type { CatalogProvider, ModelMeta, ProviderDTO } from '@/api'
import { draftModel, effortLabel, effortOptions, importModels, saveModels, type ModelDraft } from '@/composables/modelCatalog'
import { useConfigStore } from '@/stores/config'
import ModelCatalogPicker from './ModelCatalogPicker.vue'
import Icon from '../Icon.vue'

const props = defineProps<{ account?: ProviderDTO; browse?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const config = useConfigStore()
const browsing = ref(props.browse)
const saving = ref(false)
const error = ref('')
const template = ref<string | null>(null)
const expanded = ref<ModelDraft | null>(null)
const form = reactive({ name: props.account?.name ?? '', baseUrl: props.account?.baseUrl ?? '',
  apiKey: '', enabled: props.account?.enabled ?? true })
const rows = ref((props.account?.models ?? []).map(draftModel))
const configured = computed(() => new Set(rows.value.map(row => row.id.trim())))
const fillEndpoint = computed(() => !props.account && !form.baseUrl.trim() && !form.apiKey)
const templateOptions = computed(() => config.templates.map(t => ({ value: t.name, label: t.name })))
const capabilities = [{ value: 'tools', label: '工具' }, { value: 'reasoning', label: '推理' }]
const modelTypes = [{ value: 'chat', label: '对话' }, { value: 'embedding', label: '嵌入' }]

function imageOptions(row: ModelDraft) {
  const declared = row.inputModalities?.length
    ? (row.inputModalities.includes('image') ? '目录支持' : '目录不支持')
    : (row.capabilities.includes('vision') ? '原配置支持' : '未确认')
  return [{ value: '', label: '自动 · ' + declared }, { value: 'allow', label: '允许图片' }, { value: 'deny', label: '禁止图片' }]
}

function applyTemplate(name: string) {
  const preset = config.templates.find(t => t.name === name)
  if (!preset) return
  if (form.baseUrl !== preset.baseUrl) form.apiKey = ''
  form.name = preset.name
  form.baseUrl = preset.baseUrl
  rows.value = preset.models.map(draftModel)
}

function importSelection(source: CatalogProvider, models: ModelMeta[]) {
  if (fillEndpoint.value) form.baseUrl = source.baseUrl
  if (!form.name) form.name = source.name
  rows.value = importModels(rows.value, models)
  expanded.value = null
  browsing.value = false
}

function setEfforts(row: ModelDraft, values: string[]) {
  row.reasoningEfforts = values
  if (!values.includes(row.reasoningEffort)) row.reasoningEffort = ''
}

async function save() {
  if (!form.name.trim() || !form.baseUrl.trim()) {
    error.value = '请填写供应商名称和接口地址'
    return
  }
  saving.value = true
  error.value = ''
  try {
    await config.save({ ...form, id: props.account?.id ?? '', type: props.account?.type || 'openai-compatible',
      name: form.name.trim(), baseUrl: form.baseUrl.trim(), models: saveModels(rows.value) })
    emit('close')
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : '供应商保存失败，请检查配置'
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.editor { display: grid; gap: var(--w-space-4); container-type: inline-size; }
.toolbar, .buttons { display: flex; align-items: center; gap: var(--w-space-2); flex-wrap: wrap; }
header { position: sticky; top: calc(-1 * var(--w-space-6)); background: var(--w-color-surface); padding-block: var(--w-space-2); z-index: 2; }
.spacer { flex: 1; }
.muted, code { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.error { font-size: var(--w-font-size-sm); color: var(--w-color-danger-text); }
.fields { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: var(--w-space-3); }
.fields label, .account-id { display: grid; align-content: start; gap: var(--w-space-1); font-size: var(--w-font-size-sm); color: var(--w-color-text-2); }
.account-id code { font-family: var(--w-font-mono); overflow-wrap: anywhere; }
.wide { grid-column: 1/-1; }
.models { display: grid; gap: var(--w-space-2); }
.empty { text-align: center; background: var(--w-color-surface-2); padding: var(--w-space-6); border-radius: var(--w-radius-md); }
.grid { display: grid; grid-template-columns: minmax(0, 1.3fr) minmax(104px,.6fr) minmax(100px,.7fr) minmax(0,1fr) 56px; align-items: center; gap: var(--w-space-2); }
.buttons { flex-wrap: nowrap; gap: var(--w-space-1); }
.advanced { background: var(--w-color-surface-2); padding: var(--w-space-3); border-radius: var(--w-radius-sm); margin-top: var(--w-space-2); }
@container (max-width: 460px) {
  .fields, .grid { grid-template-columns: 1fr; }
  .headings { display: none; }
  .model { border-top: 1px solid var(--w-color-border); padding-top: var(--w-space-2); }
}
</style>
