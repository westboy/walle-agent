/* KnowledgeView：知识库设置节（设置弹窗内嵌）。原分区标签（嵌入模型 / 按路径导入 /
 * 文档）已由设置弹窗左侧分类导航承担，内容平铺于 .settings-section-body；
 * 标题改由 .settings-section-head 内联。文档列表（名称/状态/分块数/嵌入模型）+
 * 导入 / 删除 / 嵌入模型切换 / 失败重试，业务逻辑与交互保持不变。
 * 导入走原生文件对话框：后端 ImportDocument 契约为绝对路径，WebView 的文件选择
 * 控件不暴露绝对路径（n-upload 不可用），故用 Dialogs.OpenFile 并保留手动路径
 * 输入兜底。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">知识库</h2>
      <p class="settings-section-desc">TXT / MD / 常见代码 / PDF → 分块 → 嵌入，模型经 knowledge_search 按需检索</p>
    </header>
    <div class="settings-section-body">
      <!-- 嵌入模型：导入的前置条件，未配置时导入入口整体禁用 -->
      <div class="model-bar">
        <n-select
          :value="ragStore.currentEmbeddingModel"
          :options="modelOptions"
          size="small"
          class="model-select"
          placeholder="选择嵌入模型（未配置则无法导入）"
          :disabled="ragStore.loading"
          @update:value="onEmbeddingModelChange"
        />
        <span v-if="!ragStore.currentEmbeddingModel" class="warn">未配置：导入前请先选择</span>
      </div>

      <!-- 手动路径兜底：原生对话框不可用（或取消）时的替代导入入口 -->
      <n-input
        v-model:value="pathText"
        size="small"
        class="path-input"
        placeholder="或粘贴文件绝对路径后回车"
        :disabled="ragStore.importing || !ragStore.currentEmbeddingModel"
        @keyup.enter="importByPath"
      />

      <div v-if="ragStore.documents.length" class="list-rows">
        <div
          v-for="d in ragStore.documents"
          :key="d.id"
          class="list-row doc-row"
          :class="{ 'is-ready': d.status === 'ready' }"
        >
          <span class="doc-icon"><Icon :name="docIcon(d.mime)" /></span>
          <div class="list-row-main">
            <div class="doc-head">
              <button class="list-row-title doc-name" type="button" :title="`查看 ${d.name} 的分块`" @click="showDetail(d.id)">{{ d.name }}</button>
              <n-tag size="small" :bordered="false" :type="statusType(d.status)">{{ statusLabel(d.status) }}</n-tag>
            </div>
            <p v-if="d.status === 'error' && d.error" class="doc-error">{{ d.error }}</p>
            <div class="list-row-sub doc-meta">
              <span class="meta-item">{{ d.chunkCount }} 块</span>
              <span class="meta-item" :title="d.embeddingModel">{{ d.embeddingModel || '—' }}</span>
              <span class="meta-item">{{ d.createdAt }}</span>
            </div>
          </div>
          <div class="list-row-actions">
            <n-button
              v-if="d.status === 'stale' || d.status === 'error'"
              size="tiny"
              quaternary
              :loading="reembedding === d.id"
              @click="reembed(d.id)"
            >重新嵌入</n-button>
            <n-button size="tiny" quaternary type="error" @click="remove(d)">删除</n-button>
          </div>
        </div>
      </div>
      <EmptyState
        v-else-if="!ragStore.loading"
        icon="book"
        title="还没有文档"
        description="点击「导入文件」选择 TXT / MD / 代码 / PDF，导入后模型即可通过 knowledge_search 检索引用。"
      />
      <p v-else class="loading-hint">加载中…</p>

      <div class="section-foot">
        <n-button
          type="primary"
          size="small"
          :loading="ragStore.importing"
          :disabled="!ragStore.currentEmbeddingModel"
          @click="pickAndImport"
        >
          <template #icon><Icon name="plus" /></template>
          导入文件
        </n-button>
      </div>
    </div>

    <!-- 分块预览（引用溯源：命中块与原文对照） -->
    <n-modal v-model:show="showDetailModal" preset="card" style="width: 720px" :title="`分块：${detailName}`">
      <p v-if="!detailChunks.length" class="empty-hint">该文档暂无分块。</p>
      <div v-else class="chunk-list">
        <div v-for="c in detailChunks" :key="c.seq" class="chunk-item">
          <span class="chunk-seq">#{{ c.seq }}</span>
          <pre class="chunk-content">{{ c.content }}</pre>
        </div>
      </div>
    </n-modal>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { Dialogs } from '@wailsio/runtime'
import { RAGService } from '@/api'
import { useRagStore } from '@/stores/rag'
import { useConfigStore } from '@/stores/config'
import Icon from '@/components/Icon.vue'
import EmptyState from '@/components/EmptyState.vue'

const message = useMessage()
const ragStore = useRagStore()
const configStore = useConfigStore()

const pathText = ref('')
const reembedding = ref('')

const showDetailModal = ref(false)
const detailName = ref('')
const detailChunks = ref<{ seq: number; content: string }[]>([])

const modelOptions = computed(() =>
  configStore.availableModels().map((m) => ({ label: m.label, value: m.ref })),
)

function statusType(status: string) {
  return status === 'ready' ? 'success' : status === 'stale' ? 'warning' : status === 'error' ? 'error' : 'default'
}
function statusLabel(status: string) {
  return status === 'ready' ? '就绪' : status === 'stale' ? '待重新嵌入' : status === 'error' ? '失败' : '处理中'
}

/** 类型图标：mime 为小写扩展名（.md/.pdf/.go…），仅作展示映射，无业务含义。 */
function docIcon(mime: string) {
  if (/\.(md|markdown|txt)$/i.test(mime)) return 'book'
  if (!mime || /\.pdf$/i.test(mime)) return 'file'
  return 'cpu'
}

async function onEmbeddingModelChange(modelRef: string) {
  try {
    await ragStore.setEmbeddingModel(modelRef)
    message.info('嵌入模型已切换，旧文档需重新嵌入')
  } catch (e: any) {
    message.error(`切换失败：${e?.message ?? e}`)
  }
}

/** 原生文件对话框：返回后端 ImportDocument 所需的绝对路径（Wails v3 WebView 不暴露 File.path）。 */
async function pickAndImport() {
  let path: string
  try {
    path = await Dialogs.OpenFile({
      Title: '选择要导入知识库的文件',
      AllowsMultipleSelection: false,
      Filters: [
        { DisplayName: '文档', Pattern: '*.txt;*.md;*.markdown;*.pdf' },
        { DisplayName: '代码与配置', Pattern: '*.go;*.ts;*.js;*.py;*.java;*.rs;*.c;*.cpp;*.h;*.json;*.yaml;*.yml;*.html;*.css;*.vue' },
        { DisplayName: '全部文件', Pattern: '*' },
      ],
    })
  } catch {
    return // 用户取消对话框
  }
  if (!path) return
  await doImport(path)
}

async function importByPath() {
  const path = pathText.value.trim()
  if (!path) return
  await doImport(path)
}

async function doImport(path: string) {
  try {
    await ragStore.importDocument(path)
    pathText.value = ''
    message.success(`已导入 ${baseName(path)}`)
  } catch (e: any) {
    message.error(`导入失败：${e?.message ?? e}`)
  }
}

function baseName(path: string) {
  return path.split(/[\\/]/).pop() || path
}

async function reembed(id: string) {
  reembedding.value = id
  try {
    await ragStore.reembed(id)
    message.success('已重新嵌入')
  } catch (e: any) {
    message.error(`重新嵌入失败：${e?.message ?? e}`)
  } finally {
    reembedding.value = ''
  }
}

async function remove(d: { id: string; name: string }) {
  if (!window.confirm(`删除文档「${d.name}」？其全部分块将一并删除。`)) return
  try {
    await ragStore.remove(d.id)
  } catch (e: any) {
    message.error(`删除失败：${e?.message ?? e}`)
  }
}

async function showDetail(id: string) {
  try {
    const detail = await RAGService.GetDocumentDetail(id)
    detailName.value = detail?.document.name ?? ''
    detailChunks.value = detail?.chunks ?? []
    showDetailModal.value = true
  } catch (e: any) {
    message.error(`加载分块失败：${e?.message ?? e}`)
  }
}

onMounted(async () => {
  await configStore.load()
  await ragStore.load()
  ragStore.startListening()
})

onUnmounted(() => {
  ragStore.stopListening()
})
</script>

<style scoped>
/* ---- 嵌入模型 / 路径导入 ---- */
.model-bar { display: flex; align-items: center; gap: var(--w-space-3); flex-wrap: wrap; }
.model-select { width: 320px; }
.warn { color: var(--w-color-warning-text); font-size: var(--w-font-size-sm); }
.path-input { max-width: 480px; }
.section-foot { display: flex; justify-content: flex-end; }

/* ---- 文档行 ---- */
.doc-head { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.doc-icon {
  width: 32px; height: 32px; flex-shrink: 0;
  display: grid; place-items: center; font-size: 15px;
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2); color: var(--w-color-text-3);
}
/* 就绪文档图标走主色弱底色：可检索状态一眼可辨 */
.doc-row.is-ready .doc-icon { color: var(--w-color-primary); background: var(--w-color-primary-soft); }
.doc-name {
  background: none; border: none; padding: 0; cursor: pointer;
  color: var(--w-color-text); font-family: inherit; text-align: left;
  display: block; min-width: 0; max-width: 100%;
}
.doc-name:hover { color: var(--w-color-link); }
.doc-error { color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); margin-top: 2px; }
.doc-meta { display: flex; align-items: center; gap: var(--w-space-3); flex-wrap: wrap; }
.meta-item { font-family: var(--w-font-mono); }

/* ---- 加载 / 分块预览 ---- */
.loading-hint {
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
  text-align: center; padding: var(--w-space-8) var(--w-space-6);
}
.empty-hint { color: var(--w-color-text-3); line-height: var(--w-line-height); }
.chunk-list { display: flex; flex-direction: column; gap: var(--w-space-2); max-height: 480px; overflow-y: auto; }
.chunk-item { display: flex; gap: var(--w-space-2); }
.chunk-seq { color: var(--w-color-text-3); font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); flex-shrink: 0; }
.chunk-content {
  flex: 1; margin: 0; white-space: pre-wrap; word-break: break-word;
  font-family: var(--w-font-mono); font-size: var(--w-font-size-sm);
  background: var(--w-color-surface-2); padding: var(--w-space-2) var(--w-space-3);
  border-radius: var(--w-radius-sm);
}
</style>
