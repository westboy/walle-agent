/* ArtifactsPanel：产物面板（右侧抽屉）。当前对话的产物列表 + 版本回切 +
 * 内容预览（Markdown 消毒渲染 / 代码等宽 / HTML sandbox 隔离）+ 编辑保存（生成新版本）+ 删除。
 * 由 MainLayout 以 props 挂载（conversationId 跟随活跃对话）。 */
<template>
  <component
    :is="embedded ? 'div' : 'n-drawer'"
    v-bind="embedded ? { class: 'artifacts-embedded' } : { show: visible, width: 480, placement: 'right' }"
    @update:show="(value) => { if (!embedded) visible = value }"
  >
    <component :is="embedded ? 'div' : 'n-drawer-content'" v-bind="embedded ? {} : { title: `产物（Artifacts）${props.conversationId ? '' : '· 无对话'}` }" class="artifacts-panel-body">
      <template v-if="props.conversationId">
        <div class="artifacts">
          <div class="list-head">
            <n-button size="tiny" quaternary :loading="loading" @click="reload">刷新</n-button>
          </div>
          <p v-if="!list.length" class="empty">本次对话还没有产物。Agent 可通过 write_artifact 保存长文档/代码/HTML。</p>
          <div
            v-for="a in list"
            :key="a.id"
            class="artifact-item"
            :class="{ active: a.id === currentId }"
            @click="select(a.id)"
          >
            <div class="a-head">
              <span class="a-title" :title="a.title">{{ a.title }}</span>
              <n-tag size="tiny" :bordered="false">{{ a.type }}</n-tag>
              <span class="a-ver">v{{ a.currentVersion }}</span>
              <n-button
                size="tiny"
                quaternary
                type="error"
                title="删除产物"
                @click.stop="remove(a)"
              >×</n-button>
            </div>
          </div>
        </div>

        <n-divider v-if="detail" style="margin: var(--w-space-3) 0;" />

        <div v-if="detail" class="detail">
          <div class="detail-toolbar">
            <n-select
              :value="viewingVersion"
              :options="versionOptions"
              size="tiny"
              class="version-select"
              @update:value="onVersionChange"
            />
            <n-radio-group v-model:value="mode" size="tiny">
              <n-radio-button value="preview">预览</n-radio-button>
              <n-radio-button value="edit">编辑</n-radio-button>
            </n-radio-group>
          </div>

          <p v-if="viewingVersion !== detail.artifact.currentVersion" class="stale-note">
            正在查看历史版本 v{{ viewingVersion }}，保存将生成新版本 v{{ detail.artifact.currentVersion + 1 }}
          </p>

          <div v-if="mode === 'preview'" class="preview">
            <div v-if="detail.artifact.type === 'html'" class="html-frame-wrap">
              <iframe class="html-frame" sandbox="allow-scripts" :srcdoc="viewingContent" />
            </div>
            <div v-else-if="detail.artifact.type === 'code'" class="code-view">
              <pre><code>{{ viewingContent }}</code></pre>
            </div>
            <div v-else class="markdown-body" v-html="renderedPreview" />
          </div>
          <div v-else class="editor">
            <n-input
              v-model:value="editContent"
              type="textarea"
              :autosize="{ minRows: 12, maxRows: 28 }"
              placeholder="产物内容"
            />
            <div class="editor-actions">
              <n-button size="tiny" quaternary @click="mode = 'preview'">取消</n-button>
              <n-button size="tiny" type="primary" :loading="saving" @click="save">保存为新版本</n-button>
            </div>
          </div>
        </div>
      </template>
      <p v-else class="empty">选择或创建一个对话后查看其产物。</p>
    </component>
  </component>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { ArtifactService } from '@/api'
import { renderMarkdown } from '@/composables/useMarkdown'

const props = defineProps<{ modelValue: boolean; conversationId: string | null; embedded?: boolean; artifactId?: string | null; version?: number }>()
const emit = defineEmits<{
  (e: 'update:modelValue', v: boolean): void
  (e: 'open-artifact', id: string, title?: string, type?: string): void
}>()

const message = useMessage()

const visible = computed({ get: () => props.modelValue, set: (v) => emit('update:modelValue', v) })

/** 产物列表项 / 详情（经 @/api 推导类型，避免组件直连绑定目录）。 */
type ArtifactItem = Awaited<ReturnType<typeof ArtifactService.ListByConversation>>[number]
type ArtifactDetail = NonNullable<Awaited<ReturnType<typeof ArtifactService.GetDetail>>>

const list = ref<ArtifactItem[]>([])
const loading = ref(false)
const saving = ref(false)
const currentId = ref<string | null>(null)
const detail = ref<ArtifactDetail | null>(null)
const viewingVersion = ref(0)
const mode = ref<'preview' | 'edit'>('preview')
const editContent = ref('')

const versionOptions = computed(() =>
  (detail.value?.versions ?? []).map((v) => ({ label: `v${v.version}（${v.createdAt}）`, value: v.version })),
)

const viewingContent = computed(() => {
  const versions = detail.value?.versions ?? []
  const hit = versions.find((v) => v.version === viewingVersion.value)
  return hit?.content ?? ''
})

const renderedPreview = computed(() =>
  detail.value?.artifact.type === 'markdown' ? renderMarkdown(viewingContent.value) : '',
)

watch(() => props.conversationId, () => {
  currentId.value = null
  detail.value = null
  if (visible.value && props.conversationId) void reload()
})

watch([visible, () => props.artifactId, () => props.version], async ([isVisible, artifactId]) => {
  if (!isVisible || !props.conversationId) return
  if (!list.value.length) await reload()
  if (artifactId) await select(artifactId, props.version)
}, { immediate: true })

async function reload() {
  if (!props.conversationId) return
  loading.value = true
  try {
    list.value = await ArtifactService.ListByConversation(props.conversationId)
  } finally {
    loading.value = false
  }
}

async function select(id: string, requestedVersion?: number) {
  if (currentId.value === id && requestedVersion === undefined) return
  currentId.value = id
  mode.value = 'preview'
  if (!props.conversationId) return
  const d = await ArtifactService.GetDetail(props.conversationId, id)
  detail.value = d
  viewingVersion.value = requestedVersion ?? d?.artifact.currentVersion ?? 0
  editContent.value = (d?.versions ?? []).find((v) => v.version === viewingVersion.value)?.content ?? ''
  emit('open-artifact', id, d?.artifact.title, d?.artifact.type)
}

function onVersionChange(version: number) {
  viewingVersion.value = version
  editContent.value = viewingContent.value
}

async function save() {
  if (!detail.value) return
  saving.value = true
  try {
    if (!props.conversationId) return
    const updated = await ArtifactService.UpdateContent(props.conversationId, detail.value.artifact.id, editContent.value)
    await reload()
    if (updated) {
      detail.value = await ArtifactService.GetDetail(props.conversationId, updated.id)
      viewingVersion.value = updated.currentVersion
    }
    message.success(`已保存为 v${updated?.currentVersion ?? ''}`)
  } catch (e: any) {
    message.error(`保存失败：${e?.message ?? e}`)
  } finally {
    saving.value = false
  }
}

async function remove(a: ArtifactItem) {
  if (!window.confirm(`删除产物「${a.title}」？其全部版本将一并删除。`)) return
  try {
    if (!props.conversationId) return
    await ArtifactService.Delete(props.conversationId, a.id)
    if (currentId.value === a.id) {
      currentId.value = null
      detail.value = null
    }
    await reload()
  } catch (e: any) {
    message.error(`删除失败：${e?.message ?? e}`)
  }
}
</script>

<style scoped>
.artifacts-embedded { height: 100%; min-height: 0; }
.artifacts-panel-body { height: 100%; min-height: 0; overflow: auto; padding: var(--w-space-3); }
.artifacts { display: flex; flex-direction: column; gap: var(--w-space-1); }
.list-head { display: flex; justify-content: flex-end; }
.empty { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); line-height: var(--w-line-height); }
.artifact-item { padding: var(--w-space-2) var(--w-space-3); border-radius: var(--w-radius-sm); cursor: pointer; }
.artifact-item:hover { background: var(--w-color-surface-2); }
.artifact-item.active { background: var(--w-color-primary-soft); }
.a-head { display: flex; align-items: center; gap: var(--w-space-2); }
.a-title { font-weight: 600; flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.a-ver { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); font-family: var(--w-font-mono); }
.detail { display: flex; flex-direction: column; gap: var(--w-space-2); }
.detail-toolbar { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-2); }
.version-select { width: 220px; }
.stale-note { color: var(--w-color-warning); font-size: var(--w-font-size-sm); }
.preview { max-height: calc(100vh - 220px); overflow-y: auto; }
.artifacts-embedded .preview { max-height: none; }
.code-view pre {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-sm);
  white-space: pre-wrap; word-break: break-word;
  background: var(--w-color-surface-2); padding: var(--w-space-3);
  border-radius: var(--w-radius-sm);
}
.html-frame-wrap { border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); overflow: hidden; }
.html-frame { width: 100%; height: 320px; border: none; background: var(--w-color-surface); }
.editor { display: flex; flex-direction: column; gap: var(--w-space-2); }
.editor-actions { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
