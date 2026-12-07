/* SettingsProvider：模型供应商设置节（从 SettingsView 原样迁入）。
 * 模板选择 / Key / 模型编辑 / 连通性测试，逻辑与交互保持不变。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">模型供应商</h2>
      <p class="settings-section-desc">模板选择 / Key / 模型编辑 / 连通性测试；密钥存系统 Keychain 不入库</p>
    </header>
    <div class="settings-section-body">
      <div class="list-rows">
        <div v-for="p in providers" :key="p.id" class="list-row provider-row">
          <div class="list-row-main">
            <div class="list-row-title provider-head">
              <span class="provider-name">{{ p.name }}</span>
              <n-tag size="small" :bordered="false" :type="p.enabled ? 'success' : 'default'">
                {{ p.enabled ? '已启用' : '已停用' }}
              </n-tag>
              <n-tag v-if="p.isLocal" size="small" :bordered="false" type="info">本地</n-tag>
            </div>
            <p class="list-row-sub provider-base">{{ p.baseUrl }}</p>
            <div class="provider-models">
              <n-tag v-for="m in p.models" :key="m.id" size="small" :bordered="false">
                {{ m.name || m.id }}
              </n-tag>
              <span v-if="!p.models?.length" class="provider-no-models">未配置模型</span>
            </div>
            <p v-if="!p.hasKey && !p.isLocal" class="provider-warn">
              <Icon name="alert" />未配置 API Key
            </p>
          </div>
          <div class="list-row-actions">
            <n-button size="tiny" @click="test(p)" :loading="testing === p.id">测试连通</n-button>
            <n-button size="tiny" @click="openEdit(p)">编辑</n-button>
            <n-button size="tiny" type="error" quaternary @click="remove(p)">删除</n-button>
            <span
              v-if="testResults[p.id]"
              class="test-result"
              :class="{ ok: testResults[p.id].ok }"
              :title="testResults[p.id].ok ? `${testResults[p.id].latencyMs}ms` : testResults[p.id].error"
            >
              {{ testResults[p.id].ok ? `✓ ${testResults[p.id].latencyMs}ms` : `✗ ${testResults[p.id].error}` }}
            </span>
          </div>
        </div>
      </div>
      <EmptyState
        v-if="!providers.length"
        icon="plug"
        title="还没有 Provider"
        description="点「添加 Provider」，选一个内置模板（DeepSeek / GLM / Kimi / OpenAI / Ollama）填入 Key 即可使用。"
      />
      <div class="section-foot">
        <n-button type="primary" size="small" @click="openNew">
          <template #icon><Icon name="plus" /></template>
          添加 Provider
        </n-button>
      </div>
    </div>

    <n-modal v-model:show="showEditor" preset="card" style="width: 560px" :title="editing.id ? '编辑 Provider' : '添加 Provider'">
      <n-form label-placement="left" label-width="80px">
        <n-form-item label="模板">
          <n-select v-model:value="templateKey" :options="templateOptions" :disabled="!!editing.id" @update:value="applyTemplate" />
        </n-form-item>
        <n-form-item label="名称">
          <n-input v-model:value="editing.name" placeholder="显示名" />
        </n-form-item>
        <n-form-item label="Base URL">
          <n-input v-model:value="editing.baseUrl" placeholder="https://api.example.com" />
        </n-form-item>
        <n-form-item label="API Key">
          <n-input v-model:value="editing.apiKey" type="password" show-password-on="click" placeholder="sk-...（留空则不修改）" />
        </n-form-item>
        <n-form-item label="模型">
          <n-dynamic-input
            v-model:value="modelRows"
            :on-create="() => ({ id: '', name: '', contextWindow: null, inputTokenLimit: null, capabilities: ['tools'], reasoningEfforts: [], reasoningEffort: '' })"
          >
            <template #default="{ value }">
              <div class="model-row">
                <n-input v-model:value="value.id" placeholder="模型 ID，如 deepseek-chat" size="small" />
                <n-input v-model:value="value.name" placeholder="显示名" size="small" />
                <n-input-number v-model:value="value.contextWindow" size="small" :min="1" :step="1024"
                  placeholder="上下文上限" aria-label="上下文上限，留空为未知" style="width: 140px" />
                <n-input-number v-model:value="value.inputTokenLimit" size="small" :min="1" :step="1024"
                  placeholder="输入上限" aria-label="独立输入上限，留空为未知" style="width: 130px" />
                <n-select
                  v-model:value="value.reasoningEfforts"
                  :options="reasoningEffortOptions"
                  multiple
                  size="small"
                  placeholder="支持强度"
                  style="width: 150px"
                />
                <n-select
                  v-model:value="value.reasoningEffort"
                  :options="defaultReasoningEffortOptions(value.reasoningEfforts)"
                  clearable
                  size="small"
                  placeholder="默认强度"
                  style="width: 120px"
                />
              </div>
            </template>
          </n-dynamic-input>
        </n-form-item>
        <n-form-item label="启用">
          <n-switch v-model:value="editing.enabled" />
        </n-form-item>
      </n-form>
      <template #footer>
        <div class="editor-footer">
          <n-button size="small" @click="showEditor = false">取消</n-button>
          <n-button size="small" type="primary" :loading="saving" @click="save">保存</n-button>
        </div>
      </template>
    </n-modal>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useConfigStore } from '@/stores/config'
import EmptyState from '../EmptyState.vue'
import Icon from '../Icon.vue'

const configStore = useConfigStore()
const providers = computed(() => configStore.providers)

const showEditor = ref(false)
const saving = ref(false)
const testing = ref('')
const testResults = reactive<Record<string, any>>({})
const templateKey = ref('')

const editing = reactive({ id: '', name: '', baseUrl: '', apiKey: '', enabled: true })
const modelRows = ref<any[]>([])

const templateOptions = computed(() =>
  configStore.templates.map((t: any) => ({ label: `${t.name}${t.needKey ? '' : '（免 Key）'}`, value: t.name })),
)

const reasoningEffortLabels: Record<string, string> = { low: '低', medium: '中', high: '高' }
const reasoningEffortOptions = Object.entries(reasoningEffortLabels).map(([value, label]) => ({ label, value }))

function defaultReasoningEffortOptions(efforts: string[] = []) {
  return efforts.map((value) => ({ label: reasoningEffortLabels[value] ?? value, value }))
}

function editableModel(model: any) {
  return {
    ...model,
    contextWindow: model.contextWindow > 0 ? model.contextWindow : null,
    inputTokenLimit: model.inputTokenLimit > 0 ? model.inputTokenLimit : null,
  }
}

function openNew() {
  editing.id = ''
  editing.name = ''
  editing.baseUrl = ''
  editing.apiKey = ''
  editing.enabled = true
  modelRows.value = []
  templateKey.value = configStore.templates[0]?.name ?? ''
  applyTemplate(templateKey.value)
  showEditor.value = true
}

function openEdit(p: any) {
  editing.id = p.id
  editing.name = p.name
  editing.baseUrl = p.baseUrl
  editing.apiKey = ''
  editing.enabled = p.enabled
  modelRows.value = (p.models ?? []).map(editableModel)
  templateKey.value = ''
  showEditor.value = true
}

function applyTemplate(name: string) {
  const tpl = configStore.templates.find((t: any) => t.name === name)
  if (!tpl) return
  editing.name = tpl.name
  editing.baseUrl = tpl.baseUrl
  modelRows.value = tpl.models.map(editableModel)
}

async function save() {
  saving.value = true
  try {
    await configStore.save({
      id: editing.id || undefined,
      name: editing.name,
      baseUrl: editing.baseUrl,
      apiKey: editing.apiKey || undefined,
      enabled: editing.enabled,
      models: modelRows.value.filter((m: any) => m.id).map((m: any) => ({
        ...m, contextWindow: m.contextWindow ?? 0, inputTokenLimit: m.inputTokenLimit ?? 0,
      })),
    })
    showEditor.value = false
  } finally {
    saving.value = false
  }
}

async function test(p: any) {
  testing.value = p.id
  try {
    testResults[p.id] = await configStore.test(p.id)
  } finally {
    testing.value = ''
  }
}

async function remove(p: any) {
  if (!window.confirm(`删除 Provider「${p.name}」？Keychain 中的 Key 也会被移除。`)) return
  await configStore.remove(p.id)
}

onMounted(() => configStore.load())
</script>

<style scoped>
.provider-row { align-items: flex-start; }
.provider-head .n-tag { flex-shrink: 0; }
.provider-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.provider-base { font-family: var(--w-font-mono); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.provider-models { display: flex; flex-wrap: wrap; gap: var(--w-space-1); margin-top: var(--w-space-1); }
.provider-no-models { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); align-self: center; }
.provider-warn { display: flex; align-items: center; gap: var(--w-space-1); color: var(--w-color-warning); font-size: var(--w-font-size-sm); margin-top: var(--w-space-1); }
.provider-warn .w-icon { font-size: 13px; }
.test-result { font-size: var(--w-font-size-sm); color: var(--w-color-danger); max-width: 220px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.test-result.ok { color: var(--w-color-success); }
.section-foot { display: flex; justify-content: flex-end; }
.model-row { display: flex; flex-wrap: wrap; gap: var(--w-space-2); flex: 1; }
.editor-footer { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
