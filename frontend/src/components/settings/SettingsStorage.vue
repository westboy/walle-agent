/* SettingsStorage：附件字节的本地目录配置，秘密信息不进入设置页。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">附件存储</h2>
      <p class="settings-section-desc">附件保存在独立目录中，数据库只保留归属、大小和内容哈希。</p>
    </header>
    <div class="settings-section-body">
      <div class="list-rows">
        <div class="list-row storage-row">
          <div class="list-row-main">
            <label class="list-row-title" for="attachment-storage-root">本地目录</label>
            <div class="list-row-sub">新附件写入这里；历史附件仍从各自记录的原目录读取。</div>
          </div>
          <div class="storage-path">
            <n-input
              id="attachment-storage-root"
              v-model:value="localRoot"
              size="small"
              placeholder="例如 ~/.walle/attachments"
              :disabled="loading || saving"
              aria-label="附件本地目录"
            />
            <n-button size="small" :disabled="loading || saving" :loading="choosing" @click="chooseDirectory">选择</n-button>
          </div>
        </div>
        <div class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">目录检查</div>
            <div class="list-row-sub">测试会创建并删除一个临时文件，不修改已保存配置。</div>
          </div>
          <n-button size="small" :disabled="loading || saving || !localRoot.trim()" :loading="testing" @click="testDirectory">测试目录</n-button>
        </div>
        <div v-if="error" class="list-row">
          <div class="level-error" role="alert">{{ error }}</div>
        </div>
      </div>
      <div class="storage-actions">
        <n-button type="primary" size="small" :disabled="!dirty" :loading="saving" @click="save">保存配置</n-button>
        <span v-if="!dirty && savedRoot" class="storage-saved">已保存</span>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { ConfigService, Dialogs } from '@/api'

const message = useMessage()
const localRoot = ref('')
const savedRoot = ref('')
const loading = ref(false)
const choosing = ref(false)
const testing = ref(false)
const saving = ref(false)
const error = ref('')
const dirty = computed(() => localRoot.value.trim() !== savedRoot.value)

async function load() {
  loading.value = true
  error.value = ''
  try {
    const config = await ConfigService.GetAttachmentStorage()
    if (!config) throw new Error('附件存储配置为空')
    localRoot.value = config.localRoot
    savedRoot.value = config.localRoot
  } catch {
    error.value = '读取附件存储配置失败，请重试。'
  } finally {
    loading.value = false
  }
}

async function chooseDirectory() {
  choosing.value = true
  error.value = ''
  try {
    const path = await Dialogs.OpenFile({
      Title: '选择附件存储目录',
      Message: '选择用于保存聊天附件的本地目录',
      CanChooseDirectories: true,
      CanChooseFiles: false,
      AllowsMultipleSelection: false,
    })
    if (path) localRoot.value = path
  } catch {
    error.value = '无法打开目录选择器。'
  } finally {
    choosing.value = false
  }
}

async function testDirectory() {
  if (!localRoot.value.trim()) return
  testing.value = true
  error.value = ''
  try {
    const result = await ConfigService.TestAttachmentStorage(localRoot.value.trim())
    if (!result) throw new Error('附件目录测试无结果')
    if (!result.ok) {
      error.value = result.error || '目录不可写，请检查权限或选择其他目录。'
      message.error('附件目录测试失败')
      return
    }
    message.success(`附件目录可用（${result.latencyMs} ms）`)
  } catch {
    error.value = '目录测试失败，请检查路径和权限。'
    message.error('附件目录测试失败')
  } finally {
    testing.value = false
  }
}

async function save() {
  if (!dirty.value) return
  saving.value = true
  error.value = ''
  try {
    const config = await ConfigService.SaveAttachmentStorage({
      provider: 'local',
      localRoot: localRoot.value.trim(),
    })
    if (!config) throw new Error('附件存储配置为空')
    localRoot.value = config.localRoot
    savedRoot.value = config.localRoot
    message.success('附件存储配置已保存，新附件将立即写入新目录')
  } catch (err) {
    error.value = err instanceof Error ? err.message : '保存附件存储配置失败。'
    message.error('保存附件存储配置失败')
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.storage-row { flex-wrap: wrap; }
.storage-row .list-row-main { flex-basis: 220px; }
.storage-path { display: flex; align-items: center; gap: var(--w-space-2); width: min(420px, 100%); }
.storage-path :deep(.n-input) { flex: 1; min-width: 0; }
.storage-actions { display: flex; align-items: center; gap: var(--w-space-2); margin-top: var(--w-space-3); }
.storage-saved { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.level-error { color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
</style>
