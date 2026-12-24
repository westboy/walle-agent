<template>
  <div ref="root" class="attachment" :class="{ photo: isImage, history: !draft }">
    <button type="button" class="open" :title="buttonTitle" :aria-label="'预览 ' + file.name" @click="preview">
      <img v-if="isImage && src" :src="src" :alt="file.name" />
      <Icon v-else :name="isImage ? 'file-image' : isWorkspace ? 'file' : 'file-text'" />
      <span v-if="!isImage" class="detail"><strong>{{ file.name }}</strong><small>{{ kindLabel }} · {{ formatBytes(file.size) }}</small></span>
    </button>
    <button v-if="draft" type="button" class="action" :disabled="disabled" :aria-label="'移除 ' + file.name" title="移除附件" @click="emit('remove')">
      <Icon name="close" />
    </button>
    <button v-else type="button" class="action" :disabled="busy" :aria-label="'再次引用 ' + file.name" title="再次引用" @click="reuse">
      <Icon name="plus" />
    </button>
    <n-modal v-if="show" v-model:show="show" preset="card" style="width: min(840px, 92vw)" :title="file.name">
      <img v-if="isImage" class="preview" :src="src" :alt="file.name" />
      <pre v-else-if="previewable">{{ text }}</pre>
      <p v-else class="workspace-note">此附件会在发送时写入会话工作区 .walle/attachments/，由模型通过工具读取，当前不支持直接预览。</p>
    </n-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, onMounted, onBeforeUnmount } from 'vue'
import { useMessage } from 'naive-ui'
import { ChatService, type AttachmentInfo } from '@/api'
import { attachmentKindLabel, formatBytes, reuseAttachment } from '@/composables/attachments'
import { useWorkspaceStore } from '@/stores/workspace'
import Icon from './Icon.vue'

const props = defineProps<{ file: AttachmentInfo; conversationId: string; draft?: boolean; disabled?: boolean }>()
const emit = defineEmits<{ remove: [] }>()
const workspace = useWorkspaceStore()
const toast = useMessage()
const root = ref<HTMLElement>()
const show = ref(false)
const text = ref('')
const isImage = computed(() => props.file.width > 0)
const isWorkspace = computed(() => props.file.delivery === 'workspace')
const kindLabel = computed(() => attachmentKindLabel(props.file))
const previewable = computed(() => !isWorkspace.value || props.file.mediaType.startsWith('text/'))
const buttonTitle = computed(() => isWorkspace.value
  ? props.file.name + ' · 发送时交付到工作区供工具读取'
  : props.file.name + ' · ' + formatBytes(props.file.size))
const src = ref('')
const busy = ref(false)
let observer: IntersectionObserver | undefined
let pending: Promise<string> | undefined

function read() {
  if (src.value) return Promise.resolve(src.value.slice(src.value.indexOf(',') + 1))
  pending ??= ChatService.GetAttachmentData(props.conversationId, props.file.id).finally(() => { pending = undefined })
  return pending
}
function setImage(encoded: string) {
  src.value = 'data:' + props.file.mediaType + ';base64,' + encoded
}
onMounted(() => {
  if (!isImage.value || !root.value) return
  // 列表按可见区域读取，长会话不常驻所有原图。
  observer = new IntersectionObserver(async ([entry]) => {
    if (!entry.isIntersecting) {
      if (!show.value) src.value = ''
      return
    }
    try { setImage(await read()) } catch { /* 保留文件图标，点击时重试。 */ }
  })
  observer.observe(root.value)
})
onBeforeUnmount(() => observer?.disconnect())

async function preview() {
  if (isWorkspace.value && !previewable.value) {
    show.value = true
    return
  }
  try {
    const encoded = await read()
    if (isImage.value) setImage(encoded)
    else text.value = new TextDecoder().decode(Uint8Array.from(atob(encoded), c => c.charCodeAt(0)))
    show.value = true
  } catch {
    toast.error('附件无法打开，请重新选择')
  }
}

async function reuse() {
  if (workspace.activeConversationId !== props.conversationId || busy.value) return
  busy.value = true
  try {
    reuseAttachment(workspace.state.attachments, props.file)
  } catch (err) {
    toast.warning(err instanceof Error ? err.message : '无法引用附件')
  } finally { busy.value = false }
}
</script>

<style scoped>
.attachment { position: relative; min-width: 0; max-width: 100%; }
button { color: var(--w-color-text); border: 1px solid var(--w-color-border); cursor: pointer; font: inherit; }
button:focus-visible, button:hover { outline: 1px solid var(--w-color-primary); }
.open { display: flex; gap: var(--w-space-2); align-items: center; height: 68px; padding: 0 32px 0 12px; max-width: 100%; border-radius: var(--w-radius-md); background: var(--w-color-surface-2); }
.open .w-icon { font-size: 22px; color: var(--w-color-primary); }
.photo .open { width: 86px; padding: 0; justify-content: center; overflow: hidden; }
.photo.history .open { width: 180px; height: 126px; }
.photo img { width: 100%; height: 100%; object-fit: contain; }
.detail { text-align: left; display: grid; min-width: 0; }
strong { font-weight: var(--w-font-weight-medium); font-size: var(--w-font-size-sm); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 164px; }
small { font-size: var(--w-font-size-xs); color: var(--w-color-text-3); }
.action { position: absolute; top: 4px; right: 4px; border-radius: 50%; width: 22px; height: 22px; display: grid; place-items: center; padding: 0; background: var(--w-color-surface); }
.preview { display: block; max-width: 100%; max-height: 72vh; margin: auto; object-fit: contain; }
pre { max-height: 65vh; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; font: var(--w-font-size-sm)/1.6 var(--w-font-mono); }
.workspace-note { color: var(--w-color-text-2); line-height: 1.6; }
</style>
