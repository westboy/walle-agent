/* ChatView：对话与工作区共享页头，保留会话内的输入与执行状态。 */
<template>
  <section ref="chatViewEl" class="chat-view" :class="{ 'is-narrow': narrow, 'is-maximized': maximized, 'is-resizing-workspace': workspaceResizing, 'has-minimap': minimapVisible }" :style="workspaceStyle">
    <ChatHeader
      v-if="activeId && (!isEmpty || historyLoading || workspaceOpen)"
      ref="chatHeaderEl"
      :project-name="activeProjectName"
      :conversation-title="activeTitle"
      :directory-label="directoryLabel"
      :directory-tooltip="directoryTooltip"
      :directory-path="directoryPath"
      :conversation-id="activeId"
      :status-label="headerStatus.label"
      :status-type="headerStatus.type"
      :status-active="headerStatus.active"
      :workspace-open="workspaceOpen"
      :workspace-visible="showWorkspace"
      :browser-open="browserOpen"
      :narrow="narrow"
      :maximized="maximized"
      @toggle-workspace="toggleWorkspace"
      @open-browser="openBrowser"
    >
      <template v-if="activeFullAccessSession" #full-access>
        <span class="full-access-status" title="当前会话已授权完全访问，可随时撤回">
          <Icon name="key" class="full-access-icon" aria-hidden="true" />
          <span role="status">完全访问</span>
          <button
            type="button"
            class="full-access-revoke"
            aria-label="撤回当前会话的完全访问权限"
            :aria-busy="fullAccessStore.revokingSessions.includes(activeFullAccessSession.id)"
            :disabled="fullAccessStore.revokingSessions.includes(activeFullAccessSession.id)"
            @click="onRevokeFullAccessSession(activeFullAccessSession.id)"
          >撤回</button>
        </span>
      </template>
    </ChatHeader>

    <WorkspaceToggleButton
      v-if="activeId && isEmpty && !historyLoading && !workspaceOpen"
      class="empty-workspace-toggle"
      :open="workspaceOpen"
      @toggle="toggleWorkspace"
    />
    <button
      v-if="activeId && isEmpty && !historyLoading && !workspaceOpen"
      type="button"
      class="empty-browser-toggle"
      title="打开浏览器"
      aria-label="打开浏览器"
      @click="openBrowser"
    >
      <Icon name="globe" aria-hidden="true" />
    </button>

    <div class="chat-main" :class="{ 'is-narrow': narrow, 'has-workspace': showWorkspace, 'is-maximized': maximized }">
      <div v-show="showChat" class="chat-column chat-reading" :data-chat-font-size="configStore.chatFontSize">
      <main ref="chatBodyEl" class="chat-body" :class="{ 'is-empty': isEmpty || historyLoading, 'has-messages': !isEmpty && !historyLoading }" @click.capture="onChatMarkdownLinkClick" @click="onChatReferenceClick">
      <!-- 历史消息尚未返回：显示加载态，不显示欢迎空态 -->
      <template v-if="historyLoading">
        <div class="chat-history-loading" role="status" aria-live="polite">
          <LoadingRing />
          <span>正在加载对话…</span>
        </div>
      </template>

      <!-- 空态：问候 + 输入卡整体居中 -->
      <template v-else-if="isEmpty">
        <div class="hero">
          <WalleLogo class="hero-mark" interactive />
          <h2 class="hero-title">你好，我是 walle</h2>
          <p class="hero-sub">今天想做点什么？</p>
        </div>
        <PlanCard
          v-if="currentPlan"
          :plan="currentPlan"
          :busy="planActing"
          @refine="focusComposer"
          @retry="onRetryGeneration"
          @confirm="onConfirmPlan"
          @cancel="onCancelPlan"
          @cancel-run="onCancelImplementation"
        />
        <Composer
          v-if="hasProvider"
          ref="centerComposerEl"
          class="is-center"
          :sending="sending"
          :stopping="stopping"
          :can-send="!!activeId"
          :conversation-id="activeId"
          :active-model-ref="selectedModelRef"
          :reasoning-effort="selectedReasoningEffort"
          :active-preset-id="activePresetId"
          :approval-mode="convStore.activeApprovalMode"
          :goal-starting="goalActing"
          :show-status="hasTaskStatus"
          :active-plan="activePlan"
          :plan-confirmation="planConfirmation"
          :plan-activity="planActivity"
          :workspace-bound="workspaceBound"
          @send="onSend"
          @task-action="onTaskAction"
          @update-approval="convStore.setApprovalMode"
          @update-model="rememberComposerModel"
          @update-effort="rememberComposerReasoningEffort"
          @compare="onCompareSend"
          @plan="onPlan"
          @goal="onGoal"
          @refine="onRefine"
          @choose-workspace="onChooseWorkspace"
          @view-plan="onViewPlan"
          @cancel="onCancel"
        >
          <template #status>
            <TaskStatusChip :conversation-id="activeId" />
          </template>
        </Composer>
        <div v-else class="no-provider-card">
          <span>还没有可用的模型。</span>
          <n-button size="tiny" type="primary" @click="openSettings('provider')">设置模型</n-button>
        </div>
        <RunMetricsBar v-if="hasProvider && activeId" v-bind="footerMetrics" @open-context="workspaceStore.openContext" />
      </template>

      <!-- 会话态：消息流铺满整个 chat-body，输入卡浮动覆盖在底部 -->
      <template v-else>
        <div v-if="goalActing && currentMessages.length === 0" class="goal-criteria-pending-wrap">
          <GoalCriteriaPending />
        </div>
        <MessageList
          v-else
          :messages="currentMessages"
          :plans="activeId ? planStore.plans[activeId] ?? [] : []"
          :task-submitting="taskSubmitting"
          :sending="sending"
          :conversation-id="activeId"
          @task-action="onTaskAction"
          @minimap-visibility="minimapVisible = $event"
        >
          <template #plan="{ plan }">
            <PlanCard
              :key="plan.id"
              :plan="plan"
              :busy="planActing"
              @refine="focusComposer"
              @retry="onRetryGeneration"
              @confirm="onConfirmPlan"
              @cancel="onCancelPlan"
              @cancel-run="onCancelImplementation"
            />
          </template>
          <!-- 多模型对比结果随消息流滚动，不挤占滚动区高度（M5 D6） -->
          <template #footer>
            <section v-if="compareSlots.length" ref="comparePanelEl" class="compare-panel">
              <header class="compare-header">
                <span class="compare-title">对比结果</span>
                <span class="compare-hint">各模型收到同一条提示，不调用工具。可选用一个回答接力。</span>
              </header>
              <div class="compare-grid" :style="{ gridTemplateColumns: `repeat(${compareSlots.length}, minmax(0, 1fr))` }">
                <article v-for="slot in compareSlots" :key="slot.assistantMessageId || slot.modelRef" class="compare-col">
                  <header class="col-header">
                    <span class="col-model" :title="slot.modelRef">{{ slot.modelName }}</span>
                    <n-tag size="small" :bordered="false" :type="statusType(slot.status)">{{ statusLabel(slot.status) }}</n-tag>
                  </header>
                  <div class="col-meta">
                    <span v-if="slot.durationMs">{{ (slot.durationMs / 1000).toFixed(1) }}s</span>
                    <span v-if="slot.inputTokens + slot.outputTokens">{{ slot.inputTokens + slot.outputTokens }} tokens</span>
                  </div>
                  <MarkdownContent :source="slot.answer" class="col-body" link-target="workspace" />
                  <p v-if="slot.status === 'error'" class="col-error">{{ cleanUserFacingError(slot.error, '该模型调用未能完成，请检查模型配置或网络后重试。') }}</p>
                  <footer class="col-footer">
                    <n-button
                      size="tiny"
                      type="primary"
                      :disabled="comparing || slot.status !== 'done' || !slot.answer.trim()"
                      :loading="adopting"
                      @click="onAdopt(slot)"
                    >使用此回答</n-button>
                  </footer>
                </article>
              </div>
            </section>
          </template>
        </MessageList>

        <div ref="composerDockEl" class="composer-dock">
          <GoalDecisionCard v-if="hasActiveGoal" docked @open-evidence="onOpenGoalEvidence" />
          <Composer
            v-if="hasProvider"
            ref="dockedComposerEl"
            :sending="sending || hasRunningGoal"
            :stopping="stopping"
            :can-send="!!activeId"
            :conversation-id="activeId"
            :active-model-ref="selectedModelRef"
            :reasoning-effort="selectedReasoningEffort"
            :active-preset-id="activePresetId"
            :approval-mode="convStore.activeApprovalMode"
            :goal-running="hasRunningGoal"
            :goal-present="hasActiveGoal"
            :goal-starting="goalActing"
            :show-status="hasActiveGoal || hasTaskStatus"
            :active-plan="activePlan"
            :plan-confirmation="planConfirmation"
            :plan-activity="planActivity"
            :workspace-bound="workspaceBound"
            @send="onSend"
            @task-action="onTaskAction"
            @update-approval="convStore.setApprovalMode"
            @update-model="rememberComposerModel"
            @update-effort="rememberComposerReasoningEffort"
            @compare="onCompareSend"
            @plan="onPlan"
            @goal="onGoal"
            @refine="onRefine"
            @choose-workspace="onChooseWorkspace"
            @view-plan="onViewPlan"
            @cancel="onCancel"
          >
            <template #status>
              <GoalStatusChip v-if="hasActiveGoal" :goal="goalStore.activeGoal()" />
              <TaskStatusChip v-else :conversation-id="activeId" />
            </template>
          </Composer>
          <RunMetricsBar v-if="hasProvider" v-bind="footerMetrics" @open-context="workspaceStore.openContext" />
          <div v-else class="no-provider-card">
            <span>还没有可用的模型。</span>
            <n-button size="tiny" type="primary" @click="openSettings('provider')">设置模型</n-button>
          </div>
        </div>
      </template>

      <p v-if="displayError" class="error-banner">{{ displayError }}</p>
      </main>
      </div>
      <div
        v-if="showWorkspace && !narrow && !maximized"
        class="workspace-resizer"
        role="separator"
        aria-label="调整工作区宽度"
        aria-orientation="vertical"
        :aria-valuemin="MIN_WORKSPACE_WIDTH"
        :aria-valuemax="maxWorkspaceWidth"
        :aria-valuenow="workspaceWidth"
        :aria-valuetext="`工作区宽度 ${workspaceWidth} 像素`"
        tabindex="0"
        title="拖动调整工作区宽度，双击恢复自动宽度"
        @pointerdown="startResize"
        @pointermove="onResize"
        @pointerup="stopResize"
        @pointercancel="stopResize"
        @lostpointercapture="stopResize"
        @keydown.left.prevent="resizeByKeyboard(8)"
        @keydown.right.prevent="resizeByKeyboard(-8)"
        @keydown.home.prevent="setWorkspaceWidth(MIN_WORKSPACE_WIDTH)"
        @keydown.end.prevent="setWorkspaceWidth(maxWorkspaceWidth)"
        @dblclick="resetWorkspaceWidth"
      ></div>
      <WorkspacePanel
        v-show="showWorkspace"
        :visible="showWorkspace"
        class="workspace-pane"
        @task-action="onTaskAction"
        @continue-legacy="onLegacyContinue"
      />
    </div>
    <FileUndoDialog />
    <nav v-if="narrow && workspaceOpen" class="mobile-pane-switch" aria-label="窄窗区域切换">
      <n-button size="tiny" :type="mobilePane === 'chat' ? 'primary' : 'tertiary'" @click="workspaceStore.setMobilePane('chat')">对话</n-button>
      <n-button size="tiny" :type="mobilePane === 'workspace' ? 'primary' : 'tertiary'" @click="workspaceStore.setMobilePane('workspace')">工作区</n-button>
    </nav>
    <SubagentDetailDialog />
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import MessageList from '@/components/MessageList.vue'
import Composer from '@/components/Composer.vue'
import RunMetricsBar from '@/components/RunMetricsBar.vue'
import GoalStatusChip from '@/components/GoalStatusChip.vue'
import GoalDecisionCard from '@/components/GoalDecisionCard.vue'
import GoalCriteriaPending from '@/components/GoalCriteriaPending.vue'
import PlanCard from '@/components/PlanCard.vue'
import WorkspacePanel from '@/components/WorkspacePanel.vue'
import FileUndoDialog from '@/components/FileUndoDialog.vue'
import ChatHeader from '@/components/ChatHeader.vue'
import WorkspaceToggleButton from '@/components/WorkspaceToggleButton.vue'
import TaskStatusChip from '@/components/TaskStatusChip.vue'
import SubagentDetailDialog from '@/components/SubagentDetailDialog.vue'
import WalleLogo from '@/components/WalleLogo.vue'
import Icon from '@/components/Icon.vue'
import LoadingRing from '@/components/LoadingRing.vue'
import MarkdownContent from '@/components/MarkdownContent.vue'
import { dialogueDisplayTitle } from '@/composables/dialogueLabels'
import { chatMarkdownFileLink } from '@/composables/markdownLinks'
import { useSettingsDialog } from '@/composables/useSettingsDialog'
import { useConversationStore, type CompareSlotState } from '@/stores/conversation'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import type { ConversationTaskDTO, GoalEvidenceDTO } from '@/api'
import { useConfigStore } from '@/stores/config'
import { useFullAccessStore } from '@/stores/fullAccess'
import { useGoalStore } from '@/stores/goal'
import { planNeedsAnswers } from '@/composables/planReview'
import { planGenerationRequest, type PlanConfirmationState } from '@/composables/planPresentation'
import { toolDisplayName } from '@/composables/toolPresentation'
import { usePlanStore } from '@/stores/plan'
import { useProjectStore } from '@/stores/project'
import { MIN_WORKSPACE_WIDTH, WORKSPACE_RESIZER_TRACK_WIDTH, WORKSPACE_RESIZER_WIDTH, resolveWorkspaceWidth, workspaceWidthLimit } from '@/composables/workspacePaneLayout'
import { useWorkspaceStore } from '@/stores/workspace'
import { useFilePreview } from '@/composables/useFilePreview'
import { openWorkspaceFile, openWorkspaceFileReference } from '@/composables/useWorkspaceFile'
import { normalizeFileReference } from '@/composables/filePreview'
import { useMessageJump } from '@/composables/useMessageJump'
import { useTaskActions } from '@/composables/useTaskActions'
import { chatErrorBannerText, cleanUserFacingError, currentConversationTask, taskHeaderStatus, type TaskAction, type TaskHeaderStatus } from '@/composables/taskPresentation'
import { taskOverviewComposerLabel } from '@/composables/taskOverview'
import { contextPercent, isMeasured } from '@/composables/observabilityFormat'
import { useConversationObservabilityStore } from '@/stores/conversationObservability'
import { useMessageProgressStore } from '@/stores/messageProgress'
import { useBrowserWorkspaceSync } from '@/composables/useBrowserWorkspaceSync'

const convStore = useConversationStore()
const observability = useConversationObservabilityStore()
const progressStore = useMessageProgressStore()
const composerModels = ref<Record<string, string>>({})
const taskStore = useConversationTasksStore()
const configStore = useConfigStore()
const fullAccessStore = useFullAccessStore()
const goalStore = useGoalStore()
const planStore = usePlanStore()
const projectStore = useProjectStore()
const workspaceStore = useWorkspaceStore()
useBrowserWorkspaceSync()
const { open: openSettings } = useSettingsDialog()

const { requestedPath: requestedFilePath, consume: consumeFilePreview } = useFilePreview()
const { requestedMessageId, request: requestMessageJump, consume: consumeMessageJump } = useMessageJump()
const message = useMessage()
const adopting = ref(false)
const planActions = reactive<Record<string, number>>({})
const planActing = computed(() => !!activeId.value && (planActions[activeId.value] ?? 0) > 0)
const planConfirmations = ref<Record<string, PlanConfirmationState>>({})
const planConfirmation = computed(() => activeId.value ? planConfirmations.value[activeId.value] ?? null : null)
let planConfirmationSequence = 0
const goalActing = ref(false)
const comparePanelEl = ref<HTMLElement>()
const minimapVisible = ref(false)
const chatViewEl = ref<HTMLElement>()
const chatBodyEl = ref<HTMLElement>()
const chatHeaderEl = ref<{ focusWorkspaceToggle: () => void }>()
const centerComposerEl = ref<any>(null)
const dockedComposerEl = ref<any>(null)
const composerDockEl = ref<HTMLElement>()
const narrowViewportWidth = 1000
const workspaceResizerWidth = WORKSPACE_RESIZER_WIDTH
const chatViewWidth = ref(narrowViewportWidth)
const narrow = computed(() => chatViewWidth.value < narrowViewportWidth)
const workspaceResizing = ref(false)
let viewResizeObserver: ResizeObserver | undefined
let workspaceDrag: { pointerId: number; startX: number; startWidth: number; handle: HTMLElement } | undefined

const activeId = computed(() => convStore.activeId)
const activeConversation = computed(() => convStore.activeConversation)
const activeFullAccessSession = computed(() => activeId.value ? fullAccessStore.sessionFor(activeId.value) : undefined)
const activeTitle = computed(() => dialogueDisplayTitle(activeConversation.value?.title))
const currentMessages = computed(() =>
  activeId.value ? convStore.messages[activeId.value] ?? [] : [],
)
const sending = computed(() => convStore.sending)
const stopping = computed(() => convStore.stopping)
const displayError = computed(() => chatErrorBannerText(convStore.error, planStore.error))
const currentPlan = computed(() => planStore.latestPlan)
const activePlan = computed(() => planStore.activePlan)
const workspaceBound = computed(() => activeConversation.value?.workspaceMode !== 'unbound')
const directoryPath = computed(() =>
  activeConversation.value?.effectiveWorkspace || activeConversation.value?.workspacePath || '',
)
const directoryName = computed(() => directoryPath.value.split(/[\\/]/).filter(Boolean).pop() || directoryPath.value)
const activeProjectName = computed(() => {
  const projectId = activeConversation.value?.projectId
  if (!projectId) return '对话'
  return projectStore.projects.find((entry) => entry.id === projectId)?.name || directoryName.value || '项目'
})
const directoryLabel = computed(() => {
  if (activeConversation.value?.workspaceMode === 'legacy') return '默认工作区'
  return directoryName.value || '未绑定目录'
})
const directoryTooltip = computed(() => {
  const detail = directoryPath.value || '未绑定工作目录'
  const error = activeConversation.value?.workspaceError
  return error ? `${detail}\n${error}` : detail
})
const workspaceOpen = computed(() => workspaceStore.open)
const browserOpen = computed(() => workspaceOpen.value && workspaceStore.activeTab?.kind === 'browser')
const maxWorkspaceWidth = computed(() => workspaceWidthLimit(chatViewWidth.value))
const workspaceWidth = computed(() => resolveWorkspaceWidth(workspaceStore.width, chatViewWidth.value))
const mobilePane = computed(() => workspaceStore.mobilePane)
const maximized = computed(() => workspaceOpen.value && !narrow.value && workspaceStore.state.maximized)
const showChat = computed(() => !maximized.value && (!narrow.value || mobilePane.value === 'chat'))
const showWorkspace = computed(() => workspaceOpen.value && (!narrow.value || mobilePane.value === 'workspace'))
const workspaceStyle = computed(() => ({
  '--workspace-width': maximized.value ? '100%' : `${workspaceWidth.value}px`,
  '--workspace-resizer-width': `${WORKSPACE_RESIZER_TRACK_WIDTH}px`,
  '--workspace-resizer-hit-width': `${workspaceResizerWidth}px`,
}))
const compareSlots = computed(() => convStore.compareSlots)
const comparing = computed(() => convStore.comparing)
const hasProvider = computed(() => configStore.hasProvider())
const hasActiveGoal = computed(() => !!goalStore.activeGoal())
const hasRunningGoal = computed(() => goalStore.activeGoal()?.status === 'active')
const hasTaskStatus = computed(() => {
  const id = activeId.value
  if (!id) return false
  return (taskStore.lists[id] ?? []).some((task) =>
    !task.planId && !task.goalId && !!taskOverviewComposerLabel(task),
  )
})
const activeImplementation = computed(() => {
  const plan = activePlan.value
  return plan?.runs.findLast((run) =>
    run.source === 'plan_implementation' &&
    run.planVersion === plan.currentVersion &&
    ['pending', 'running'].includes(run.status),
  )
})
const planActivity = computed(() => {
  const run = activeImplementation.value
  const conversationId = activeId.value
  if (run?.status !== 'running' || !conversationId) return ''
  const message = currentMessages.value.findLast((item) => item.role === 'assistant' && item.runId === run.id)
  if (!message) return ''
  const progress = progressStore.view({ conversationId, runId: run.id, messageId: message.id })
  const parts = progress?.parts ?? message.progress?.parts ?? []
  const call = parts
    .filter((part) => part.kind === 'tools')
    .flatMap((part) => part.calls)
    .findLast((item) => ['queued', 'running', 'waiting_approval'].includes(item.status))
  if (!call) return ''
  const label = call.label && call.label !== call.tool ? call.label : toolDisplayName(call.tool)
  if (call.status === 'waiting_approval') return `等待审批 · ${label}`
  if (call.status === 'queued') return `等待执行 · ${label}`
  return `正在${label}`
})
const explicitRunId = computed(() => activeImplementation.value?.id || convStore.foregroundRunId)
const liveRunId = computed(() =>
  explicitRunId.value ||
  currentMessages.value.findLast((item) => item.role === 'assistant' && item.status === 'streaming' && item.runId)?.runId ||
  null,
)
const latestAssistantRunId = computed(() =>
  currentMessages.value.findLast((item) => item.role === 'assistant' && item.runId)?.runId || null,
)
const headerTask = computed(() => currentConversationTask(
  (taskStore.lists[activeId.value ?? ''] ?? []).filter((task) => !task.planId && !task.goalId),
  taskStore.selectedByConversation[activeId.value ?? ''],
))
const headerStatus = computed<TaskHeaderStatus>(() => {
  if (stopping.value) return { label: '正在停止', type: 'info', active: true }
  if (convStore.fullAccessConfirming) return { label: '等待授权', type: 'warning', active: false }
  if (activeImplementation.value?.status === 'pending') return { label: '待启动', type: 'info', active: false }
  if (activeImplementation.value?.status === 'running') return { label: '实施中', type: 'info', active: true }
  if (comparing.value) return { label: '对比中', type: 'info', active: true }
  if (activePlan.value?.status === 'draft' || activePlan.value?.status === 'refining') return { label: '计划处理中', type: 'info', active: true }
  if (goalActing.value) return { label: '正在推导完成标准', type: 'info', active: true }
  if (hasRunningGoal.value) return { label: '运行中', type: 'info', active: true }
  if (sending.value || liveRunId.value) return { label: '运行中', type: 'info', active: true }
  const task = headerTask.value
  if (task) return taskHeaderStatus(task)
  const goal = goalStore.activeGoal()
  if (goal?.status === 'awaiting_review') return { label: '待验收', type: 'warning', active: false }
  if (goal?.status === 'blocked') return { label: '受阻', type: 'warning', active: false }
  if (goal?.status === 'paused') return { label: '已暂停', type: 'default', active: false }
  if (activePlan.value?.status === 'awaiting') return { label: planNeedsAnswers(activePlan.value) ? '待补充' : '待确认', type: 'warning', active: false }
  if (activePlan.value?.status === 'needs_update') return { label: '计划需更新', type: 'warning', active: false }
  if (activeConversation.value?.workspaceError) return { label: '目录不可用', type: 'error', active: false }
  return { label: '就绪', type: 'default', active: false }
})
const hasActiveExecution = computed(() =>
  sending.value || planActing.value || goalActing.value || hasRunningGoal.value || ['draft', 'refining', 'confirmed'].includes(activePlan.value?.status ?? ''),
)
const composerMetrics = computed(() => {
  if (!activeId.value || comparing.value) return null
  if (explicitRunId.value) return convStore.getRunMetrics(activeId.value, explicitRunId.value)
  if (hasActiveExecution.value) {
    const candidate = convStore.getRunMetrics(activeId.value, liveRunId.value)
    return candidate?.running && matchesActiveSource(candidate.source) ? candidate : null
  }
  return convStore.getRunMetrics(activeId.value, liveRunId.value || latestAssistantRunId.value)
})

function matchesActiveSource(source: string): boolean {
  if (sending.value) return source === 'chat'
  const planStatus = activePlan.value?.status
  if (planStatus === 'confirmed') return source === 'plan_implementation'
  if (planStatus === 'draft' || planStatus === 'refining') return source === 'plan_generation'
  if (planActing.value) return source === 'plan_generation' || source === 'plan_implementation'
  return hasRunningGoal.value && source === 'goal'
}
// 目标可能先于首条消息进入澄清或暂停；使用会话态让目标停靠栏与输入区保持可见。
const isEmpty = computed(() => currentMessages.value.length === 0 && !sending.value && !goalActing.value && !hasActiveGoal.value)
// 切换会话时历史消息尚未返回：显示加载态，避免把“尚未加载”误显示成欢迎空态。
const historyLoading = computed(() => {
  const id = activeId.value
  return !!id && !!convStore.messagesLoading[id] && currentMessages.value.length === 0
})
// 主会话绑定模型：切换会话 / 接力后同步给 Composer 的模型选择
const activeModelRef = computed(() => convStore.activeConversation?.modelRef ?? '')
const selectedModelRef = computed(() =>
  composerModels.value[activeId.value ?? ''] || activeModelRef.value || configStore.defaultModelRef,
)
const selectedReasoningEffort = computed(() =>
  convStore.reasoningEffortFor(activeId.value, selectedModelRef.value),
)
const observedRun = computed(() => {
  const run = observability.run
  if (comparing.value || !run || (hasActiveExecution.value && !liveRunId.value && !run.running)) return undefined
  return run
})
const footerMetrics = computed(() => {
  const run = observedRun.value
  const data = observability.data
  const snapshot = data?.conversationId === activeId.value ? data : undefined
  const context = snapshot?.context
  const currentModel = !context?.modelRef || !selectedModelRef.value || context.modelRef === selectedModelRef.value
  const visibleContext = (currentModel || context?.runId === liveRunId.value) ? context : undefined
  const metrics = run ? convStore.getRunMetrics(activeId.value, run.runId) : composerMetrics.value
  const sessionTokens = snapshot?.session.totalTokens
  const cachePercent = snapshot?.session.cacheHitPercent
  return {
    metrics,
    observedRun: run,
    conversation: !!activeId.value && (currentMessages.value.length > 0 || !!run || !!liveRunId.value || !!metrics ||
      !!context?.requestId || isMeasured(sessionTokens) || isMeasured(cachePercent)),
    sessionTokens,
    cachePercent,
    contextUsedPercent: contextPercent(visibleContext),
    contextInputTokens: visibleContext?.inputTokens,
    contextWindowTokens: visibleContext?.windowTokens,
  }
})

function rememberComposerModel(conversationId: string | null, modelRef: string): void {
  if (conversationId && conversationId === activeId.value) composerModels.value[conversationId] = modelRef
}

function rememberComposerReasoningEffort(reasoningEffort: string): void {
  convStore.setReasoningEffort(activeId.value, selectedModelRef.value, reasoningEffort)
}

watch([activeId, liveRunId, selectedModelRef], ([id, runId, modelRef]) => {
  observability.setScope(id, runId ?? '', modelRef)
}, { immediate: true })
// 主会话绑定能力预设：切换会话时同步给 Composer 的预设选择
const activePresetId = computed(() => convStore.activeConversation?.presetId ?? '')

watch(activeId, (id, previousId) => {
  if (previousId && previousId !== id) taskStore.clearResume(previousId)
  if (id) void taskStore.refresh(id)
  void goalStore.selectConversation(id).catch((cause: unknown) => {
    if (id === activeId.value) message.error(cause instanceof Error ? cause.message : '加载目标失败')
  })
  void planStore.selectConversation(id).catch((cause: unknown) => {
    if (id === activeId.value) planStore.error = cause instanceof Error ? cause.message : String(cause)
  })
}, { immediate: true })

watch(() => taskStore.resumeTarget, (target) => {
  if (!target || target.conversationId !== activeId.value) return
  if (activePlan.value) {
    taskStore.clearResume(target.conversationId)
    message.warning('当前对话正在处理计划，请从计划卡继续。')
    return
  }
  if (narrow.value && workspaceOpen.value) workspaceStore.setMobilePane('chat')
  void focusComposer()
})

watch(
  [activeId, () => activeConversation.value?.effectiveWorkspace, () => activeConversation.value?.workspacePath],
  ([id]) => {
    const root = activeConversation.value?.effectiveWorkspace || activeConversation.value?.workspacePath || 'unbound'
    workspaceStore.syncConversation(id, root)
  },
  { immediate: true },
)

watch(() => workspaceStore.composerFocusRequest, async () => {
  if (workspaceStore.state.maximized) workspaceStore.state.maximized = false
  if (narrow.value && workspaceOpen.value) workspaceStore.setMobilePane('chat')
  await focusComposer()
})

watch(requestedMessageId, async (messageId) => {
  if (!messageId) return
  await nextTick()
  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  document.querySelector<HTMLElement>(`[data-message-id="${messageId}"]`)?.scrollIntoView({
    behavior: reducedMotion ? 'auto' : 'smooth',
    block: 'center',
  })
  consumeMessageJump()
}, { immediate: true })

watch(requestedFilePath, async (path) => {
  if (!path) return
  await openWorkspaceFile(path)
  consumeFilePreview()
}, { immediate: true })

watch([composerDockEl, chatBodyEl], ([dock, body], _, onCleanup) => {
  if (!body) return
  if (!dock) {
    body.style.removeProperty('--composer-height')
    return
  }

  // 消息底部留白和遮罩覆盖完整输入区域，包括窄窗换行后的运行指标。
  const syncHeight = () => {
    const height = dock.offsetHeight
    if (height) body.style.setProperty('--composer-height', `${height}px`)
  }
  const observer = new ResizeObserver(syncHeight)
  observer.observe(dock)
  syncHeight()
  onCleanup(() => observer.disconnect())
}, { flush: 'post' })

onBeforeUnmount(() => {
  observability.setScope(null)
  viewResizeObserver?.disconnect()
  stopResize()
})

function updateChatViewWidth(): void {
  if (chatViewEl.value) chatViewWidth.value = chatViewEl.value.clientWidth
}

function toggleWorkspace(): void {
  workspaceStore.toggle()
  if (!workspaceOpen.value) void nextTick(() => chatHeaderEl.value?.focusWorkspaceToggle())
}

function openBrowser(): void {
  workspaceStore.openBrowser()
}

function startResize(event: PointerEvent): void {
  if (narrow.value || event.button !== 0 || workspaceDrag) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  workspaceDrag = { pointerId: event.pointerId, startX: event.clientX, startWidth: workspaceWidth.value, handle }
  workspaceResizing.value = true
  event.preventDefault()
}

function onResize(event: PointerEvent): void {
  if (!workspaceDrag || workspaceDrag.pointerId !== event.pointerId) return
  setWorkspaceWidth(workspaceDrag.startWidth + workspaceDrag.startX - event.clientX)
}

function stopResize(event?: PointerEvent): void {
  const drag = workspaceDrag
  if (!drag || (event && drag.pointerId !== event.pointerId)) return
  workspaceDrag = undefined
  workspaceResizing.value = false
  if (drag.handle.hasPointerCapture(drag.pointerId)) drag.handle.releasePointerCapture(drag.pointerId)
}

watch([showWorkspace, narrow, () => workspaceStore.stateKey], () => stopResize(), { flush: 'sync' })

function setWorkspaceWidth(value: number): void {
  const nextWidth = resolveWorkspaceWidth(value, chatViewWidth.value)
  if (nextWidth !== workspaceWidth.value) workspaceStore.setWidth(nextWidth)
}

function resetWorkspaceWidth(): void {
  workspaceStore.resetWidth()
}

function resizeByKeyboard(delta: number): void {
  setWorkspaceWidth(workspaceWidth.value + delta)
}

// 对比结果出现时滚入可见区（消息流自动滚底会把它挤到折叠下方）
watch(compareSlots, (slots) => {
  if (slots.length > 0) {
    nextTick(() => comparePanelEl.value?.scrollIntoView({ behavior: 'smooth', block: 'nearest' }))
  }
})

function statusType(s: CompareSlotState['status']) {
  return s === 'done' ? 'success' : s === 'error' ? 'error' : s === 'streaming' ? 'info' : 'default'
}
function statusLabel(s: CompareSlotState['status']) {
  if (s === 'cancelled') return '已取消'
  return s === 'done' ? '已完成' : s === 'error' ? '失败' : s === 'streaming' ? '生成中' : '等待中'
}

async function onSend(content: string, modelRef: string, presetId: string, reasoningEffort: string, approvalMode: string, attachmentIds: string[] = []) {
  const draft = workspaceStore.captureComposerDraft()
  const result = await convStore.send(content, modelRef, presetId, reasoningEffort, approvalMode, attachmentIds)
  if (result) workspaceStore.consumeComposerDraft(draft, attachmentIds)
}

async function locateTaskSource(task: ConversationTaskDTO): Promise<void> {
  if (task.conversationId !== activeId.value) return
  if (narrow.value && workspaceOpen.value) workspaceStore.setMobilePane('chat')
  await nextTick()
  if (task.conversationId !== activeId.value) return
  const source = task.planId
    ? chatViewEl.value?.querySelector<HTMLElement>('[data-plan-id="' + CSS.escape(task.planId) + '"]')
    : task.goalId
      ? chatViewEl.value?.querySelector<HTMLElement>('[data-goal-id="' + CSS.escape(task.goalId) + '"]')
      : undefined
  if (source) {
    source.scrollIntoView({ block: 'nearest' })
    source.focus({ preventScroll: true })
  } else if (task.lastRunId) {
    const sourceMessage = currentMessages.value.find((item) => item.role === 'assistant' && item.runId === task.lastRunId)
    if (sourceMessage) requestMessageJump(sourceMessage.id)
  }
}

async function onTaskAction(action: TaskAction, task: ConversationTaskDTO): Promise<void> {
  try {
    await taskActions.execute(action, task)
  } catch (cause: unknown) {
    message.error(cleanUserFacingError(cause, '本次操作未能完成，请稍后重试。'))
  }
}

async function onLegacyContinue(conversationId: string, runId: string): Promise<void> {
  try {
    await taskActions.continueLegacy(conversationId, runId)
  } catch (cause: unknown) {
    message.error(cleanUserFacingError(cause, '继续执行未能启动，请稍后重试。'))
  }
}

async function onCompareSend(content: string, modelRefs: string[], presetId: string) {
  await convStore.sendCompare(content, modelRefs, presetId)
}

function beginPlanAction(conversationId: string): void {
  planActions[conversationId] = (planActions[conversationId] ?? 0) + 1
}

function endPlanAction(conversationId: string): void {
  planActions[conversationId] = Math.max(0, (planActions[conversationId] ?? 1) - 1)
  if (planActions[conversationId] === 0) delete planActions[conversationId]
}

async function onPlan(content: string, modelRef: string, presetId: string, approvalMode: string) {
  const conversationId = activeId.value
  if (!conversationId || planActing.value) return
  beginPlanAction(conversationId)
  try {
    await planStore.generate(conversationId, content, modelRef, presetId, approvalMode)
    await convStore.reloadMessages(conversationId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '生成计划失败')
  } finally {
    endPlanAction(conversationId)
  }
}

async function onGoal(content: string, modelRef: string, presetId: string, approvalMode: string, requestId: string) {
  const conversationId = activeId.value
  if (!conversationId || goalActing.value) return
  goalActing.value = true
  try {
    await goalStore.start({
      conversationId,
      requestId,
      objective: content,
      modelRef,
      presetId,
      approvalMode,
      criterion: '',
      maxTurns: 0,
      maxTokens: 0,
      maxDurationMin: 0,
      maxActiveDurationMin: 0,
    })
    await convStore.reloadMessages(conversationId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '创建目标失败')
  } finally {
    goalActing.value = false
  }
}

async function onRetryGeneration(target: { planId: string; version: number }) {
  const conversationId = activeId.value
  if (!conversationId || planActing.value) return
  const plan = planStore.plans[conversationId]?.find((entry) => entry.id === target.planId)
  const run = plan?.runs.find((entry) => entry.id === plan.generationRunId)
  let request = planGenerationRequest(currentMessages.value, run)
  if (!request) {
    await convStore.reloadMessages(conversationId)
    request = planGenerationRequest(currentMessages.value, run)
  }
  if (!request) {
    message.warning('原计划请求不可用，请取消计划后重新发起。')
    return
  }
  await onRefine(target, request, selectedModelRef.value, activePresetId.value, convStore.activeApprovalMode)
}

async function onRefine(target: { planId: string; version: number }, content: string, modelRef: string, presetId: string, approvalMode: string) {
  const conversationId = activeId.value
  if (!conversationId || planActing.value) return
  beginPlanAction(conversationId)
  try {
    await planStore.refine(target.planId, target.version, content, modelRef, presetId, approvalMode)
    await convStore.reloadMessages(conversationId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '细化计划失败')
  } finally {
    endPlanAction(conversationId)
  }
}

async function onConfirmPlan(planId: string, version: number) {
  const conversationId = activeId.value
  if (!conversationId || planActing.value) return
  const requestId = ++planConfirmationSequence
  const confirmation: PlanConfirmationState = { conversationId, planId, version, requestId, startedAt: Date.now() }
  planConfirmations.value[conversationId] = confirmation
  beginPlanAction(conversationId)
  try {
    await planStore.confirm(planId, version)
    await convStore.reloadMessages(conversationId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '确认计划失败')
  } finally {
    if (planConfirmations.value[conversationId]?.requestId === requestId) delete planConfirmations.value[conversationId]
    endPlanAction(conversationId)
  }
}

async function onCancelPlan(planId: string, version: number) {
  const conversationId = activeId.value
  if (!conversationId || planActing.value) return
  beginPlanAction(conversationId)
  try {
    await planStore.cancel(planId, version)
    await convStore.reloadMessages(conversationId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '取消计划失败')
  } finally {
    endPlanAction(conversationId)
  }
}

function onOpenGoalEvidence(evidence: GoalEvidenceDTO): void {
  if (evidence.kind === 'file') {
    workspaceStore.openPrimaryFile(evidence.summary)
  } else if (evidence.kind === 'artifact') {
    workspaceStore.openArtifact(evidence.summary, evidence.revision)
  } else {
    workspaceStore.openEvidence(evidence)
  }
}

async function onCancelImplementation(runId: string) {
  const conversationId = activeId.value
  if (!conversationId || planActing.value) return
  beginPlanAction(conversationId)
  try {
    await planStore.cancelRun(runId)
    await convStore.reloadMessages(conversationId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '取消实施失败')
  } finally {
    endPlanAction(conversationId)
  }
}

async function onRevokeFullAccessSession(sessionId: string): Promise<void> {
  try {
    await fullAccessStore.revokeSession(sessionId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : String(cause))
  }
}

async function onChooseWorkspace(source?: 'full-access') {
  const conversationId = activeId.value
  if (!conversationId) return
  try {
    const updated = await projectStore.chooseAndBind(conversationId)
    if (!updated) return
    if (source === 'full-access' && activeId.value === conversationId) {
      const previousKey = workspaceStore.stateKey
      const draft = workspaceStore.state.composerDraft
      workspaceStore.syncConversation(conversationId, updated.effectiveWorkspace || updated.workspacePath || 'unbound')
      if (workspaceStore.stateKey !== previousKey && !workspaceStore.state.composerDraft) {
        workspaceStore.setComposerDraft(draft)
        workspaceStore.clearComposerDraft(previousKey, draft)
      }
    }
    convStore.upsertConversation(updated)
    message.success(source === 'full-access' ? '工作目录已绑定，可以再次选择「完全访问权限」' : '工作目录已绑定，可以再次选择「计划」')
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '选择工作目录失败')
  }
}

async function onViewPlan(): Promise<void> {
  const plan = activePlan.value
  if (!plan) return
  if (narrow.value && workspaceOpen.value) workspaceStore.setMobilePane('chat')
  await nextTick()
  const card = chatViewEl.value?.querySelector<HTMLElement>(`[data-plan-id="${CSS.escape(plan.id)}"]`)
  if (!card) return
  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  card.scrollIntoView({ behavior: reducedMotion ? 'auto' : 'smooth', block: 'center' })
  card.focus({ preventScroll: true })
}

async function focusComposer() {
  await nextTick()
  const composer = dockedComposerEl.value ?? centerComposerEl.value
  composer?.focus?.()
}

const taskActions = useTaskActions({
  conversationId: () => activeId.value,
  modelRef: () => selectedModelRef.value,
  presetId: () => activePresetId.value,
  approvalMode: () => convStore.activeApprovalMode,
  focusComposer,
  locateSource: locateTaskSource,
  openSettings,
})
const taskSubmitting = computed(() => taskActions.submitting.value)

function onChatMarkdownLinkClick(event: MouseEvent): void {
  const target = event.target
  if (!(target instanceof Element)) return
  const link = target.closest<HTMLAnchorElement>('a[href]')
  if (!link) return
  const fileLink = chatMarkdownFileLink(link.getAttribute('href') ?? '')
  if (fileLink.kind === 'ignored') return
  event.preventDefault()
  event.stopPropagation()
  if (fileLink.kind === 'invalid') {
    message.warning('无法打开该文件链接')
    return
  }
  void openWorkspaceFile(fileLink.path).catch((cause: unknown) => {
    message.error(cleanUserFacingError(cause, '打开文件失败，请稍后重试。'))
  })
}

function onChatReferenceClick(event: MouseEvent): void {
  const target = event.target
  if (!(target instanceof Element)) return
  const code = target.closest('code')
  const raw = code?.textContent?.trim() ?? ''
  if (!raw || raw.length > 240 || raw.includes('\n') || /^https?:/i.test(raw)) return
  const path = normalizeFileReference(raw)
  if (!path || !path.includes('/') && !/\.[A-Za-z0-9]{1,8}$/.test(path)) return
  void openWorkspaceFileReference(path).catch((cause: unknown) => {
    message.error(cleanUserFacingError(cause, '打开文件失败，请稍后重试。'))
  })
}

// 接力：选中回答落入主会话，并切换主会话模型
async function onAdopt(slot: CompareSlotState) {
  const conversationId = activeId.value
  adopting.value = true
  try {
    if (await convStore.adoptCompare(slot)) {
      if (conversationId) delete composerModels.value[conversationId]
      message.success('已接力为主对话回答')
    }
  } finally {
    adopting.value = false
  }
}

async function onCancel() {
  if (convStore.comparing) {
    await convStore.cancelCompare()
    return
  }
  if (hasRunningGoal.value && goalStore.activeGoal()) {
    await goalStore.pause(goalStore.activeGoal()!.id)
    return
  }
  await convStore.cancelActiveRun()
}

onMounted(async () => {
  viewResizeObserver = new ResizeObserver(updateChatViewWidth)
  if (chatViewEl.value) viewResizeObserver.observe(chatViewEl.value)
  updateChatViewWidth()
  await configStore.load()
  await convStore.loadConversations()
})
</script>

<style scoped>
.chat-view {
  --w-chat-track-space: 0px;
  --w-chat-column-outer-width: calc(var(--w-chat-content-width) + var(--w-chat-gutter) + var(--w-chat-gutter) + var(--w-chat-track-space));
  --w-chat-column-start: max(var(--w-chat-gutter), calc((100% - var(--w-chat-column-outer-width)) / 2 + var(--w-chat-gutter) + var(--w-chat-track-space)));
  --w-chat-column-end: max(var(--w-chat-gutter), calc((100% - var(--w-chat-column-outer-width)) / 2 + var(--w-chat-gutter)));
  position: relative; display: flex; flex-direction: column; height: 100%; min-width: 0; background: var(--w-chat-bg);
}
.empty-workspace-toggle {
  position: absolute;
  top: var(--w-space-3);
  right: var(--w-space-4);
  z-index: 4;
}
.empty-browser-toggle {
  position: absolute;
  top: var(--w-space-3);
  right: calc(var(--w-space-4) + 36px);
  z-index: 4;
  width: 28px;
  height: 28px;
  display: grid;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  cursor: pointer;
}
.empty-browser-toggle:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.empty-browser-toggle:focus-visible { outline: 1px solid var(--w-color-primary); }
.empty-browser-toggle .w-icon { width: 16px; height: 16px; }
.chat-main { flex: 1; min-height: 0; min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); overflow: hidden; }
.chat-main.has-workspace:not(.is-narrow):not(.is-maximized) {
  grid-template-columns: minmax(0, 1fr) var(--workspace-resizer-width) var(--workspace-width);
}
.chat-main.is-narrow, .chat-main.is-maximized { grid-template-columns: minmax(0, 1fr); }
.chat-column { min-width: 0; min-height: 0; display: flex; flex-direction: column; container-type: inline-size; }
@container (min-width: 680px) and (max-width: 907px) {
  .chat-view.has-minimap .chat-body { --w-chat-track-space: 40px; }
}
.workspace-pane { width: var(--workspace-width, 560px); min-width: 0; min-height: 0; background: var(--w-color-surface); }
.workspace-resizer {
  position: relative;
  align-self: stretch;
  justify-self: center;
  width: var(--workspace-resizer-hit-width);
  min-width: 0;
  min-height: 0;
  z-index: 2;
  cursor: col-resize;
  touch-action: none;
  user-select: none;
  background: transparent;
}
.workspace-resizer::before {
  content: '';
  position: absolute;
  inset-block: 0;
  left: 50%;
  border-left: 1px solid var(--w-color-border);
  transform: translateX(-50%);
  transition: border-color 120ms ease, border-width 120ms ease;
}
.workspace-resizer::after {
  content: '';
  position: absolute;
  top: 50%;
  left: 50%;
  width: 3px;
  height: 28px;
  border-radius: 999px;
  background: var(--w-divider-handle);
  transform: translate(-50%, -50%);
  transition: background-color 120ms ease, box-shadow 120ms ease;
}
.workspace-resizer:hover, .workspace-resizer:active, .workspace-resizer:focus-visible {
  background: transparent;
  outline: none;
}
.workspace-resizer:hover::before, .workspace-resizer:active::before, .workspace-resizer:focus-visible::before { border-color: var(--w-color-primary); }
.workspace-resizer:hover::after, .workspace-resizer:active::after, .workspace-resizer:focus-visible::after { background: var(--w-color-primary); }
.workspace-resizer:focus-visible::after { box-shadow: 0 0 0 3px color-mix(in srgb, var(--w-color-primary) 16%, transparent); }
.chat-view.is-resizing-workspace, .chat-view.is-resizing-workspace .chat-main { cursor: col-resize; user-select: none; }
.chat-main.is-narrow .workspace-pane { width: 100%; }
.chat-main.is-maximized .workspace-pane { width: 100%; }
.mobile-pane-switch { display: flex; justify-content: center; gap: var(--w-space-1); padding: var(--w-space-1); border-top: 1px solid var(--w-color-border); background: var(--w-color-surface); }
.chat-body { position: relative; flex: 1; min-height: 0; display: flex; flex-direction: column; }
/* 会话态：消息区铺满整个 chat-body，输入卡浮动覆盖，滚动条可一直到窗口底部 */
.chat-body.has-messages .message-list-wrap { position: absolute; inset: 0; }
.goal-criteria-pending-wrap {
  position: absolute;
  inset: 0 0 var(--composer-height, 0px);
  z-index: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--w-space-6);
  padding-inline: var(--w-chat-column-start) var(--w-chat-column-end);
}
.composer-dock {
  position: absolute; left: 0; right: var(--w-chat-scrollbar-space); bottom: 0;
  z-index: 3;
  padding-inline: var(--w-chat-column-start) var(--w-chat-column-end);
  padding-bottom: var(--w-space-4);
  pointer-events: none;
}
.composer-dock :deep(.composer) { padding: var(--w-space-3) 0 var(--w-space-4); }
.composer-dock :deep(.composer-card) { pointer-events: auto; }
.composer-dock :deep(.chat-queue-bar), .composer-dock :deep(.plan-status-card) { pointer-events: auto; }
.composer-dock :deep(.goal-status-chip), .composer-dock :deep(.task-status-chip) { pointer-events: auto; }
/* 空态：问候 + 输入卡整体垂直居中 */
.chat-body.is-empty { justify-content: center; padding: var(--w-space-6) 0; padding-inline: var(--w-chat-column-start) var(--w-chat-column-end); gap: var(--w-space-6); }
.hero {
  display: flex; flex-direction: column;
  align-items: center; justify-content: center;
  gap: var(--w-space-2); text-align: center;
}
.hero-mark {
  --w-logo-size: 64px;
  width: min(100%, 192px);
  margin-bottom: var(--w-space-1);
}
.hero-title { font-size: 20px; font-weight: 600; color: var(--w-color-text); }
.hero-sub { font-size: var(--w-font-size); color: var(--w-color-text-3); max-width: 420px; line-height: var(--w-line-height); }
.chat-history-loading {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--w-space-2);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
}
.chat-history-loading .loading-ring { color: var(--w-color-primary); }
.no-provider-card {
  max-width: var(--w-chat-content-width); width: 100%; margin: 0 auto;
  padding: var(--w-space-4); text-align: center;
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-lg);
  color: var(--w-color-text-2); font-size: var(--w-font-size-sm);
}
.no-provider-link { color: var(--w-color-primary); cursor: pointer; text-decoration: underline; }
.composer-dock .no-provider-card { margin-top: var(--w-space-3); pointer-events: auto; }
.error-banner {
  position: absolute; top: var(--w-space-2); z-index: 6;
  left: var(--w-chat-column-start); right: var(--w-chat-column-end);
  margin: 0;
  padding: var(--w-space-2) var(--w-space-3);
  background: var(--w-color-danger); color: #fff;
  font-size: var(--w-font-size-sm);
  border-radius: var(--w-radius-sm);
}

/* 对比结果分列（M5 D6） */
.compare-panel {
  width: 100%;
  margin: 0 auto var(--w-space-4);
}
.compare-header { display: flex; align-items: baseline; gap: var(--w-space-3); margin-bottom: var(--w-space-2); }
.compare-title { font-size: var(--w-font-size-lg); font-weight: 600; }
.compare-hint { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.compare-grid { display: grid; gap: var(--w-space-3); align-items: stretch; }
.compare-col {
  display: flex; flex-direction: column;
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  padding: var(--w-space-3);
  min-width: 0;
}
.col-header { display: flex; align-items: center; gap: var(--w-space-2); margin-bottom: var(--w-space-1); }
.col-model {
  font-weight: 600; font-size: var(--w-font-size-sm);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.col-meta {
  font-variant-numeric: tabular-nums;
  display: flex; gap: var(--w-space-3); margin-bottom: var(--w-space-2);
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm); font-family: var(--w-font-mono);
}
.col-body {
  flex: 1; max-height: 420px; overflow-y: auto;
  font-size: var(--w-chat-font-size); line-height: var(--w-chat-line-height);
  word-break: break-word;
}
.col-error {
  margin-top: var(--w-space-2); padding: var(--w-space-2) var(--w-space-3);
  background: var(--w-color-surface-2); border-radius: var(--w-radius-sm);
  color: var(--w-color-danger-text); font-size: var(--w-font-size-sm);
}
.col-footer { margin-top: var(--w-space-2); display: flex; justify-content: flex-end; }
</style>
