/* KnowledgeView：知识库管理台。信息层级围绕“配置嵌入模型 → 导入资料 → 确认可检索”组织，
 * 全页只保留一个主导入操作，按路径导入收纳在溢出菜单；导入与重嵌入复用异步任务事件，
 * 所有确认操作使用应用内弹窗，不使用浏览器原生对话框。 */
<template>
  <section class="settings-section knowledge-view">
    <header class="knowledge-head">
      <div class="knowledge-head-copy">
        <h2 class="settings-section-title">知识库</h2>
        <p class="settings-section-desc">导入资料后，walle 可以在回答中查找内容，并标注引用来源。</p>
      </div>
      <div class="import-actions">
        <n-button
          type="primary"
          :loading="ragStore.importing"
          :disabled="ragStore.importing"
          @click="hasUsableEmbeddingModel ? pickAndImport() : focusEmbeddingModel()"
        >
          <template #icon><Icon :name="hasUsableEmbeddingModel ? 'plus' : 'database'" /></template>
          {{ hasUsableEmbeddingModel ? '导入文档' : '选择嵌入模型' }}
        </n-button>
        <n-dropdown
          v-if="hasUsableEmbeddingModel"
          trigger="click"
          placement="bottom-end"
          :options="importMenuOptions"
          @select="onImportMenuSelect"
        >
          <n-button quaternary :disabled="ragStore.importing" aria-label="更多导入方式" aria-haspopup="menu" title="更多导入方式">
            <Icon name="chevron-down" />
          </n-button>
        </n-dropdown>
      </div>
    </header>

    <section class="engine-card" aria-labelledby="engine-title">
      <div class="engine-icon"><Icon name="database" /></div>
      <div class="engine-content">
        <div class="engine-title-row">
          <h3 id="engine-title">嵌入模型</h3>
          <span class="engine-status" :class="hasUsableEmbeddingModel ? 'is-ready' : 'is-pending'">
            <Icon :name="hasUsableEmbeddingModel ? 'check' : 'clock'" />
            {{ hasUsableEmbeddingModel ? '已配置' : '待配置' }}
          </span>
        </div>
        <p class="engine-desc">决定资料如何被检索。切换模型后，旧文档需要重新嵌入。</p>
      </div>
      <n-select
        ref="modelSelect"
        :value="ragStore.currentEmbeddingModel || null"
        :options="modelOptions"
        class="model-select"
        placeholder="选择嵌入模型"
        :disabled="ragStore.loading || !embeddingModels.length"
        @update:value="onEmbeddingModelChange"
      />
      <p v-if="!embeddingModels.length" class="embedding-model-hint">暂无嵌入模型，请先在“模型供应商”中添加用途为“嵌入”的模型。</p>
      <p class="privacy-hint"><Icon name="info" />文档内容会发送到所选嵌入服务，本地仅保存路径、分块与向量。</p>
    </section>

    <section v-if="visibleJobs.length" class="job-section" aria-live="polite">
      <div v-for="job in visibleJobs" :key="job.id" class="job-card" :class="`is-${job.status}`">
        <div class="job-head">
          <div class="job-name">
            <Icon :name="job.status === 'completed' ? 'check' : job.status === 'failed' || job.status === 'cancelled' ? 'alert' : 'clock'" />
            <span :title="job.name">{{ job.name }}</span>
          </div>
          <span class="job-status">{{ importStatusLabel(job.status) }}</span>
        </div>
        <p class="job-message">{{ job.message || importStageLabel(job.stage) }}</p>
        <n-progress
          v-if="job.status === 'running' && job.stage === 'embedding' && job.total > 0"
          type="line"
          :percentage="jobPercentage(job)"
          :show-indicator="false"
          :height="4"
        />
        <div v-if="job.status === 'running'" class="job-foot">
          <span>{{ importStageLabel(job.stage) }}<template v-if="job.total"> · {{ job.completed }}/{{ job.total }}</template></span>
          <n-button size="tiny" quaternary @click="cancelJob(job.id)">取消</n-button>
        </div>
        <div v-else-if="job.status === 'failed' || job.status === 'cancelled'" class="job-foot">
          <span>{{ job.error || job.message }}</span>
          <n-button v-if="jobActionPath(job)" size="tiny" quaternary @click="retryJob(job)">重试</n-button>
        </div>
      </div>
    </section>

    <section v-if="ragStore.documents.length" class="documents-section">
      <div class="documents-toolbar">
        <div>
          <h3>文档 <span class="count">{{ ragStore.documents.length }}</span></h3>
          <p>只有“可检索”的文档会参与回答检索。</p>
        </div>
        <div class="toolbar-actions">
          <n-input v-model:value="query" size="small" class="document-search" placeholder="搜索文档">
            <template #prefix><Icon name="search" /></template>
          </n-input>
          <n-select v-model:value="statusFilter" size="small" class="status-filter" :options="statusOptions" />
          <n-button v-if="staleOrErrorCount" size="small" :loading="ragStore.importing" @click="reembedAll">
            <template #icon><Icon name="refresh" /></template>
            重新嵌入 {{ staleOrErrorCount }} 篇
          </n-button>
        </div>
      </div>

      <div v-if="filteredDocuments.length" class="list-rows document-list">
        <article v-for="document in filteredDocuments" :key="document.id" class="list-row doc-row" :class="`is-${document.status}`">
          <span class="doc-icon"><Icon :name="docIcon(document.mime)" /></span>
          <div class="list-row-main">
            <div class="doc-head">
              <button class="list-row-title doc-name" type="button" :title="`查看 ${document.name} 的分块`" @click="showDetail(document.id)">
                {{ document.name }}
              </button>
              <span class="status-chip" :class="`is-${document.status}`">
                <Icon :name="statusMeta(document.status).icon" />{{ statusMeta(document.status).label }}
              </span>
            </div>
            <div class="doc-meta">
              <span>{{ document.chunkCount }} 块</span>
              <span class="meta-dot">·</span>
              <span>{{ formatBytes(document.sizeBytes) }}</span>
              <span class="meta-dot">·</span>
              <span>{{ formatDocumentTime(document.updatedAt || document.createdAt) }}</span>
              <span v-if="sourceStateLabel(document.sourceState)" class="source-warning">
                <Icon name="alert" />{{ sourceStateLabel(document.sourceState) }}
              </span>
            </div>
            <p class="doc-model" :title="document.embeddingModel">{{ friendlyModelName(document.embeddingModel, modelOptions) }}</p>
            <div v-if="document.status === 'error' && document.error" class="doc-error">
              <span>{{ document.error }}</span>
              <n-button v-if="errorActionLabel(document.errorAction)" size="tiny" quaternary type="primary" @click="onErrorAction(document)">
                {{ errorActionLabel(document.errorAction) }}
              </n-button>
            </div>
          </div>
          <div class="list-row-actions">
            <n-button
              v-if="document.status === 'stale' || document.status === 'error'"
              size="tiny"
              quaternary
              :disabled="ragStore.importing"
              @click="reembed(document)"
            >重新嵌入</n-button>
            <n-button size="tiny" quaternary type="error" :disabled="ragStore.importing" @click="askDelete(document)">删除</n-button>
          </div>
        </article>
      </div>
      <div v-else class="no-results">
        <Icon name="search" />
        <p>没有匹配的文档</p>
        <n-button size="tiny" quaternary @click="resetFilters">清除筛选</n-button>
      </div>
    </section>

    <section v-else-if="!ragStore.loading" class="import-hero">
      <div class="hero-icon"><Icon name="book" /></div>
      <h3>把你的资料交给 walle</h3>
      <p>{{ hasUsableEmbeddingModel ? '导入后，walle 可以在对话中查找并引用这些内容。先从一篇文档开始。' : '先在上方选择嵌入模型，再导入你的第一篇文档。' }}</p>
      <div class="format-tags">
        <n-tag size="small" :bordered="false">TXT</n-tag>
        <n-tag size="small" :bordered="false">Markdown</n-tag>
        <n-tag size="small" :bordered="false">PDF</n-tag>
        <n-tag size="small" :bordered="false">代码文件</n-tag>
      </div>
      <p class="hero-privacy">支持单个文件导入 · 文档内容会发送至所选嵌入服务</p>
    </section>
    <p v-else class="loading-hint">正在加载知识库…</p>

    <n-modal v-model:show="showDetailModal" preset="card" class="chunk-modal" style="width: 860px" :title="detail?.document.name || '文档分块'">
      <template v-if="detail">
        <div class="detail-meta">
          <span class="status-chip" :class="`is-${detail.document.status}`">
            <Icon :name="statusMeta(detail.document.status).icon" />{{ statusMeta(detail.document.status).label }}
          </span>
          <span>{{ detail.chunks.length }} 个片段</span>
          <span>{{ formatBytes(detail.document.sizeBytes) }}</span>
          <span>{{ friendlyModelName(detail.document.embeddingModel, modelOptions) }}</span>
        </div>
        <n-input v-model:value="chunkQuery" size="small" class="chunk-search" clearable placeholder="搜索分块内容">
          <template #prefix><Icon name="search" /></template>
        </n-input>
        <p v-if="!filteredChunks.length" class="empty-hint">{{ detail.chunks.length ? '没有匹配的分块。' : '该文档暂无分块。' }}</p>
        <div v-else class="chunk-list">
          <article v-for="chunk in filteredChunks" :key="chunk.seq" class="chunk-item">
            <div class="chunk-head">
              <span class="chunk-seq">#{{ chunk.seq }}</span>
              <n-button size="tiny" quaternary @click="copyChunk(chunk.content)">
                <template #icon><Icon name="copy" /></template>复制
              </n-button>
            </div>
            <pre class="chunk-content">{{ chunk.content }}</pre>
          </article>
        </div>
      </template>
    </n-modal>

    <n-modal v-model:show="showPathModal" preset="card" class="confirm-modal" style="width: 520px" title="按路径导入">
      <p class="confirm-copy">当文件选择器不可用时，可以粘贴本地文件的完整路径。</p>
      <n-input
        v-model:value="pathText"
        size="small"
        class="path-input"
        placeholder="粘贴文件完整路径，按回车导入"
        autofocus
        :disabled="ragStore.importing"
        @keyup.enter="importByPath"
      />
      <template #footer>
        <div class="modal-actions">
          <n-button @click="showPathModal = false">取消</n-button>
          <n-button type="primary" :loading="ragStore.importing" :disabled="!pathText.trim() || ragStore.importing" @click="importByPath">开始导入</n-button>
        </div>
      </template>
    </n-modal>

    <n-modal v-model:show="showDeleteModal" preset="card" class="confirm-modal" style="width: 420px" title="删除文档">
      <p class="confirm-copy">确定删除「{{ pendingDelete?.name }}」吗？文档及全部分块会一并删除，此操作无法撤销。</p>
      <template #footer>
        <div class="modal-actions">
          <n-button @click="showDeleteModal = false">取消</n-button>
          <n-button type="error" :loading="deleting" @click="confirmDelete">删除文档</n-button>
        </div>
      </template>
    </n-modal>

    <n-modal v-model:show="showModelModal" preset="card" class="confirm-modal" style="width: 460px" title="切换嵌入模型">
      <p class="confirm-copy">切换到新模型后，{{ modelImpact }} 篇文档将暂时无法参与检索，需要重新嵌入。源文件仍需可访问。</p>
      <template #footer>
        <div class="modal-actions">
          <n-button @click="showModelModal = false">取消</n-button>
          <n-button type="primary" @click="applyModelChange">切换模型</n-button>
        </div>
      </template>
    </n-modal>

    <n-modal v-model:show="showDuplicateModal" preset="card" class="confirm-modal" style="width: 460px" title="文档已存在">
      <p class="confirm-copy">「{{ duplicateJob?.name }}」已经在知识库中。重复导入会产生重复检索结果，你可以取消，或替换已有文档的分块。</p>
      <template #footer>
        <div class="modal-actions">
          <n-button @click="showDuplicateModal = false">取消</n-button>
          <n-button type="primary" :loading="ragStore.importing" @click="replaceDuplicate">替换已有文档</n-button>
        </div>
      </template>
    </n-modal>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useMessage, type SelectInst } from 'naive-ui'
import { Dialogs, RAGService, type DocumentDTO, type DocumentDetailDTO, type ImportJobDTO } from '@/api'
import { useRagStore, type RagImportJob } from '@/stores/rag'
import { useConfigStore } from '@/stores/config'
import {
  documentStatus, errorActionLabel, formatBytes, formatDocumentTime, friendlyModelName,
  importStageLabel, importStatusLabel, sourceStateLabel,
} from '@/composables/knowledgePresentation'
import Icon from '@/components/Icon.vue'

const message = useMessage()
const ragStore = useRagStore()
const configStore = useConfigStore()
const modelSelect = ref<SelectInst | null>(null)

const query = ref('')
const statusFilter = ref('all')
const statusOptions = [
  { label: '全部状态', value: 'all' },
  { label: '可检索', value: 'ready' },
  { label: '待重新嵌入', value: 'stale' },
  { label: '导入失败', value: 'error' },
]
const importMenuOptions = [{ label: '按路径导入', key: 'path' }]
const pathText = ref('')
const showPathModal = ref(false)
const lastImportPath = ref('')
const jobPaths = ref(new Map<string, string>())
const handledDuplicateJobs = ref(new Set<string>())

const showDetailModal = ref(false)
const detail = ref<DocumentDetailDTO | null>(null)
const chunkQuery = ref('')

const showDeleteModal = ref(false)
const pendingDelete = ref<DocumentDTO | null>(null)
const deleting = ref(false)

const showModelModal = ref(false)
const pendingModel = ref('')
const modelImpact = ref(0)

const showDuplicateModal = ref(false)
const duplicateJob = ref<RagImportJob | null>(null)

const embeddingModels = computed(() => configStore.availableEmbeddingModels(ragStore.currentEmbeddingModel))
const hasUsableEmbeddingModel = computed(() => embeddingModels.value.some(model => model.ref === ragStore.currentEmbeddingModel))
const modelOptions = computed(() => {
  const options: { label: string; value: string; disabled?: boolean }[] = embeddingModels.value.map((model) => ({ label: model.label, value: model.ref }))
  if (ragStore.currentEmbeddingModel && !hasUsableEmbeddingModel.value) {
    options.unshift({ label: '当前模型不是嵌入模型，请重新选择', value: ragStore.currentEmbeddingModel, disabled: true })
  }
  return options
})
const filteredDocuments = computed(() => {
  const keyword = query.value.trim().toLowerCase()
  return ragStore.documents.filter((document) => {
    if (statusFilter.value !== 'all' && document.status !== statusFilter.value) return false
    return !keyword || document.name.toLowerCase().includes(keyword)
  })
})
const staleOrErrorCount = computed(() => ragStore.documents.filter((document) => document.status === 'stale' || document.status === 'error').length)
const visibleJobs = computed(() => ragStore.jobs
  .filter((job) => job.status === 'running' || job.status === 'failed' || job.status === 'cancelled')
  .slice(0, 3))
const filteredChunks = computed(() => {
  const keyword = chunkQuery.value.trim().toLowerCase()
  return (detail.value?.chunks ?? []).filter((chunk) => !keyword || chunk.content.toLowerCase().includes(keyword))
})

function statusMeta(status: string) { return documentStatus(status) }
function docIcon(mime: string) {
  if (/\.pdf$/i.test(mime)) return 'file-pdf'
  if (/\.(md|markdown|txt|rst)$/i.test(mime)) return 'file-text'
  if (/\.(go|ts|tsx|js|jsx|py|java|rs|c|cc|cpp|h|hpp|vue|json|ya?ml|html|css|scss|sh|sql)$/i.test(mime)) return 'file-code'
  return 'file'
}
function jobPercentage(job: ImportJobDTO) {
  return job.total > 0 ? Math.min(100, Math.round((job.completed / job.total) * 100)) : 0
}
function jobActionPath(job: RagImportJob) {
  if (job.kind === 'reembed' || job.kind === 'replace') return job.documentId
  return jobPaths.value.get(job.id) ?? ''
}
function resetFilters() { query.value = ''; statusFilter.value = 'all' }
function focusEmbeddingModel() {
  modelSelect.value?.focus()
  message.info(embeddingModels.value.length ? '请先选择一个嵌入模型' : '暂无嵌入模型，请先在模型供应商中添加用途为“嵌入”的模型')
}
function onImportMenuSelect(key: string) {
  if (key !== 'path') return
  if (!hasUsableEmbeddingModel.value) {
    focusEmbeddingModel()
    return
  }
  showPathModal.value = true
}

async function onEmbeddingModelChange(modelRef: string) {
  try {
    const impact = await RAGService.EmbeddingModelSwitchImpact(modelRef)
    if (impact > 0) {
      pendingModel.value = modelRef
      modelImpact.value = impact
      showModelModal.value = true
      return
    }
    await ragStore.setEmbeddingModel(modelRef)
    message.success('嵌入模型已更新')
  } catch (error: any) {
    message.error(`切换失败：${error?.message ?? error}`)
  }
}

async function applyModelChange() {
  try {
    await ragStore.setEmbeddingModel(pendingModel.value)
    showModelModal.value = false
    message.success('嵌入模型已切换，旧文档可在列表中重新嵌入')
  } catch (error: any) {
    message.error(`切换失败：${error?.message ?? error}`)
  }
}

async function pickAndImport(replaceDocumentID = '') {
  if (!hasUsableEmbeddingModel.value) {
    focusEmbeddingModel()
    return
  }
  let path: string
  try {
    path = await Dialogs.OpenFile({
      Title: replaceDocumentID ? '选择新的源文件' : '选择要导入知识库的文件',
      AllowsMultipleSelection: false,
      Filters: [
        { DisplayName: '文档', Pattern: '*.txt;*.md;*.markdown;*.pdf' },
        { DisplayName: '代码与配置', Pattern: '*.go;*.ts;*.tsx;*.js;*.jsx;*.py;*.java;*.rs;*.c;*.cc;*.cpp;*.h;*.hpp;*.json;*.yaml;*.yml;*.html;*.css;*.vue' },
        { DisplayName: '全部文件', Pattern: '*' },
      ],
    })
  } catch {
    return
  }
  if (!path) return
  await beginImport(path, false, replaceDocumentID)
}

async function importByPath() {
  const path = pathText.value.trim()
  if (!path) return
  await beginImport(path)
}

async function beginImport(path: string, replaceDuplicate = false, replaceDocumentID = '') {
  if (!hasUsableEmbeddingModel.value) {
    focusEmbeddingModel()
    return
  }
  try {
    lastImportPath.value = path
    const job = replaceDocumentID
      ? await ragStore.startReplaceSource(path, replaceDocumentID)
      : await ragStore.startImport(path, replaceDuplicate)
    if (job) jobPaths.value.set(job.id, path)
    pathText.value = ''
    showPathModal.value = false
    if (job?.status === 'duplicate') openDuplicate(job)
    else message.info(replaceDocumentID ? '已开始替换源文件' : '已开始导入，可在上方查看进度')
  } catch (error: any) {
    message.error(`导入失败：${error?.message ?? error}`)
  }
}

function openDuplicate(job: RagImportJob) {
  if (handledDuplicateJobs.value.has(job.id)) return
  handledDuplicateJobs.value.add(job.id)
  duplicateJob.value = job
  showDuplicateModal.value = true
}

async function replaceDuplicate() {
  if (!lastImportPath.value) {
    message.error('请重新选择文件后再替换')
    return
  }
  try {
    const job = await ragStore.startImport(lastImportPath.value, true)
    if (job) jobPaths.value.set(job.id, lastImportPath.value)
    showDuplicateModal.value = false
    message.info('已开始替换已有文档')
  } catch (error: any) {
    message.error(`替换失败：${error?.message ?? error}`)
  }
}

async function reembed(document: DocumentDTO) {
  try {
    await ragStore.startReembed(document.id)
    message.info(`已开始重新嵌入「${document.name}」`)
  } catch (error: any) {
    message.error(`重新嵌入失败：${error?.message ?? error}`)
  }
}

async function reembedAll() {
  try {
    const jobs = await ragStore.startReembedAll()
    message.info(jobs.length ? `已开始重新嵌入 ${jobs.length} 篇文档` : '没有需要重新嵌入的文档')
  } catch (error: any) {
    message.error(`批量重新嵌入失败：${error?.message ?? error}`)
  }
}

async function cancelJob(id: string) {
  try { await ragStore.cancelImport(id) } catch (error: any) { message.error(`取消失败：${error?.message ?? error}`) }
}

async function retryJob(job: RagImportJob) {
  const path = jobPaths.value.get(job.id)
  if (job.kind === 'reembed' && job.documentId) await reembed({ id: job.documentId, name: job.name } as DocumentDTO)
  else if (job.kind === 'replace' && job.documentId && path) await beginImport(path, false, job.documentId)
  else if (path) await beginImport(path)
}

function onErrorAction(document: DocumentDTO) {
  if (document.errorAction === 'replace_source') void pickAndImport(document.id)
  else if (document.errorAction === 'select_model') message.info('请在上方嵌入模型中选择可用模型')
  else if (document.status === 'error') void reembed(document)
}

function askDelete(document: DocumentDTO) {
  pendingDelete.value = document
  showDeleteModal.value = true
}

async function confirmDelete() {
  if (!pendingDelete.value) return
  deleting.value = true
  try {
    await ragStore.remove(pendingDelete.value.id)
    showDeleteModal.value = false
    pendingDelete.value = null
    message.success('文档已删除')
  } catch (error: any) {
    message.error(`删除失败：${error?.message ?? error}`)
  } finally {
    deleting.value = false
  }
}

async function showDetail(id: string) {
  try {
    detail.value = await RAGService.GetDocumentDetail(id)
    chunkQuery.value = ''
    showDetailModal.value = true
  } catch (error: any) {
    message.error(`加载分块失败：${error?.message ?? error}`)
  }
}

async function copyChunk(content: string) {
  try {
    await navigator.clipboard.writeText(content)
    message.success('分块内容已复制')
  } catch {
    message.error('复制失败，请手动选择文本')
  }
}

watch(() => ragStore.jobs.map((job) => `${job.id}:${job.status}`), () => {
  for (const job of ragStore.jobs) {
    if (job.status === 'duplicate') openDuplicate(job)
  }
})

onMounted(async () => {
  await configStore.load()
  await ragStore.load()
  ragStore.startListening()
})

onUnmounted(() => ragStore.stopListening())
</script>

<style scoped>
.knowledge-view { gap: var(--w-space-6); }
.knowledge-head { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--w-space-4); }
.knowledge-head-copy { min-width: 0; }
.import-actions { display: flex; align-items: center; gap: var(--w-space-1); flex-shrink: 0; }
.knowledge-head :deep(.n-button) { flex-shrink: 0; }

.engine-card {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) minmax(220px, 320px);
  align-items: center;
  gap: var(--w-space-2) var(--w-space-4);
  padding: var(--w-space-4);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
}
.engine-icon {
  width: 34px; height: 34px; flex-shrink: 0; display: grid; place-items: center;
  border-radius: var(--w-radius-sm); background: var(--w-color-primary-soft); color: var(--w-color-primary);
}
.engine-content { min-width: 0; }
.engine-title-row { display: flex; align-items: center; gap: var(--w-space-2); }
.engine-title-row h3 { font-size: var(--w-font-size); font-weight: var(--w-font-weight-semibold); }
.engine-status { display: inline-flex; align-items: center; gap: 4px; font-size: var(--w-font-size-xs); }
.engine-status.is-ready { color: var(--w-color-success-text); }
.engine-status.is-pending { color: var(--w-color-warning-text); }
.engine-desc { margin-top: 2px; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.model-select { width: 100%; }
.embedding-model-hint { grid-column: 3; color: var(--w-color-warning-text); font-size: var(--w-font-size-xs); }
.privacy-hint { grid-column: 2 / -1; display: flex; align-items: flex-start; gap: 6px; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.privacy-hint .w-icon { margin-top: 2px; }
.source-warning { display: inline-flex; align-items: center; gap: 6px; color: var(--w-color-warning-text); font-size: var(--w-font-size-sm); }

.job-section { display: flex; flex-direction: column; gap: var(--w-space-2); }
.job-card { padding: var(--w-space-3) var(--w-space-4); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-md); background: var(--w-color-surface); }
.job-card.is-failed, .job-card.is-cancelled { border-color: var(--w-color-danger-border); background: var(--w-color-danger-soft); }
.job-head, .job-foot { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-3); }
.job-name { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; font-weight: var(--w-font-weight-medium); }
.job-name span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.job-status { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.job-message { margin-top: var(--w-space-1); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.job-foot { margin-top: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }

.documents-section { display: flex; flex-direction: column; gap: var(--w-space-3); }
.documents-toolbar { display: flex; align-items: flex-end; justify-content: space-between; gap: var(--w-space-3); flex-wrap: wrap; }
.documents-toolbar h3 { font-size: var(--w-font-size); font-weight: var(--w-font-weight-semibold); }
.count { margin-left: 4px; color: var(--w-color-text-3); font-weight: var(--w-font-weight-normal); }
.documents-toolbar p { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.toolbar-actions { display: flex; align-items: center; gap: var(--w-space-2); flex-wrap: wrap; }
.document-search { width: 180px; }
.status-filter { width: 128px; }
.document-list { gap: var(--w-space-2); }
.doc-row { align-items: flex-start; padding: var(--w-space-3) var(--w-space-4); }
.doc-row:hover { border-color: var(--w-color-text-3); }
.doc-icon {
  width: 34px; height: 34px; flex-shrink: 0; display: grid; place-items: center; font-size: 17px;
  border-radius: var(--w-radius-sm); background: var(--w-color-surface-2); color: var(--w-color-text-3);
}
.doc-row.is-ready .doc-icon { color: var(--w-color-primary); background: var(--w-color-primary-soft); }
.doc-head { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.doc-name { background: none; border: none; padding: 0; cursor: pointer; color: var(--w-color-text); font-family: inherit; text-align: left; }
.doc-name:hover { color: var(--w-color-link); }
.status-chip { display: inline-flex; align-items: center; gap: 4px; flex-shrink: 0; font-size: var(--w-font-size-xs); color: var(--w-color-text-3); }
.status-chip.is-ready { color: var(--w-color-success-text); }
.status-chip.is-stale { color: var(--w-color-warning-text); }
.status-chip.is-error { color: var(--w-color-danger-text); }
.doc-meta { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; margin-top: 3px; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.meta-dot { color: var(--w-color-border); }
.doc-model { margin-top: 2px; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.doc-error { display: flex; align-items: center; gap: var(--w-space-2); flex-wrap: wrap; margin-top: var(--w-space-1); color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
.list-row-actions { padding-top: 2px; }
.no-results { display: flex; flex-direction: column; align-items: center; gap: var(--w-space-2); padding: var(--w-space-8); color: var(--w-color-text-3); }

.import-hero {
  display: flex; flex-direction: column; align-items: center; justify-content: center; text-align: center;
  min-height: 250px; padding: var(--w-space-6); border: 1px dashed var(--w-color-border);
  border-radius: var(--w-radius-md); background: var(--w-color-surface);
}
.hero-icon { width: 46px; height: 46px; display: grid; place-items: center; margin-bottom: var(--w-space-3); border-radius: var(--w-radius-md); background: var(--w-color-primary-soft); color: var(--w-color-primary); font-size: 23px; }
.import-hero h3 { font-size: var(--w-font-size-lg); font-weight: var(--w-font-weight-semibold); }
.import-hero > p { max-width: 460px; margin-top: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); line-height: var(--w-line-height); }
.format-tags { display: flex; gap: var(--w-space-1); flex-wrap: wrap; justify-content: center; margin: var(--w-space-3) 0 var(--w-space-2); }
.import-hero .hero-privacy { margin-top: var(--w-space-2); font-size: var(--w-font-size-xs); }
.path-input { margin-top: var(--w-space-3); }
.loading-hint, .empty-hint { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); text-align: center; padding: var(--w-space-6); }

.detail-meta { display: flex; align-items: center; gap: var(--w-space-3); flex-wrap: wrap; margin-bottom: var(--w-space-3); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.chunk-search { margin-bottom: var(--w-space-3); }
.chunk-list { display: flex; flex-direction: column; gap: var(--w-space-3); max-height: 480px; overflow-y: auto; }
.chunk-item { border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); overflow: hidden; }
.chunk-head { display: flex; align-items: center; justify-content: space-between; padding: 2px var(--w-space-2); background: var(--w-color-surface-2); }
.chunk-seq { color: var(--w-color-text-3); font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); }
.chunk-content { margin: 0; padding: var(--w-space-3); white-space: pre-wrap; word-break: break-word; font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); line-height: 1.65; }
.confirm-copy { color: var(--w-color-text-2); line-height: var(--w-line-height); }
.modal-actions { display: flex; justify-content: flex-end; gap: var(--w-space-2); }

@media (max-width: 720px) {
  .knowledge-head { flex-direction: column; }
  .import-actions { width: 100%; }
  .engine-card { grid-template-columns: auto minmax(0, 1fr); }
  .model-select { grid-column: 2; }
  .privacy-hint { grid-column: 1 / -1; }
  .documents-toolbar { align-items: stretch; }
  .toolbar-actions { width: 100%; }
  .document-search { flex: 1; min-width: 140px; }
  .doc-row { flex-wrap: wrap; }
  .list-row-actions { width: 100%; justify-content: flex-end; }
}
</style>
