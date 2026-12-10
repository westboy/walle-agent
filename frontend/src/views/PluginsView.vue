/* PluginsView：插件设置节（设置弹窗内嵌）。
 * 由整页「插件管理页」改造而来：按 scope 的分区标签已由弹窗左侧分类导航承担，
 * 插件行平铺进 .settings-section-body，仅保留行内的 scope 标签；
 * 启停、manifest 预览与重新扫描的交互逻辑保持不变。
 * 视觉遵循设计系统：.settings-section 骨架 + .list-row 轻量行 + EmptyState 空态，
 * 颜色一律经令牌取用，双主题成立。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <div class="section-head-text">
        <h2 class="settings-section-title">插件（Plugins）</h2>
        <p class="settings-section-desc">plugin.json + 脚本 · 三级作用域 · 创造模式可让 Agent 自动生成</p>
      </div>
      <n-button size="small" quaternary :loading="reloading" @click="reload">
        <template #icon><Icon name="refresh" /></template>
        重新扫描
      </n-button>
    </header>

    <div class="settings-section-body">
      <div class="list-rows">
        <template v-for="g in groups" :key="g.key">
          <div v-for="p in g.items" :key="p.name" class="list-row" :class="{ 'is-disabled': !p.enabled }">
            <div class="list-row-main">
              <div class="plugin-head">
                <span class="list-row-title plugin-name">{{ p.name }}</span>
                <n-tag v-if="p.version" size="tiny" :bordered="false">v{{ p.version }}</n-tag>
                <n-tag size="small" :bordered="false" :type="scopeType(p.scope)">{{ scopeLabel(p.scope) }}</n-tag>
                <n-tag size="small" :bordered="false" :type="riskType(p.riskLevel)">{{ p.riskLevel }}</n-tag>
                <n-tag v-if="p.createdBy === 'agent'" size="small" :bordered="false" type="info">Agent 生成</n-tag>
              </div>
              <p class="list-row-sub plugin-desc">{{ p.description }}</p>
              <div class="plugin-meta">
                <span class="meta-item">runtime: {{ p.runtime }}</span>
                <span class="meta-item">entry: {{ p.entry }}</span>
                <span v-if="p.author" class="meta-item">author: {{ p.author }}</span>
              </div>
              <p class="plugin-path" :title="p.path">{{ p.path }}</p>
            </div>
            <div class="list-row-actions">
              <n-button size="tiny" quaternary @click="preview(p)">查看 manifest</n-button>
              <n-switch :value="p.enabled" size="small" @update:value="(v) => toggle(p, v)" />
            </div>
          </div>
        </template>
      </div>

      <EmptyState v-if="!plugins.length" icon="package" title="暂无插件">
        <p>
          在 <code>~/.walle/plugins/&lt;name&gt;/</code> 放置 plugin.json + 脚本，
          或切换到「创造」运行模式让 Agent 帮你生成。
        </p>
      </EmptyState>
    </div>

    <n-modal v-model:show="showPreview" preset="card" style="width: 640px" :title="`插件：${previewName}`">
      <pre class="manifest">{{ previewContent }}</pre>
    </n-modal>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { PluginService, type PluginDTO } from '@/api'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/Icon.vue'

const message = useMessage()
const plugins = ref<PluginDTO[]>([])
const reloading = ref(false)
const showPreview = ref(false)
const previewName = ref('')
const previewContent = ref('')

async function load() {
  plugins.value = await PluginService.ListPlugins()
}

async function reload() {
  reloading.value = true
  try {
    await PluginService.ReloadPlugins()
    await load()
    message.info('已重新扫描插件目录')
  } finally {
    reloading.value = false
  }
}

async function toggle(p: PluginDTO, enabled: boolean) {
  await PluginService.SetPluginEnabled(p.name, enabled)
  await load()
}

function preview(p: PluginDTO) {
  previewName.value = p.name
  previewContent.value = p.manifest || '（无 manifest）'
  showPreview.value = true
}

function scopeType(s: string) {
  return s === 'builtin' ? 'info' : s === 'project' ? 'success' : 'default'
}
function scopeLabel(s: string) {
  return s === 'builtin' ? '内置' : s === 'project' ? '项目级' : '用户级'
}
// 风险等级缺省为 high（后端对第三方内容从严），故 error 兜底而非 default
function riskType(level: string) {
  return level === 'high' ? 'error' : level === 'medium' ? 'warning' : 'success'
}

// 分组仅用于排序（内置 > 用户级 > 项目级）：分区标签由弹窗分类导航承担，行内 scope 标签保留；
// 空分组不占位，用户级兜底口径与 scopeLabel 相同，避免未知 scope 丢失展示
const groups = computed(() => {
  const pick = (match: (scope: string) => boolean) => plugins.value.filter((p) => match(p.scope))
  const all = [
    { key: 'builtin', label: '内置', icon: 'package', hint: '随 walle 发布', items: pick((sc) => sc === 'builtin') },
    { key: 'user', label: '用户级', icon: 'key', hint: '~/.walle/plugins/，覆盖内置', items: pick((sc) => sc !== 'builtin' && sc !== 'project') },
    { key: 'project', label: '项目级', icon: 'git', hint: '工作区 .agent/plugins/，覆盖用户级', items: pick((sc) => sc === 'project') },
  ]
  return all.filter((g) => g.items.length > 0)
})

onMounted(load)
</script>

<style scoped>
/* 弹窗内标题行：标题文案在左，操作按钮（重新扫描）在右 */
.settings-section-head { flex-direction: row; align-items: flex-start; justify-content: space-between; gap: var(--w-space-4); }
.section-head-text { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
/* 停用行整体降透明度，让「未启用」状态不依赖颜色也能辨识（双主题成立） */
.list-row.is-disabled .list-row-main { opacity: 0.55; }
.plugin-head { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.plugin-name { font-family: var(--w-font-mono); font-weight: 600; }
.plugin-desc { color: var(--w-color-text-2); }
.plugin-meta { display: flex; flex-wrap: wrap; gap: var(--w-space-1) var(--w-space-4); margin-top: var(--w-space-1); }
.meta-item {
  font-family: var(--w-font-mono);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
}
.plugin-path {
  margin-top: var(--w-space-1);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
  font-family: var(--w-font-mono);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.manifest {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-sm);
  white-space: pre-wrap; word-break: break-word;
  background: var(--w-color-surface-2); padding: var(--w-space-3);
  border-radius: var(--w-radius-sm); max-height: 480px; overflow: auto;
}
</style>
