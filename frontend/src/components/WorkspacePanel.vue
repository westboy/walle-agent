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
      <BrowserPanel v-else-if="activeTab?.kind === 'browser' && visible" :browser-tab-id="activeTab.browserTabId" :maximized="workspaceStore.state.maximized" />
      <div v-else class="workspace-state">
        <EmptyState
          class="workspace-empty"
          icon="layers"
          title="选择一个工作区标签"
          description="从顶部「+」打开文件、变更、产物或上下文。"
        >
          <n-button size="tiny" type="primary" secondary @click="workspaceStore.openFileBrowser()">打开文件</n-button>
        </EmptyState>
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
import BrowserPanel from './BrowserPanel.vue'
import EmptyState from './EmptyState.vue'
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
.workspace-state { height: 100%; }
.workspace-empty { height: 100%; }
.workspace-empty :deep(.empty-icon) {
  width: 44px;
  height: 44px;
  border: 1px solid var(--w-color-border);
  background: transparent;
  color: var(--w-color-text-3);
  font-size: 22px;
}
</style>
