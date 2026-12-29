<template>
  <ProviderEditor v-if="editor" :account="editor.account" :browse="editor.browse" @close="editor = null" />
  <section v-else class="settings-section">
    <header class="provider-header">
      <div>
        <h2 class="settings-section-title">模型供应商</h2>
        <p class="settings-section-desc">导入模型目录、登录账户或配置 API Key。</p>
      </div>
      <n-button size="small" @click="editor = { browse: true }">
        <template #icon><Icon name="download" /></template>
        从 models.dev 添加
      </n-button>
      <n-button type="primary" size="small" @click="editor = {}">
        <template #icon><Icon name="plus" /></template>
        API Key / 自定义
      </n-button>
    </header>
    <div class="settings-section-body">
      <CodexAccountPanel :accounts="codexAccounts" @changed="reloadProviders" />
      <div class="list-rows">
        <div v-for="p in listedProviders" :key="p.id" class="list-row provider-row">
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
              <n-tag v-for="m in p.models?.slice(0, 6)" :key="m.id" size="small" :bordered="false">
                {{ m.name || m.id }}
              </n-tag>
              <span v-if="p.models?.length > 6" class="provider-no-models">另有 {{ p.models.length - 6 }} 个</span>
              <span v-if="!p.models?.length" class="provider-no-models">未配置模型</span>
            </div>
            <p v-if="!p.hasKey && !p.isLocal && !isCodexAccount(p)" class="provider-warn">
              <Icon name="alert" />未配置 API 密钥
            </p>
          </div>
          <div class="list-row-actions">
            <n-button size="tiny" @click="test(p)" :loading="testing === p.id">测试连接</n-button>
            <n-button size="tiny" @click="editor = { account: p }">编辑</n-button>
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
        v-if="!listedProviders.length && !codexAccounts.length"
        icon="plug"
        title="尚未添加供应商"
        description="从 models.dev 导入模型，或登录 ChatGPT 账户。"
      />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import type { ProviderDTO, TestResult } from '@/api'
import { useConfigStore } from '@/stores/config'
import EmptyState from '../EmptyState.vue'
import Icon from '../Icon.vue'
import ProviderEditor from './ProviderEditor.vue'
import CodexAccountPanel from './CodexAccountPanel.vue'

const configStore = useConfigStore()
const providers = computed(() => configStore.providers)
const codexAccounts = computed(() => providers.value.filter(isCodexAccount))
const listedProviders = computed(() => providers.value.filter(p => !isCodexAccount(p)))
const editor = ref<{ account?: ProviderDTO; browse?: boolean } | null>(null)
const testing = ref('')
const testResults = reactive<Record<string, TestResult>>({})

async function test(p: ProviderDTO) {
  testing.value = p.id
  try {
    const result = await configStore.test(p.id)
    if (result) testResults[p.id] = result
  } finally {
    testing.value = ''
  }
}

async function remove(p: ProviderDTO) {
  if (!window.confirm(`删除供应商「${p.name}」？系统安全存储中的密钥也会被移除。`)) return
  await configStore.remove(p.id)
}

function isCodexAccount(p: ProviderDTO) {
  return p.type === 'openai-codex' || p.authKind === 'openai-codex-oauth'
}

async function reloadProviders() {
  await configStore.load()
}

onMounted(() => configStore.load())
</script>

<style scoped>
.provider-header { display: flex; align-items: center; flex-wrap: wrap; gap: var(--w-space-2); }
.provider-header > div { margin-right: auto; }
.provider-row { align-items: flex-start; flex-wrap: wrap; }
.provider-row .list-row-main { flex-basis: 220px; }
.provider-row .list-row-actions { flex-wrap: wrap; max-width: 100%; }
.provider-head .n-tag { flex-shrink: 0; }
.provider-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.provider-base { font-family: var(--w-font-mono); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.provider-models { display: flex; flex-wrap: wrap; gap: var(--w-space-1); margin-top: var(--w-space-1); }
.provider-no-models { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); align-self: center; }
.provider-warn { display: flex; align-items: center; gap: var(--w-space-1); color: var(--w-color-warning-text); font-size: var(--w-font-size-sm); margin-top: var(--w-space-1); }
.provider-warn .w-icon { font-size: 13px; }
.test-result { font-size: var(--w-font-size-sm); color: var(--w-color-danger-text); max-width: 220px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.test-result.ok { color: var(--w-color-success-text); }
</style>
