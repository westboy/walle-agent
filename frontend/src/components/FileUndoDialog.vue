<template>
  <n-modal v-if="request" :show="true" preset="card" style="width: min(460px, calc(100vw - 32px))"
    :title="request.single ? '撤销此文件的修改？' : '撤销本轮文件修改？'"
    :closable="!outputs.undoing" :mask-closable="!outputs.undoing" :close-on-esc="!outputs.undoing" @update:show="cancel">
    <p>仅处理以下 {{ request.files.length }} 个文件。若发现后续修改，整组将停止撤销。</p>
    <ul>
      <li v-for="file in request.files" :key="file.relativePath">
        <span :class="{ remove: file.diffState === 'added' }">{{ file.diffState === 'added' ? '删除新增文件' : '恢复原内容' }}</span>
        <strong>{{ file.relativePath }}</strong>
      </li>
    </ul>
    <p class="note">对话和历史差异会保留。此操作无法重做。</p>
    <p v-if="failure" class="failure" role="alert">{{ failure }}</p>
    <template #footer>
      <div class="actions">
        <n-button size="small" :disabled="outputs.undoing" @click="cancel">{{ failure ? '关闭' : '取消' }}</n-button>
        <n-button v-if="!failure" size="small" type="error" :loading="outputs.undoing" @click="confirm">确认撤销</n-button>
      </div>
    </template>
  </n-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { useMessageOutputsStore } from '@/stores/messageOutputs'
import { useWorkspaceStore } from '@/stores/workspace'
import { useGitDiffStore } from '@/stores/gitdiff'
import { useFileStore } from '@/stores/file'

const outputs = useMessageOutputsStore()
const workspace = useWorkspaceStore()
const message = useMessage()
const request = computed(() => outputs.undoRequest)
const failure = ref('')
watch(request, () => { failure.value = '' })
watch(() => workspace.stateKey, () => { outputs.undoRequest = null })

function cancel() {
  if (!outputs.undoing) outputs.undoRequest = null
}

async function confirm() {
  const current = request.value
  if (!current || current.entry.conversationId !== workspace.activeConversationId || outputs.undoing) return
  const key = workspace.stateKey
  try {
    const issue = await outputs.confirmUndo()
    if (issue !== null) {
      if (issue && request.value === current) failure.value = issue.message
      return
    }
  } catch (error) {
    if (request.value === current) failure.value = error instanceof Error ? error.message : String(error)
    return
  }
  if (key !== workspace.stateKey) return
  message.success(`已撤销 ${current.files.length} 个文件的修改`)
  const files = useFileStore()
  if (files.currentFile || Object.keys(files.directories).length) void files.refresh()
  const tab = workspace.activeTab
  if (workspace.open && tab?.kind === 'diff' && tab.scope !== 'snapshot') void useGitDiffStore().load()
}
</script>

<style scoped>
p { margin: 0; }
ul { max-height: 40vh; overflow: auto; margin: var(--w-space-3) 0; list-style: none; padding: 0; }
li { display: flex; gap: var(--w-space-3); padding: var(--w-space-2) 0; border-bottom: 1px solid var(--w-color-border); }
li span { flex: 0 0 6em; color: var(--w-color-text-2); }
li strong, .failure { font-weight: 500; overflow-wrap: anywhere; }
.note { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.remove, .failure { color: var(--w-color-danger-text); }
.failure { margin-top: var(--w-space-2); }
.actions { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
