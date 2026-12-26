<template>
  <aside id="chat-workspace-panel" class="workspace-panel" role="tabpanel" aria-label="工作区">
    <div class="workspace-body">
      <FileTreePanel v-if="activeTab?.kind === 'file'" embedded :show="visible" :path="activeTab.path" @open-file="onOpenFile" />
      <ArtifactsPanel
        v-else-if="activeTab?.kind === 'artifact'"
        embedded
        :model-value="true"
        :conversation-id="conversationId"
        :artifact-id="activeTab.artifactId"
        :version="activeTab.version"
        @open-artifact="onOpenArtifact"
      />
      <RunResultPanel
        v-else-if="activeTab?.kind === 'run'"
        :conversation-id="conversationId"
        :run-id="activeTab.runId"
        @task-action="(action, task) => emit('task-action', action, task)"
        @continue-legacy="(id, runId) => emit('continue-legacy', id, runId)"
      />
      <GoalEvidencePanel v-else-if="activeTab?.kind === 'evidence'" :evidence="activeTab.evidence" />
      <WorkspaceDiffPanel v-else-if="activeTab?.kind === 'diff' && visible" :key="workspaceStore.stateKey + activeTab.id" :tab="activeTab" />
      <ConversationContextPanel v-else-if="activeTab?.kind === 'context' && conversationId" :conversation-id="conversationId" :visible="visible" />
      <div v-else class="workspace-state">
        <Icon name="folder" class="state-icon" />
        <strong>工作区</strong>
        <p>从页头的「+」选择要打开的内容。</p>
        <n-button size="tiny" type="primary" secondary @click="workspaceStore.openFileBrowser()">打开文件</n-button>
      </div>
    </div>
  </aside>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import FileTreePanel from './FileTreePanel.vue'
import ArtifactsPanel from './ArtifactsPanel.vue'
import RunResultPanel from './RunResultPanel.vue'
import GoalEvidencePanel from './GoalEvidencePanel.vue'
import WorkspaceDiffPanel from './WorkspaceDiffPanel.vue'
import ConversationContextPanel from './ConversationContextPanel.vue'
import Icon from './Icon.vue'
import { useWorkspaceStore } from '@/stores/workspace'
import { openWorkspaceFile } from '@/composables/useWorkspaceFile'
import { useConversationStore } from '@/stores/conversation'
import type { ConversationTaskDTO } from '@/api'
import type { TaskAction } from '@/composables/taskPresentation'

defineProps<{ visible: boolean }>()
const emit = defineEmits<{
  (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void
  (e: 'continue-legacy', conversationId: string, runId: string): void
}>()

const workspaceStore = useWorkspaceStore()
const conversationStore = useConversationStore()
const activeTab = computed(() => workspaceStore.activeTab)
const conversationId = computed(() => conversationStore.activeId)

function onOpenFile(path: string): void { void openWorkspaceFile(path) }
function onOpenArtifact(id: string, title?: string, type?: string): void {
  const tab = activeTab.value
  if (id && tab?.kind === 'artifact') workspaceStore.openArtifact(id, tab.version, title, type)
}
</script>

<style scoped>
.workspace-panel { display: flex; flex-direction: column; height: 100%; min-width: 0; min-height: 0; background: var(--w-color-surface); }
.workspace-body { flex: 1; min-height: 0; min-width: 0; overflow: hidden; }
.workspace-state { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: var(--w-space-2); height: 100%; padding: var(--w-space-6); color: var(--w-color-text-3); text-align: center; }
.workspace-state strong { color: var(--w-color-text-2); }
.workspace-state p { margin: 0; max-width: 32ch; font-size: var(--w-font-size-sm); line-height: var(--w-line-height); }
.state-icon { font-size: 28px; color: var(--w-color-primary); }
</style>
