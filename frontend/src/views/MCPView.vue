/* MCPView：MCP 设置节（设置弹窗内嵌）。
 * 原「我的服务器 / 发现目录」两个分区标签已由弹窗左侧分类导航承担，
 * 服务器列表 + 模板列表平铺进 .settings-section-body，添加/导入按钮置于标题区右侧；
 * 业务逻辑、API 调用与交互保持不变。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <div class="head-main">
        <h2 class="settings-section-title">外部工具（MCP）</h2>
        <p class="settings-section-desc">连接 MCP 服务器，让 walle 使用外部工具。</p>
      </div>
      <div class="head-actions">
        <n-button size="small" @click="showImport = true">
          <template #icon><Icon name="download" /></template>
          导入 Claude 配置
        </n-button>
        <n-button size="small" type="primary" @click="showAdd = true">
          <template #icon><Icon name="plus" /></template>
          添加服务器
        </n-button>
      </div>
    </header>

    <div class="settings-section-body">
      <div v-if="servers.length" class="list-rows">
        <div v-for="s in servers" :key="s.id" class="list-row">
          <span class="status-dot" :class="s.status" :title="s.lastError || s.status" />
          <div class="list-row-main">
            <div class="server-title">
              <span class="server-name">{{ s.name }}</span>
              <n-tag size="small" :bordered="false">{{ s.transport }}</n-tag>
              <n-tag size="small" :bordered="false" :type="s.toolCount > 0 ? 'success' : 'default'">{{ s.toolCount }} 工具</n-tag>
            </div>
            <div class="list-row-sub s-cmd">{{ s.command || s.url }}</div>
            <div v-if="s.lastError" class="s-error">{{ s.lastError }}</div>
          </div>
          <div class="list-row-actions">
            <n-switch :value="s.enabled" size="small" @update:value="(v) => toggle(s, v)" />
            <n-tooltip>
              <template #trigger>
                <n-button size="tiny" quaternary type="error" @click="remove(s.id)">
                  <template #icon><Icon name="trash" /></template>
                </n-button>
              </template>
              删除
            </n-tooltip>
          </div>
        </div>
      </div>
      <EmptyState
        v-else
        icon="plug"
        title="尚未添加 MCP 服务器"
        description="从下方选择常用服务器，也可以手动添加或导入 Claude Desktop 配置。"
      />

      <div class="list-rows">
        <div v-for="t in templates" :key="t.name" class="list-row">
          <div class="list-row-main">
            <div class="template-title">
              <span class="template-name">{{ t.name }}</span>
              <n-tag v-if="t.official" size="small" :bordered="false" type="info">官方</n-tag>
            </div>
            <div class="list-row-sub t-desc">{{ t.description }}</div>
          </div>
          <div class="list-row-actions">
            <n-button size="small" @click="addFromTemplate(t)">添加</n-button>
          </div>
        </div>
      </div>
    </div>

    <!-- 添加服务器 -->
    <n-modal v-model:show="showAdd" preset="card" style="width: 560px" title="添加 MCP 服务器">
      <n-form label-placement="top">
        <n-form-item label="名称">
          <n-input v-model:value="form.name" placeholder="如 my-server" />
        </n-form-item>
        <n-form-item label="传输方式">
          <n-radio-group v-model:value="form.transport">
            <n-radio-button value="stdio">stdio（本地命令）</n-radio-button>
            <n-radio-button value="sse">SSE（远程 URL）</n-radio-button>
          </n-radio-group>
        </n-form-item>
        <template v-if="form.transport === 'stdio'">
          <n-form-item label="命令">
            <n-input v-model:value="form.command" placeholder="npx / uvx / 可执行文件路径" />
          </n-form-item>
          <n-form-item label="参数（空格分隔）">
            <n-input v-model:value="form.argsText" placeholder="-y @modelcontextprotocol/server-filesystem /path" />
          </n-form-item>
        </template>
        <n-form-item v-else label="URL">
          <n-input v-model:value="form.url" placeholder="https://example.com/sse" />
        </n-form-item>
      </n-form>
      <template #footer>
        <div class="modal-footer">
          <n-button size="small" @click="showAdd = false">取消</n-button>
          <n-button size="small" type="primary" :loading="saving" @click="add">添加并连接</n-button>
        </div>
      </template>
    </n-modal>

    <!-- 导入 Claude 配置 -->
    <n-modal v-model:show="showImport" preset="card" style="width: 560px" title="导入 Claude Desktop 配置">
      <p class="import-hint">粘贴 claude_desktop_config.json 中的 mcpServers 部分（或整个文件）：</p>
      <n-input v-model:value="importText" type="textarea" :autosize="{ minRows: 6, maxRows: 14 }" placeholder='{"mcpServers": {"filesystem": {"command": "npx", "args": [...]}}}' />
      <template #footer>
        <div class="modal-footer">
          <n-button size="small" @click="showImport = false">取消</n-button>
          <n-button size="small" type="primary" :loading="importing" @click="doImport">导入</n-button>
        </div>
      </template>
    </n-modal>
  </section>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/Icon.vue'
import { MCPService, type MCPServerDTO, type MCPTemplate } from '@/api'

const message = useMessage()
const servers = ref<MCPServerDTO[]>([])
const templates = ref<MCPTemplate[]>([])

const showAdd = ref(false)
const showImport = ref(false)
const saving = ref(false)
const importing = ref(false)
const importText = ref('')

const form = ref({ name: '', transport: 'stdio', command: '', argsText: '', url: '' })

async function load() {
  servers.value = await MCPService.ListServers()
  templates.value = await MCPService.ListTemplates()
}

async function add() {
  if (!form.value.name.trim()) return
  saving.value = true
  try {
    await MCPService.SaveServer({
      id: '', env: {}, headers: {},
      name: form.value.name.trim(),
      transport: form.value.transport,
      command: form.value.command,
      args: form.value.argsText.split(/\s+/).filter(Boolean),
      url: form.value.url,
      enabled: true,
    })
    showAdd.value = false
    form.value = { name: '', transport: 'stdio', command: '', argsText: '', url: '' }
    await load()
  } finally {
    saving.value = false
  }
}

async function addFromTemplate(t: MCPTemplate) {
  await MCPService.SaveServer({
    id: '', env: {}, headers: {},
    name: t.name, transport: t.transport,
    command: t.command, args: t.args, url: t.url, enabled: true,
  })
  await load()
  message.info(`已添加 ${t.name}`)
}

async function toggle(s: MCPServerDTO, enabled: boolean) {
  try {
    await MCPService.SetServerEnabled(s.id, enabled)
  } catch (e: any) {
    message.error(`连接失败：${e?.message ?? e}`)
  }
  await load()
}

async function remove(id: string) {
  if (!window.confirm('删除该 MCP 服务器？')) return
  await MCPService.DeleteServer(id)
  await load()
}

async function doImport() {
  if (!importText.value.trim()) return
  importing.value = true
  try {
    const n = await MCPService.ImportClaudeConfig(importText.value.trim())
    message.info(`已导入 ${n} 个服务器`)
    showImport.value = false
    importText.value = ''
    await load()
  } catch (e: any) {
    await load()
    message.error(`导入结果：${e?.message ?? e}`)
  } finally {
    importing.value = false
  }
}

onMounted(load)
</script>

<style scoped>
/* 标题区：标题文案居左、添加/导入按钮居右（弹窗内容区已提供滚动与留白） */
.settings-section-head { flex-direction: row; align-items: flex-start; justify-content: space-between; }
.head-main { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.head-actions { display: flex; align-items: center; gap: var(--w-space-2); flex-shrink: 0; }

/* 状态点：颜色即语义，双主题下均取语义令牌 */
.status-dot { width: 8px; height: 8px; border-radius: 50%; flex-shrink: 0; }
.status-dot.connected { background: var(--w-color-success); }
.status-dot.connecting { background: var(--w-color-primary); }
.status-dot.disconnected { background: var(--w-color-text-3); }
.status-dot.error { background: var(--w-color-danger); }

/* 服务器行：名称 + tag 一行，地址/错误另起；窄容器下全部省略号截断 */
.server-title { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.server-name { font-weight: 500; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.s-cmd {
  font-family: var(--w-font-mono);
  font-size: var(--w-font-size-sm);
  color: var(--w-color-text-2);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.s-error {
  font-size: var(--w-font-size-sm); color: var(--w-color-danger-text);
  margin-top: 2px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}

/* 模板行：名称等宽突出"可执行入口"的质感 */
.template-title { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.template-name { font-weight: 500; font-family: var(--w-font-mono); }
.t-desc { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.import-hint { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); margin-bottom: var(--w-space-2); }
.modal-footer { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
