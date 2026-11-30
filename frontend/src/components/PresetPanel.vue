/* PresetPanel：运行模式预设面板（设置弹窗内嵌，轻量列表行）。
 * 分区标题由 SettingsPresets 的 settings-section-head 承载，这里只渲染列表本身。
 * 预设列表（内置标记 + 权限模式 + 工具集）+ 单个导出 / JSON 导入，功能保持不变。 */
<template>
  <div class="preset-panel">
    <div class="list-rows">
      <div v-for="p in presets" :key="p.id" class="list-row preset-row">
        <div class="list-row-main">
          <div class="list-row-title preset-head">
            <span class="preset-name">{{ p.name }}</span>
            <n-tag v-if="p.builtin" size="small" :bordered="false" type="info">内置</n-tag>
            <n-tag size="small" :bordered="false">{{ p.permissionMode }}</n-tag>
          </div>
          <!-- 工具集是标识符串：等宽字体 + 悬停看全文 -->
          <span class="list-row-sub preset-tools" :title="p.tools.join(' ')">{{ p.tools.join(' ') }}</span>
        </div>
        <div class="list-row-actions">
          <n-button size="tiny" quaternary @click="exportPreset(p)">导出</n-button>
        </div>
      </div>
    </div>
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
import { onMounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { ConfigService, type PresetDTO } from '@/api'

const message = useMessage()
const presets = ref<PresetDTO[]>([])
const showImport = ref(false)
const importing = ref(false)
const importText = ref('')

async function load() {
  presets.value = await ConfigService.ListPresets()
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

onMounted(load)
</script>

<style scoped>
.preset-head .n-tag { flex-shrink: 0; }
.preset-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.preset-tools { font-family: var(--w-font-mono); display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.preset-import { margin-top: var(--w-space-2); }
.modal-footer { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
