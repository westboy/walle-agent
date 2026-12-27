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
          <EmptyState
            v-if="!list.length && !detail"
            class="artifacts-empty"
            icon="layers"
            title="还没有产物"
            description="生成文档、代码或 HTML 后，会在这里显示。"
          />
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
            <n-button v-if="viewingRunId" size="tiny" @click="openRunSource">查看执行详情</n-button>
            <n-radio-group v-model:value="mode" size="tiny">
              <n-radio-button value="preview">预览</n-radio-button>
              <n-radio-button value="edit">编辑</n-radio-button>
            </n-radio-group>
            <n-select
              v-if="detail.artifact.type === 'code'"
              :value="effectiveLanguage"
              :options="languageOptions"
              size="tiny"
              class="language-select"
              aria-label="代码语言"
              @update:value="onLanguageChange"
            />
          </div>

          <p v-if="viewingVersion !== detail.artifact.currentVersion" class="stale-note">
            正在查看历史版本 v{{ viewingVersion }}，保存将生成新版本 v{{ detail.artifact.currentVersion + 1 }}
          </p>

          <div v-if="detail.artifact.type === 'code'" class="code-editor-wrap">
            <p v-if="editorLimited" class="code-limit-note">内容较大，已关闭语法高亮。</p>
            <CodeEditor
              :key="codeEditorKey"
              v-model="editorContent"
              class="artifact-code-editor"
              :language="effectiveLanguage"
              :readonly="mode === 'preview'"
              :aria-label="`${detail.artifact.title} 代码${mode === 'preview' ? '预览' : '编辑'}`"
              :allow-add-to-chat="!!props.conversationId"
              :chat-context="artifactChatContext"
              @add-to-chat="onAddToChat"
            />
            <div v-if="mode === 'edit'" class="editor-actions">
              <n-button size="tiny" quaternary @click="mode = 'preview'">取消</n-button>
              <n-button size="tiny" type="primary" :loading="saving" @click="save">保存为新版本</n-button>
            </div>
          </div>
          <div v-else-if="mode === 'preview'" class="preview">
            <div v-if="detail.artifact.type === 'html'" class="html-frame-wrap">
              <iframe class="html-frame" sandbox="allow-scripts" :srcdoc="viewingContent" />
            </div>
            <MarkdownContent v-else :source="viewingContent" />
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
      <EmptyState
        v-else
        class="artifacts-empty"
        icon="chat"
        title="尚未选择对话"
        description="选择或创建一个对话后查看其产物。"
      />
    </component>
  </component>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { exceedsCodeHighlightLimits } from '@/composables/useCodeHighlight'
import { CODE_MIRROR_LANGUAGE_OPTIONS, detectCodeLanguage } from '@/composables/codeMirrorLanguage'
import { useArtifactBrowser, type ArtifactBrowserItem } from '@/composables/useArtifactBrowser'
import type { CodeEditorSelection } from '@/composables/codeEditorSelection'
import { useWorkspaceStore } from '@/stores/workspace'
import CodeEditor from './CodeEditor.vue'
import EmptyState from './EmptyState.vue'
import MarkdownContent from './MarkdownContent.vue'

const props = defineProps<{ modelValue: boolean; conversationId: string | null; embedded?: boolean; artifactId?: string | null; version?: number }>()
const emit = defineEmits<{
  (e: 'update:modelValue', v: boolean): void
  (e: 'open-artifact', id: string, title?: string, type?: string): void
}>()

const message = useMessage()
const workspaceStore = useWorkspaceStore()
const visible = computed({ get: () => props.modelValue, set: (v) => emit('update:modelValue', v) })
const {
  list, loading, saving, currentId, detail, viewingVersion, mode, editContent,
  versionOptions, viewingContent, reload, select, save: saveArtifact, remove: removeArtifact,
} = useArtifactBrowser({
  conversationId: () => props.conversationId,
  artifactId: () => props.artifactId,
  version: () => props.version,
  visible: () => visible.value,
  onOpenArtifact: (id, title, type) => emit('open-artifact', id, title, type),
})

const viewingRunId = computed(() => detail.value?.versions.find((version) => version.version === viewingVersion.value)?.runId ?? '')
const languageOptions = CODE_MIRROR_LANGUAGE_OPTIONS
const languageOverrides = ref<Record<string, string>>({})
watch(() => props.conversationId, () => { languageOverrides.value = {} })
const effectiveLanguage = computed(() => {
  const artifact = detail.value?.artifact
  if (!artifact) return ''
  if (Object.hasOwn(languageOverrides.value, artifact.id)) return languageOverrides.value[artifact.id]
  return detectCodeLanguage(artifact.title, viewingContent.value)
})
const editorContent = computed({
  get: () => mode.value === 'preview' ? viewingContent.value : editContent.value,
  set: (value: string) => {
    if (mode.value === 'edit') editContent.value = value
  },
})
const editorLimited = computed(() => exceedsCodeHighlightLimits(editorContent.value))
const artifactChatContext = computed(() => {
  const artifact = detail.value?.artifact
  if (!artifact) return ''
  const title = artifact.title || `产物 ${artifact.id}`
  return viewingVersion.value > 0 ? `${title} · v${viewingVersion.value}` : title
})
const codeEditorKey = computed(() => [
  props.conversationId ?? 'none',
  currentId.value ?? 'none',
  viewingVersion.value,
].join(':'))

function onLanguageChange(value: string | number): void {
  const artifact = detail.value?.artifact
  if (!artifact) return
  languageOverrides.value[artifact.id] = String(value)
}

function onAddToChat(selection: CodeEditorSelection): void {
  workspaceStore.addCodeSelectionToComposer(selection)
}

function openRunSource(): void {
  if (viewingRunId.value) workspaceStore.openRun(viewingRunId.value)
}

function onVersionChange(version: number) {
  viewingVersion.value = version
  editContent.value = viewingContent.value
}

async function save() {
  try {
    const updated = await saveArtifact()
    if (updated) message.success(`已保存为 v${updated.currentVersion}`)
  } catch (e: any) {
    message.error(`保存失败：${e?.message ?? e}`)
  }
}

async function remove(item: ArtifactBrowserItem) {
  if (!window.confirm(`删除产物「${item.title}」？其全部版本将一并删除。`)) return
  try {
    await removeArtifact(item)
  } catch (e: any) {
    message.error(`删除失败：${e?.message ?? e}`)
  }
}
</script>

<style scoped>
.artifacts-embedded { height: 100%; min-height: 0; }
.artifacts-panel-body { display: flex; flex-direction: column; height: 100%; min-height: 0; overflow: hidden; padding: var(--w-space-4); }
.artifacts { display: flex; flex: 0 0 auto; flex-direction: column; gap: var(--w-space-1); max-height: 34%; overflow: auto; scrollbar-width: thin; scrollbar-color: var(--w-scrollbar-thumb) transparent; }
.list-head { display: flex; justify-content: flex-end; min-height: 28px; }
.artifacts-empty { padding: var(--w-space-4); }
.artifacts-empty :deep(.empty-icon) { width: 36px; height: 36px; font-size: 18px; }
.artifact-item { padding: var(--w-space-2) var(--w-space-3); border-radius: var(--w-radius-sm); cursor: pointer; }
.artifact-item:hover { background: var(--w-workspace-hover-bg); }
.artifact-item.active { background: var(--w-workspace-active-bg); }
.a-head { display: flex; align-items: center; gap: var(--w-space-2); }
.a-title { font-weight: 600; flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.a-ver { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); font-family: var(--w-font-mono); }
.detail { display: flex; flex: 1; min-height: 0; flex-direction: column; gap: var(--w-space-2); }
.detail-toolbar { display: flex; flex: 0 0 auto; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--w-space-2); }
.version-select { width: 220px; }
.language-select { width: 150px; }
.stale-note { flex: 0 0 auto; color: var(--w-color-warning-text); font-size: var(--w-font-size-sm); }
.preview { flex: 1; min-height: 0; overflow: auto; scrollbar-width: thin; scrollbar-color: var(--w-scrollbar-thumb) transparent; }
.code-editor-wrap { display: flex; flex: 1; min-height: 220px; flex-direction: column; gap: var(--w-space-2); }
.artifact-code-editor { flex: 1; min-height: 180px; }
.code-limit-note { flex: 0 0 auto; margin: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); line-height: var(--w-line-height); }
.html-frame-wrap { border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); overflow: hidden; }
.html-frame { width: 100%; height: 320px; border: none; background: var(--w-color-surface); }
.editor { display: flex; flex: 1; min-height: 0; flex-direction: column; gap: var(--w-space-2); overflow: auto; }
.editor-actions { display: flex; flex: 0 0 auto; justify-content: flex-end; gap: var(--w-space-2); }
</style>
