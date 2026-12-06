/* PresetPanel：展示 Agent 预设并应用到当前会话，支持导入和导出。 */
<template>
  <div class="preset-panel">
    <p v-if="!convStore.activeId" class="hint">打开会话后可应用预设。</p>
    <component
      :is="group.legacy ? 'details' : 'section'"
      v-for="group in groups"
      :key="group.title"
      v-bind="group.legacy ? { open: legacyIDs.has(activePresetId) } : {}"
      class="preset-group"
    >
      <component :is="group.legacy ? 'summary' : 'h3'" class="preset-group-title">{{ group.title }}</component>
      <div class="list-rows">
        <div v-for="p in group.presets" :key="p.id" class="list-row preset-row">
          <div class="list-row-main">
            <div class="list-row-title preset-head">
              <span class="preset-name" :title="p.name">{{ p.name }}</span>
              <n-tag size="small" :bordered="false" :title="approvalModeDescription(p.permissionMode)">
                {{ approvalModeLabel(p.permissionMode) }}
              </n-tag>
              <n-tag v-if="p.id === activePresetId" size="small" :bordered="false" type="info">当前会话</n-tag>
            </div>
            <!-- 工具集是标识符串，悬停可看全文。 -->
            <span class="list-row-sub preset-tools" :title="p.tools.join(' ')">{{ p.tools.join(' ') }}</span>
          </div>
          <div class="list-row-actions">
            <n-button
              v-if="!group.legacy && convStore.activeId && p.id !== activePresetId"
              size="tiny"
              secondary
              :loading="applyingPresetId === p.id"
              :disabled="applyingPresetId !== ''"
              :aria-label="'将“' + p.name + '”应用到当前会话'"
              @click="applyPreset(p)"
            >应用到当前会话</n-button>
            <n-button size="tiny" quaternary @click="exportPreset(p)">导出</n-button>
          </div>
        </div>
      </div>
    </component>
    <div class="preset-import">
      <n-button size="tiny" @click="showImport = true">导入预设</n-button>
    </div>
  </div>

  <n-modal v-model:show="showImport" preset="card" style="width: 560px" title="导入预设">
    <p class="hint">粘贴预设 JSON（导出所得）。导入会创建副本，不覆盖已有预设：</p>
    <n-input v-model:value="importText" type="textarea" :autosize="{ minRows: 6, maxRows: 14 }" placeholder='{"name":"...","tools":[...],"permissionMode":"balanced"}' />
    <template #footer>
      <div class="modal-footer">
        <n-button size="small" @click="showImport = false">取消</n-button>
        <n-button size="small" type="primary" :loading="importing" @click="doImport">导入</n-button>
      </div>
    </template>
  </n-modal>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { ConfigService, type PresetDTO } from '@/api'
import { approvalModeDescription, approvalModeLabel } from '@/composables/approvalLabels'
import { useConversationStore } from '@/stores/conversation'

const message = useMessage()
const convStore = useConversationStore()
const presets = ref<PresetDTO[]>([])
const showImport = ref(false)
const importing = ref(false)
const importText = ref('')
const applyingPresetId = ref('')
const workflowIDs = new Set(['creator', 'minimal', 'ptc'])
const legacyIDs = new Set(['plan', 'auto'])
const activePresetId = computed(() => {
  const conversation = convStore.conversations.find((entry) => entry.id === convStore.activeId)
  return conversation ? conversation.presetId || 'standard' : ''
})
const groups = computed(() => [
  { title: '内置', presets: presets.value.filter((p) => p.builtin && !workflowIDs.has(p.id) && !legacyIDs.has(p.id)) },
  { title: '工作流', presets: presets.value.filter((p) => p.builtin && workflowIDs.has(p.id)) },
  { title: '自定义', presets: presets.value.filter((p) => !p.builtin) },
  { title: '旧版预设', presets: presets.value.filter((p) => p.builtin && legacyIDs.has(p.id)), legacy: true },
].filter((group) => group.presets.length))

async function load() {
  presets.value = await ConfigService.ListPresets()
}

async function applyPreset(p: PresetDTO) {
  if (applyingPresetId.value || !convStore.activeId || legacyIDs.has(p.id) || p.id === activePresetId.value) return
  applyingPresetId.value = p.id
  try {
    await convStore.setConversationPreset(p.id)
    message.success(`已应用「${p.name}」`)
  } catch (error) {
    message.error(`应用预设失败：${error instanceof Error ? error.message : String(error)}`)
  } finally {
    applyingPresetId.value = ''
  }
}

async function exportPreset(p: PresetDTO) {
  const json = await ConfigService.ExportPreset(p.id)
  const blob = new Blob([json], { type: 'application/json' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `walle-preset-${p.name}.json`
  a.click()
  URL.revokeObjectURL(url)
  message.info(`已导出「${p.name}」`)
}

async function doImport() {
  if (!importText.value.trim()) return
  importing.value = true
  try {
    const p = await ConfigService.ImportPreset(importText.value.trim())
    if (!p) throw new Error('未收到预设')
    message.info(`已导入「${p.name}」`)
    showImport.value = false
    importText.value = ''
    await load()
  } catch (e: any) {
    message.error(`导入失败：${e?.message ?? e}`)
  } finally {
    importing.value = false
  }
}

onMounted(async () => {
  try {
    await load()
  } catch (error) {
    message.error(`读取预设失败：${error instanceof Error ? error.message : String(error)}`)
  }
})
</script>

<style scoped>
.preset-panel { display: grid; gap: var(--w-space-4); }
.preset-group { min-width: 0; }
.preset-group-title {
  margin-bottom: var(--w-space-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  font-weight: 600;
}
summary.preset-group-title { cursor: pointer; }
.preset-row { flex-wrap: wrap; }
.preset-row .list-row-actions { margin-left: auto; }
.preset-head { display: flex; flex-wrap: wrap; align-items: center; gap: var(--w-space-1); }
.preset-head .n-tag { flex-shrink: 0; }
.preset-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.preset-tools { font-family: var(--w-font-mono); display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.modal-footer { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
