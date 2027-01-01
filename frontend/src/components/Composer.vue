/* Composer：会话输入、发起动作与本轮审批选择。Agent 配置由当前会话提供。 */
<template>
  <div class="composer" :class="{ 'is-disabled': !canSend }" @paste.capture="onPaste"
    @dragover.prevent @drop="receiveFiles($event, addFiles)">
    <PlanStatusCard v-if="planStatus" :status="planStatus" @view="emit('view-plan')" />
    <ChatQueueBar :conversation-id="conversationId" />
    <div v-if="hasComposerContext" class="composer-status">
      <div class="composer-context-row">
        <div v-if="taskTarget || (showStatus && $slots.status)" class="composer-context-primary">
          <div v-if="taskTarget" class="composer-task" :class="{ 'is-stale': taskTargetStale }" role="group" aria-label="任务上下文">
            <Icon name="clipboard-list" />
            <span class="task-target-label">{{ taskTargetKindLabel }}</span>
            <span v-if="taskTargetTitle" class="task-target-name" :title="taskTargetTitle">
              {{ taskTargetTitle }}
            </span>
            <span v-if="taskTargetStale" class="task-target-stale" role="status" title="任务状态已更新，请刷新后继续。">
              <Icon name="alert" />
              <span>任务状态已更新</span>
            </span>
            <div class="composer-task-actions">
              <n-button v-if="taskTargetStale" size="tiny" secondary type="warning" :disabled="taskSubmitting || fullAccessWaiting" @click="handleTargetPrimaryAction">刷新任务</n-button>
              <n-button size="tiny" quaternary aria-label="取消任务关联" :disabled="taskSubmitting || fullAccessWaiting" @click="continuation.clearTarget">
                <Icon name="close" />
              </n-button>
            </div>
          </div>
          <slot v-if="showStatus" name="status" />
        </div>
        <span v-if="gitBranch" class="composer-git-branch" :title="gitBranchTooltip" :aria-label="`当前 Git 分支：${gitBranch}`">
          <Icon name="git" />
          <span class="composer-git-branch-name">{{ gitBranch }}</span>
        </span>
      </div>
    </div>
    <div class="composer-card">
      <input ref="fileInput" type="file" hidden multiple :accept="acceptAttachments" aria-label="添加附件" @change="chooseFiles" />
      <ComposerNotices
        v-if="visibleComposerNotices.length"
        :items="visibleComposerNotices"
        @dismiss="dismissComposerNotice"
      />
      <div v-if="conversationId && files.length" class="draft-files" aria-label="待发送附件">
        <template v-for="item in files" :key="item.key">
          <AttachmentCard v-if="item.info" :file="item.info" :conversation-id="conversationId" draft :disabled="inputDisabled" @remove="removeFile(item)" />
          <button v-else type="button" class="pending-file" :title="item.error || item.name" @click="removeFile(item)">
            <span>{{ item.name }}</span><small>{{ item.error || '处理中' }}</small><Icon name="close" />
          </button>
        </template>
      </div>
      <div v-if="fileHint" class="file-hint" role="status">
        <Icon name="alert" /><span>{{ fileHint }}</span>
        <button v-if="switchForImage" type="button" @click="picker?.show()">切换模型</button>
        <button v-if="switchForImage" type="button" @click="openSettings('provider')">模型设置</button>
        <button v-if="fileError" type="button" aria-label="关闭附件提示" @click="fileError = ''">×</button>
      </div>
      <div v-if="pastedCards.length" class="pasted-text-list" aria-label="待发送长文本">
        <div v-for="item in pastedCards" :key="item.id" class="pasted-text-card">
          <n-popover trigger="hover" placement="top-start" :show-arrow="false" class="pasted-text-popover">
            <template #trigger>
              <button type="button" class="pasted-text-open" :aria-label="`查看粘贴文本，${item.lines} 行，${item.chars} 个字符`" @click="previewPasted = item">
                <Icon name="file-text" />
                <span class="pasted-text-copy">
                  <strong class="pasted-text-title">{{ item.title }}</strong>
                  <small class="pasted-text-meta">{{ item.lines }} 行 · {{ item.chars }} 个字符</small>
                </span>
              </button>
            </template>
            <div class="pasted-text-preview">
              <pre class="pasted-text-hover">{{ item.text }}</pre>
              <button type="button" class="pasted-text-more" aria-label="显示更多粘贴文本" @click.stop="previewPasted = item">
                显示更多<Icon name="chevron-down" />
              </button>
            </div>
          </n-popover>
          <button type="button" class="pasted-text-remove" :disabled="inputDisabled" aria-label="移除粘贴文本" title="移除粘贴文本" @click.stop="removePastedText(item)">
            <Icon name="close" />
          </button>
        </div>
      </div>
      <!-- 输入区：斜杠技能浮层以输入框为锚点顶部展开 -->
      <n-popover :show="slashOpen && filteredSlashSkills.length > 0" trigger="manual" placement="top-start" :show-arrow="false" style="padding: 0">
        <template #trigger>
          <n-input
            ref="inputRef"
            v-model:value="text"
            type="textarea"
            :autosize="{ minRows: 2, maxRows: 8 }"
            :placeholder="placeholder"
            :disabled="inputDisabled"
            :bordered="false"
            class="composer-input"
            @keydown.enter="onInputEnter"
            @blur="slashOpen = false"
          />
        </template>
        <div class="slash-menu">
          <div
            v-for="s in filteredSlashSkills"
            :key="s.name"
            class="slash-item"
            @mousedown.prevent="pickSlashSkill(s.name)"
          >
            <Icon name="zap" class="slash-icon" />
            <span class="slash-name">/{{ s.name }}</span>
            <span class="slash-desc">{{ s.description }}</span>
          </div>
          <p v-if="!filteredSlashSkills.length" class="slash-empty">无匹配技能</p>
        </div>
      </n-popover>
      <n-modal :show="previewPasted !== null" preset="card" title="粘贴文本" style="width: min(760px, 92vw)" @update:show="previewPasted = null">
        <pre class="pasted-text-full">{{ previewPasted?.text }}</pre>
      </n-modal>

      <!-- 发送、插话和停止统一放在尾列容器内，避免撑破底栏网格。 -->
      <div v-if="queueSubmitError" class="queue-submit-error" role="alert">{{ queueSubmitError }}</div>
      <div class="composer-foot">
        <div class="composer-options">
          <div class="composer-mode-controls">
            <ComposerMenu
              icon="plus"
              title="添加与更多操作"
              :disabled="!canSend || goalStarting"
              :items="plusItems"
              @select="onPlusSelect"
            />
            <ComposerMenu
              v-if="!compareMode && !toolFreePreset"
              class="composer-mode-control"
              icon="key"
              :label="approvalLabel"
              :title="approvalTitle"
              :disabled="planLocked || !canSend || goalStarting"
              caret
              :trigger-class="fullAccessMode ? 'approval-chip full-access-chip' : 'approval-chip'"
              :items="approvalItems"
              @open="onApprovalMenuOpen"
              @select="onApprovalSelect"
            />
            <div
              v-if="actionModeChip"
              class="composer-action-chip"
              :title="actionModeChip.title"
            >
              <Icon :name="actionModeChip.icon" />
              <span>{{ actionModeChip.label }}</span>
              <span v-if="compareMode" class="compare-count" aria-live="polite">{{ compareModels.length }}/{{ maxCompareModels }}</span>
              <button type="button" class="action-mode-clear" :aria-label="actionModeChip.exitLabel" @click="clearActionMode">
                <Icon name="close" />
              </button>
            </div>
          </div>

          <ComposerMenu
            v-if="!compareMode"
            class="composer-mode-control composer-preset-control"
            icon="layers"
            :label="agentName"
            :title="`能力预设 · ${agentName}`"
            :disabled="!props.conversationId"
            caret
            trigger-class="composer-agent"
            :items="presetItems"
            @select="onPresetSelect"
          />

          <ModelPicker
            v-if="!compareMode"
            ref="picker"
            :require-image="hasImages"
            :models="configStore.availableModels()"
            :selected="selectedModel"
            :effort="effectiveReasoningEffort"
            :allow-effort="ordinary"
            :disabled="planLocked || goalStarting"
            @select="modelRef = $event"
            @effort="emit('update-effort', $event)"
          />
          <n-select
            v-else
            v-model:value="compareModels"
            :options="compareOptions"
            multiple
            filterable
            size="small"
            class="model-select compare-select"
            :placeholder="`选择 1-${maxCompareModels} 个对比模型`"
            :disabled="sending || planLocked || goalStarting"
            max-tag-count="responsive"
          />
        </div>

        <!-- 单一主按钮：运行中且输入为空时停止；有内容或空闲时提交（忙时进入队列）。 -->
        <n-button
          v-if="!sending && taskTargetSubmittable"
          type="primary"
          class="send-btn task-send-btn"
          :disabled="!canSend || planLocked || !sendReady || fullAccessWaiting || taskSubmitting"
          :loading="fullAccessWaiting || taskSubmitting"
          :title="taskSubmitTitle"
          @click="onSend"
        >{{ taskSubmitLabel }}</n-button>
        <n-button
          v-else-if="showStopButton"
          type="error"
          circle
          class="send-btn stop-btn"
          :title="stopping ? '正在停止' : '停止当前生成'"
          aria-label="停止当前生成"
          :loading="stopping"
          @click="onCancel"
        >
          <template #icon><Icon name="square" /></template>
        </n-button>
        <n-button
          v-else
          type="primary"
          circle
          class="send-btn"
          :disabled="primarySendDisabled"
          :loading="primarySendLoading"
          :title="primarySendTitle"
          aria-label="发送"
          @click="onSend"
        >
          <template #icon><Icon name="arrow-up" /></template>
        </n-button>
      </div>
    </div>
    <ComposerBusyDialog :show="busyDialog.show" :title="busyDialog.title" :description="busyDialog.description" />
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useSlots, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { ChatService, SkillService, type ChatInputSubmitInput, type ConversationTaskDTO, type PlanDTO, type PresetDTO } from '@/api'
import { acceptAttachments, attachmentBlocked, attachmentIssue, fileBytes, MAX_ATTACHMENTS_PER_MESSAGE, pastedMessageContent, pastedTextStats, receiveFiles, stageFile, type DraftAttachment, type PastedText } from '@/composables/attachments'
import { useConfigStore } from '@/stores/config'
import { useConversationStore } from '@/stores/conversation'
import { chatQueueReasonText, useChatQueueStore } from '@/stores/chatQueue'
import { useConversationTasksStore, type TaskResumeTarget } from '@/stores/conversationTasks'
import { useFullAccessStore } from '@/stores/fullAccess'
import { gitBranchLabel, gitBranchTitle, useGitContextStore } from '@/stores/gitContext'
import { useWorkspaceStore } from '@/stores/workspace'
import { approvalModeDescription, approvalModeLabel } from '@/composables/approvalLabels'
import { useComposerActionMode } from '@/composables/useComposerActionMode'
import { presetAllowsEntry, presetEntryDisabledReason, presetSwitchDisabledReason } from '@/composables/usePresetAvailability'
import { usePresetCatalog } from '@/composables/usePresetCatalog'
import { useSettingsDialog } from '@/composables/useSettingsDialog'
import { planNeedsAnswers } from '@/composables/planReview'
import { planGenerationFailed, planGenerationRetryable, planStatusPresentation, type PlanConfirmationState } from '@/composables/planPresentation'
import { useTaskContinuation } from '@/composables/useTaskContinuation'
import { taskContinueLabel, type TaskAction } from '@/composables/taskPresentation'
import Icon from './Icon.vue'
import ModelPicker from './ModelPicker.vue'
import AttachmentCard from './AttachmentCard.vue'
import ComposerMenu, { type ComposerMenuItem } from './ComposerMenu.vue'
import ComposerNotices, { type ComposerNoticeItem } from './ComposerNotices.vue'
import ComposerBusyDialog from './ComposerBusyDialog.vue'
import PlanStatusCard from './PlanStatusCard.vue'
import ChatQueueBar from './ChatQueueBar.vue'

const props = defineProps<{
  sending: boolean
  stopping: boolean
  canSend: boolean
  conversationId: string | null
  activeModelRef?: string
  reasoningEffort?: string
  activePresetId?: string
  approvalMode?: string
  goalRunning?: boolean
  goalPresent?: boolean
  goalStarting?: boolean
  showStatus?: boolean
  activePlan?: PlanDTO | null
  planConfirmation?: PlanConfirmationState | null
  planActivity?: string
  workspaceBound?: boolean
}>()
const slots = useSlots()
const emit = defineEmits<{
  (e: 'send', content: string, modelRef: string, presetId: string, reasoningEffort: string, approvalMode: string, attachmentIds?: string[]): void
  (e: 'compare', content: string, modelRefs: string[], presetId: string): void
  (e: 'plan', content: string, modelRef: string, presetId: string, approvalMode: string): void
  (e: 'goal', content: string, modelRef: string, presetId: string, approvalMode: string, requestId: string): void
  (e: 'refine', target: { planId: string; version: number }, content: string, modelRef: string, presetId: string, approvalMode: string): void
  (e: 'update-approval', approvalMode: string): void
  (e: 'update-effort', reasoningEffort: string): void
  (e: 'update-model', conversationId: string | null, modelRef: string): void
  (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void
  (e: 'choose-workspace', source?: 'full-access'): void
  (e: 'view-plan'): void
  (e: 'cancel'): void
}>()

const configStore = useConfigStore()
const conversationStore = useConversationStore()
const taskStore = useConversationTasksStore()
const fullAccessStore = useFullAccessStore()
const gitContext = useGitContextStore()
const workspaceStore = useWorkspaceStore()
const { open: openSettings } = useSettingsDialog()
const message = useMessage()
const text = computed({
  get: () => workspaceStore.state.composerDraft,
  set: (value: string) => workspaceStore.setComposerDraft(value),
})
const inputRef = ref<any>(null)
const fileInput = ref<HTMLInputElement>()
const picker = ref<InstanceType<typeof ModelPicker>>()
const files = computed(() => workspaceStore.state.attachments ?? [])
const attachmentRequestKey = computed(() => files.value.map(item => item.info?.id ?? `pending:${item.key}`).join('|'))
const pastedTexts = computed(() => workspaceStore.state.pastedTexts ?? [])
const pastedCards = computed(() => pastedTexts.value.map(item => ({
  ...item,
  ...pastedTextStats(item.text),
  title: item.text.split(/\r?\n/).find(line => line.trim())?.trim() || '粘贴文本',
})))
const previewPasted = ref<PastedText | null>(null)
const fileError = ref('')
const {
  chip: actionModeChip, planAction, goalAction, compareMode, compareModels,
  requestId: actionRequestId, select: selectActionMode, clear: clearActionMode,
} = useComposerActionMode()
const fullAccessSelected = ref(false)
const activeFullAccessSession = computed(() => props.conversationId ? fullAccessStore.sessionFor(props.conversationId) : undefined)
const fullAccessSessionActive = computed(() => !!activeFullAccessSession.value)
const fullAccessMode = computed(() => fullAccessSelected.value || fullAccessSessionActive.value)
const fullAccessPreparing = ref(false)
const fullAccessWaiting = computed(() => fullAccessPreparing.value || conversationStore.fullAccessConfirming)
const fullAccessError = ref('')
const taskError = ref('')
const queueSubmitting = ref(false)
const queueSubmitError = ref('')
const targetNotice = ref('')
const taskSubmitting = ref(false)
let fullAccessIntent = 0
let fullAccessSessionRequest = { intent: '', id: '' }
let queueRequestIntent = { intent: '', id: '' }
let mounted = true
// 从 props 初始化：组件随空态/会话态切换会重挂载，watch 不会在挂载时补同步
const modelRef = ref(props.activeModelRef || configStore.defaultModelRef)

const presetId = computed(() => props.activePresetId || 'standard')
const { selectablePresets, find: findPreset, load: loadPresets } = usePresetCatalog()
const selectedPreset = computed(() => findPreset(presetId.value))
const entryPreset = computed<PresetDTO | undefined>(() => {
  if (selectedPreset.value) return selectedPreset.value
  if (presetId.value === 'chat' || presetId.value === 'plan') {
    return { id: presetId.value, entries: ['compare'] } as PresetDTO
  }
  return undefined
})
const toolFreePreset = computed(() => presetId.value === 'chat' || selectedPreset.value?.id === 'chat')
const agentName = computed(() => {
  if (presetId.value === 'plan') return '只读分析（旧版）'
  if (presetId.value === 'auto') return '自动（旧版）'
  if (presetId.value === 'chat') return '纯对话'
  return selectedPreset.value?.name || (presetId.value === 'standard' ? '标准' : '能力预设')
})
const applyingPresetId = ref('')
const presetError = ref('')
const hasActivePlan = computed(() => !!props.activePlan && !['done', 'cancelled'].includes(props.activePlan.status))
const presetItems = computed<ComposerMenuItem[]>(() => selectablePresets.value.map((preset) => ({
  key: preset.id,
  icon: preset.icon || 'layers',
  label: preset.name,
  desc: presetSwitchDisabledReason(preset, {
    activeId: presetId.value,
    sending: props.sending,
    goalStarting: props.goalStarting,
    hasActivePlan: hasActivePlan.value,
    hasActiveGoal: props.goalPresent,
  }) || preset.description,
  active: preset.id === presetId.value,
  disabled: preset.id !== presetId.value && !!presetSwitchDisabledReason(preset, {
    activeId: presetId.value,
    sending: props.sending,
    goalStarting: props.goalStarting,
    hasActivePlan: hasActivePlan.value,
    hasActiveGoal: props.goalPresent,
  }),
})))

const approvalMode = computed(() => props.approvalMode ?? '')
const inheritedApprovalMode = computed(() => {
  if (selectedPreset.value) return selectedPreset.value.permissionMode
  if (presetId.value === 'auto') return 'auto'
  if (presetId.value === 'plan' || presetId.value === 'minimal') return 'strict'
  if (['standard', 'creator', 'ptc'].includes(presetId.value)) return 'balanced'
  return ''
})
const effectiveApprovalMode = computed(() => approvalMode.value || inheritedApprovalMode.value)
const fullAccessDescription = computed(() => props.workspaceBound
  ? '首次发送时确认，当前会话持续有效，可随时撤回'
  : '请选择工作目录后，在首次发送时确认')
const fullAccessUnavailableReason = computed(() => {
  if (!fullAccessStore.available) {
    if (fullAccessStore.checking) return ''
    return fullAccessStore.availability?.message || '完全访问暂不可用，请稍后重试'
  }
  if (!props.conversationId) return '请先选择会话'
  if (props.activePlan) return '计划模式下不可用'
  if (actionModeChip.value) return '当前任务入口不可用'
  if (toolFreePreset.value || presetId.value === 'plan') return '当前预设不支持完全访问'
  return ''
})
const approvalLabel = computed(() => {
  if (fullAccessMode.value) return '完全访问'
  return approvalModeLabel(effectiveApprovalMode.value)
})
const approvalTitle = computed(() => {
  if (fullAccessSessionActive.value) return `完全访问 · 会话已授权。${fullAccessDescription.value}。`
  if (fullAccessSelected.value) return `完全访问 · 待确认。${fullAccessDescription.value}。`
  const description = approvalModeDescription(effectiveApprovalMode.value)
  return description ? `${approvalLabel.value}。${description}。` : approvalLabel.value
})

const refineTarget = computed<{ planId: string; version: number } | null>(() => {
  const plan = props.activePlan
  if (!plan || planGenerationFailed(plan) || !['awaiting', 'needs_update', 'interrupted'].includes(plan.status)) return null
  return { planId: plan.id, version: plan.currentVersion }
})
const planStatus = computed(() => planStatusPresentation(props.activePlan, props.planConfirmation, props.planActivity))
const planLocked = computed(() => {
  const plan = props.activePlan
  return (!!plan && (['draft', 'refining', 'confirmed'].includes(plan.status) || planGenerationFailed(plan))) || planStatus.value?.phase === 'confirming'
})
const planHint = computed(() => {
  if (planStatus.value) return ''
  if (!refineTarget.value) return ''
  return planNeedsAnswers(props.activePlan) ? '请回答计划中的问题，提交后重新审阅' : '补充计划 · 实施请从计划卡确认'
})
const ordinary = computed(() => !props.activePlan && !actionModeChip.value)
const continuation = useTaskContinuation(() => props.conversationId, () => ordinary.value)
const { target: taskTarget, targetTask, stale: taskTargetStale } = continuation
const taskTargetSubmittable = computed(() => {
  const target = taskTarget.value
  if (!target || taskTargetStale.value) return false
  if (target.kind === 'legacy') return target.action === 'continue'
  return !!targetTask.value && targetTask.value.recovery.allowedActions.includes(target.action)
})
const taskTargetKindLabel = computed(() => {
  const target = taskTarget.value
  if (!target) return ''
  return target.kind === 'legacy' ? '从此轮继续' : '当前任务'
})
const taskTargetTitle = computed(() => {
  const target = taskTarget.value
  return target?.kind === 'task' ? target.title : ''
})
const taskSubmitLabel = computed(() => {
  const target = taskTarget.value
  if (target?.kind === 'legacy') return '从此轮继续'
  if (target?.action === 'supplement') return '补充信息'
  return targetTask.value ? taskContinueLabel(targetTask.value) : '继续执行'
})
const taskSubmitTitle = computed(() => `${taskSubmitLabel.value}（Enter）`)
const fullAccessEligible = computed(() =>
  !!props.conversationId && !props.activePlan &&
  !actionModeChip.value && !toolFreePreset.value && presetId.value !== 'plan',
)
const inputDisabled = computed(() => !props.canSend || planLocked.value || props.goalStarting)
const queueEnabled = computed(() =>
  props.canSend && ordinary.value && !compareMode.value && !refineTarget.value && !planLocked.value && !props.goalRunning && !props.goalStarting,
)
const hasComposerContent = computed(() =>
  !!text.value.trim() || pastedTexts.value.length > 0 || files.value.length > 0,
)
const showStopButton = computed(() =>
  props.sending && (!queueEnabled.value || !hasComposerContent.value),
)
const canSteerNow = computed(() =>
  queueEnabled.value && props.sending && !!conversationStore.foregroundRunId && hasComposerContent.value,
)
const canSubmitQueue = computed(() =>
  queueEnabled.value && !inputDisabled.value && !queueSubmitting.value && !taskSubmitting.value && !fullAccessWaiting.value &&
  sendReady.value && hasComposerContent.value,
)
const primarySendDisabled = computed(() => {
  if (props.sending) return !canSubmitQueue.value
  return !props.canSend || planLocked.value || (!!taskTarget.value && !taskTargetSubmittable.value) ||
    !hasComposerContent.value || !sendReady.value || fullAccessWaiting.value || taskSubmitting.value || props.goalStarting
})
const primarySendLoading = computed(() => props.sending ? queueSubmitting.value : (fullAccessWaiting.value || taskSubmitting.value || props.goalStarting))
const primarySendTitle = computed(() => props.sending ? '排队发送（Enter）；立即发送（Ctrl/Cmd+Enter）' : '发送（Enter）')
const placeholder = computed(() => {
  if (props.activePlan && planGenerationFailed(props.activePlan)) {
    return planGenerationRetryable(props.activePlan) ? '计划生成失败，请在计划卡重试或取消' : '计划生成失败，请取消后重新发起'
  }
  if (planLocked.value) return '计划正在处理，请等待计划卡更新'
  if (refineTarget.value) {
    if (planNeedsAnswers(props.activePlan)) return '回答计划中的问题，生成新版本'
    const version = refineTarget.value.version
    return version > 0 ? `想调整计划 v${version} 的哪些内容？` : '想调整计划的哪些内容？'
  }
  if (taskTarget.value?.kind === 'task' && taskTarget.value.action === 'supplement') return '补充执行要求、限制条件或期望结果…'
  if (actionModeChip.value) return actionModeChip.value.placeholder
  if (props.sending && queueEnabled.value) return 'Enter 排队发送，Cmd/Ctrl+Enter 立即发送'
  if (files.value.length) return '直接发送附件，或补充你的问题'
  if (pastedTexts.value.length) return '补充你的问题，或直接发送长文本'
  if (toolFreePreset.value) return '直接描述你的问题'
  return '描述你的任务，或输入 / 使用技能'
})
watch([() => props.conversationId, () => workspaceStore.stateKey], () => {
  previewPasted.value = null
  fileError.value = ''
  targetNotice.value = ''
  clearActionMode()
})
watch([() => props.conversationId, () => workspaceStore.stateKey, fullAccessEligible], clearFullAccessChoice, { flush: 'sync' })
watch(() => props.activePlan?.status, (status) => {
  if (planAction.value && (!status || ['done', 'cancelled'].includes(status))) clearActionMode()
})
watch(() => props.goalPresent, (present, previous) => {
  if (!present || previous || !goalAction.value) return
  clearActionMode()
  text.value = ''
})

const selectedModel = computed(() =>
  configStore.availableModels().find((m) => m.ref === modelRef.value),
)

const effectiveReasoningEffort = computed(() => {
  const override = props.reasoningEffort ?? ''
  if (override && selectedModel.value?.reasoningEfforts?.includes(override)) return override
  return selectedModel.value?.reasoningEffort ?? ''
})

watch([text, modelRef, presetId, effectiveReasoningEffort, taskTarget, attachmentRequestKey], () => {
  fullAccessIntent += 1
  fullAccessError.value = ''
  taskError.value = ''
  targetNotice.value = ''
}, { flush: 'sync' })
onBeforeUnmount(() => {
  mounted = false
  gitContext.stopListening()
})

watch([() => props.conversationId, modelRef], ([conversationId, selected]) => {
  emit('update-model', conversationId, selected)
}, { immediate: true, flush: 'post' })

// 与后端 MaxCompareModels 对齐。
const maxCompareModels = 4
const compareOptions = computed(() =>
  configStore.availableModels().map((m) => ({
    label: m.label,
    value: m.ref,
    disabled: compareModels.value.length >= maxCompareModels && !compareModels.value.includes(m.ref),
  })),
)

// 按钮与回车共用同一发送条件，不允许特殊模式静默丢弃已添加的材料。
const fileMode = computed(() => ordinary.value)
const hasImages = computed(() => files.value.some(item => !!item.info?.width))
const fileIssue = computed(() => attachmentIssue(files.value, selectedModel.value?.imageSupport ?? 'unknown', fileMode.value, props.workspaceBound ?? true))
const fileHint = computed(() => fileError.value || fileIssue.value)
const switchForImage = computed(() => fileMode.value && hasImages.value && selectedModel.value?.imageSupport !== 'supported')
const sendReady = computed(() => !fileHint.value && !attachmentBlocked(files.value) && (compareMode.value ? compareModels.value.length > 0 : !!selectedModel.value))
const gitBranch = computed(() => gitContext.snapshot ? gitBranchLabel(gitContext.snapshot) : '')
const gitBranchTooltip = computed(() => gitContext.snapshot ? gitBranchTitle(gitContext.snapshot) : '')
// 阻塞等待用居中弹窗：准备完全访问授权范围（含确认中）、推导目标完成标准。
const busyDialog = computed(() => {
  if (fullAccessWaiting.value) {
    return { show: true, title: '正在准备…', description: '正在确认完全访问授权范围，请稍候。' }
  }
  if (props.goalStarting) {
    return { show: true, title: '正在推导完成标准…', description: '请稍候。' }
  }
  return { show: false, title: '', description: '' }
})
const composerNotices = computed<ComposerNoticeItem[]>(() => {
  const items: ComposerNoticeItem[] = []
  if (presetError.value) {
    items.push({ id: 'preset-error', tone: 'error', title: '预设切换失败', description: presetError.value })
  }
  if (taskError.value) {
    items.push({ id: 'task-error', tone: 'error', title: '操作未完成', description: taskError.value })
  }
  if (fullAccessError.value) {
    items.push({ id: 'full-access-error', tone: 'error', title: '完全访问操作未完成', description: fullAccessError.value })
  }
  if (!props.canSend) {
    items.push({ id: 'no-conversation', tone: 'warning', title: '请先创建对话', description: '创建后即可发送消息。' })
  }
  if (gitContext.notice) {
    items.push({
      id: 'git-branch-notice',
      tone: props.sending || gitContext.notice.whileRunning ? 'warning' : 'info',
      title: '工作区分支变化',
      description: gitContext.notice.message,
    })
  }
  if (planHint.value) {
    items.push({ id: 'plan-hint', tone: 'info', title: planHint.value })
  }
  if (targetNotice.value) {
    items.push({ id: 'target-notice', tone: 'info', title: '任务关联已更新', description: targetNotice.value })
  }
  return items
})
const dismissedComposerNotices = ref<Record<string, string>>({})
const visibleComposerNotices = computed(() => composerNotices.value.filter((item) =>
  dismissedComposerNotices.value[item.id] !== composerNoticeFingerprint(item),
))
const hasComposerContext = computed(() => !!taskTarget.value || (props.showStatus && !!slots.status) || !!gitBranch.value)

function composerNoticeFingerprint(item: ComposerNoticeItem): string {
  return `${item.tone}\u0000${item.title}\u0000${item.description ?? ''}`
}

function dismissComposerNotice(id: string): void {
  const item = composerNotices.value.find((entry) => entry.id === id)
  if (item) dismissedComposerNotices.value[id] = composerNoticeFingerprint(item)
}

watch(composerNotices, (items) => {
  const activeIds = new Set(items.map((item) => item.id))
  for (const id of Object.keys(dismissedComposerNotices.value)) {
    if (!activeIds.has(id)) delete dismissedComposerNotices.value[id]
  }
}, { deep: true, flush: 'sync' })
const gitScope = computed(() => {
  const active = conversationStore.activeConversation
  return {
    conversationId: props.conversationId,
    root: active?.effectiveWorkspace || active?.workspacePath || '',
    workspaceError: active?.workspaceError || '',
  }
})
watch(gitScope, ({ conversationId, root, workspaceError }) => {
  gitContext.setScope(conversationId, root, workspaceError)
}, { immediate: true, flush: 'sync' })
watch(() => props.sending, (running) => gitContext.setRunning(running), { immediate: true, flush: 'sync' })
onMounted(() => gitContext.startListening())

function onPaste(event: ClipboardEvent) {
  if (inputDisabled.value || fullAccessWaiting.value || taskSubmitting.value) return
  receiveFiles(event, addFiles, addPastedText)
}

function addPastedText(value: string) {
  if (!props.conversationId) return
  workspaceStore.addComposerPastedText(value)
}

function removePastedText(item: PastedText) {
  const index = pastedTexts.value.findIndex(entry => entry.id === item.id)
  if (index >= 0) pastedTexts.value.splice(index, 1)
  if (previewPasted.value?.id === item.id) previewPasted.value = null
}

function addFiles(list: File[]) {
  const id = props.conversationId
  if (!id || inputDisabled.value) return
  fileError.value = ''
  const draft = files.value
  for (const file of list) {
    void stageFile(draft, id, file, () => fileBytes(file)).catch(err => {
      if (draft === files.value) fileError.value = err.message
    })
  }
}

function chooseFiles(event: Event) {
  const input = event.target as HTMLInputElement
  if (input.files?.length) addFiles(Array.from(input.files))
  input.value = ''
}

function removeFile(item: DraftAttachment) {
  const id = props.conversationId
  if (!id) return
  files.value.splice(files.value.indexOf(item), 1)
  fileError.value = ''
  if (item.info && !item.historical) {
    void ChatService.DiscardAttachment(id, item.info.id).catch(() => {
      if (props.conversationId === id) fileError.value = '附件副本将在下次启动时清理'
    })
  }
}

// 跟随主会话绑定模型：切换会话或接力（AdoptComparison 改主会话 model_id）后同步选择
watch(
  [() => props.conversationId, () => props.activeModelRef, () => configStore.defaultModelRef],
  ([id, model, fallback], [oldId, oldModel]) => {
    if (id !== oldId || model !== oldModel || !modelRef.value) modelRef.value = model || fallback
  },
)

// 斜杠命令：输入 "/" 时展示技能列表
const slashOpen = ref(false)
const slashQuery = ref('')
const slashSkills = ref<{ name: string; description: string }[]>([])

watch(text, (v) => {
  if (!toolFreePreset.value && v.startsWith('/') && !v.includes(' ')) {
    slashQuery.value = v.slice(1)
    if (slashSkills.value.length === 0) {
      SkillService.ListSkills()
        .then((list) => {
          slashSkills.value = list.filter((s) => s.enabled).map((s) => ({ name: s.name, description: s.description }))
        })
        .catch(() => {})
    }
    slashOpen.value = true
  } else {
    slashOpen.value = false
  }
})

const filteredSlashSkills = computed(() =>
  slashQuery.value
    ? slashSkills.value.filter((s) => s.name.includes(slashQuery.value))
    : slashSkills.value,
)

function pickSlashSkill(name: string) {
  text.value = `/${name} `
  slashOpen.value = false
}

// 「+」快捷菜单：添加本轮材料与发起动作。
// 轨迹、产物和右侧工作区属于页面级入口，不放此处。
const planDisabledReason = computed(() => {
  if (compareMode.value) return '退出多模型对比后可制定计划'
  if (props.activePlan) return '请在计划卡中补充要求或确认实施'
  return presetEntryDisabledReason(entryPreset.value, 'plan')
})

const goalDisabledReason = computed(() => {
  if (compareMode.value) return '退出多模型对比后可设定目标'
  if (refineTarget.value || props.activePlan) return '请先完成或取消当前计划'
  const entryReason = presetEntryDisabledReason(entryPreset.value, 'goal')
  if (entryReason) return entryReason
  if (props.goalPresent) return '请先完成或终止当前目标'
  if (!modelRef.value) return '请先选择模型'
  return ''
})

const compareDisabledReason = computed(() => {
  if (planAction.value || goalAction.value) return '请先退出当前任务入口'
  if (refineTarget.value || props.activePlan) return '请先完成或取消当前计划'
  return presetEntryDisabledReason(entryPreset.value, 'compare')
})

const plusItems = computed<ComposerMenuItem[]>(() => [
  { key: 'attach', section: '本轮材料', icon: 'file', label: '添加附件', desc: `支持图片、Office、PDF 及任意文件，最多 ${MAX_ATTACHMENTS_PER_MESSAGE} 个`,
    disabled: inputDisabled.value || !fileMode.value || files.value.length >= MAX_ATTACHMENTS_PER_MESSAGE },
  {
    key: 'plan',
    section: '任务入口',
    icon: 'file-text',
    label: '制定计划',
    desc: props.activePlan
      ? '请在计划卡中补充要求或确认实施'
      : planDisabledReason.value || (!props.workspaceBound
        ? '选择工作目录'
        : '先生成只读计划，等你确认后再实施'),
    active: planAction.value,
    disabled: !!planDisabledReason.value,
  },
  {
    key: 'goal',
    section: '任务入口',
    icon: 'target',
    label: '设定目标',
    desc: goalDisabledReason.value || '提交后可能立即执行多轮，需要你决定时会提示你',
    active: goalAction.value,
    disabled: !!goalDisabledReason.value,
  },
  { key: 'compare', section: '任务入口', icon: 'columns', label: '多模型对比', desc: compareDisabledReason.value || '同时向所选模型提问，不调用工具', active: compareMode.value, disabled: !!compareDisabledReason.value },
])

const approvalItems = computed<ComposerMenuItem[]>(() => [
  {
    key: 'balanced',
    icon: 'key',
    label: approvalModeLabel('balanced'),
    title: approvalModeDescription(effectiveApprovalMode.value === 'strict' ? 'strict' : 'balanced'),
    active: !fullAccessMode.value && ['strict', 'balanced'].includes(effectiveApprovalMode.value),
  },
  {
    key: 'auto',
    icon: 'zap',
    label: approvalModeLabel('auto'),
    title: approvalModeDescription('auto'),
    active: !fullAccessMode.value && effectiveApprovalMode.value === 'auto',
  },
  {
    key: 'full-access',
    icon: 'key',
    label: '完全访问',
    title: fullAccessUnavailableReason.value || fullAccessDescription.value,
    desc: fullAccessUnavailableReason.value || undefined,
    active: fullAccessMode.value,
    disabled: !fullAccessEligible.value,
  },
])

function onPlusSelect(key: string) {
  if (key === 'attach') {
    fileInput.value?.click()
  } else if (key === 'plan') {
    if (planDisabledReason.value) return
    if (!props.workspaceBound) {
      emit('choose-workspace')
      return
    }
    continuation.clearTarget()
    selectActionMode('plan')
    nextTick(() => inputRef.value?.focus())
  } else if (key === 'goal') {
    if (!props.conversationId || goalDisabledReason.value) return
    continuation.clearTarget()
    clearFullAccessChoice()
    selectActionMode('goal')
    nextTick(() => inputRef.value?.focus())
  } else if (key === 'compare') {
    if (compareMode.value) clearActionMode()
    else {
      if (compareDisabledReason.value) return
      continuation.clearTarget()
      selectActionMode('compare', selectedModel.value?.ref)
    }
    nextTick(() => inputRef.value?.focus())
  }
}

async function onPresetSelect(id: string): Promise<void> {
  const preset = findPreset(id)
  if (!preset || applyingPresetId.value || id === presetId.value) return
  const reason = presetSwitchDisabledReason(preset, {
    activeId: presetId.value,
    sending: props.sending,
    goalStarting: props.goalStarting,
    hasActivePlan: hasActivePlan.value,
    hasActiveGoal: props.goalPresent,
  })
  if (reason) {
    presetError.value = reason
    return
  }
  applyingPresetId.value = id
  presetError.value = ''
  try {
    await conversationStore.setConversationPreset(id)
    // 当前预设已在入口标签显示，成功切换不再追加重复提示。
    if (planAction.value && !presetAllowsEntry(preset, 'plan')) clearActionMode()
    else if (goalAction.value && !presetAllowsEntry(preset, 'goal')) clearActionMode()
    if (preset.id === 'chat') clearFullAccessChoice()
  } catch (error) {
    presetError.value = error instanceof Error ? error.message : String(error)
  } finally {
    applyingPresetId.value = ''
  }
}

function onApprovalMenuOpen(): void {
  void fullAccessStore.refreshAvailability()
}

async function onApprovalSelect(key: string) {
  const cancelling = fullAccessMode.value
  const session = activeFullAccessSession.value
  clearFullAccessChoice()
  if (key === 'full-access') {
    if (!fullAccessEligible.value || cancelling || fullAccessSessionActive.value) return
    if (!fullAccessStore.available) {
      fullAccessError.value = fullAccessStore.availability?.message || '完全访问暂不可用，请稍后重试'
      return
    }
    if (props.workspaceBound) fullAccessSelected.value = true
    else emit('choose-workspace', 'full-access')
    return
  }
  if (session) {
    try {
      await fullAccessStore.revokeSession(session.id)
    } catch (cause: unknown) {
      fullAccessError.value = cause instanceof Error ? cause.message : String(cause)
      return
    }
  }
  if (key === 'balanced') {
    if (!cancelling || effectiveApprovalMode.value === 'auto') {
      emit('update-approval', inheritedApprovalMode.value === 'strict' ? 'strict' : 'balanced')
    }
  } else if (key === 'auto') {
    if (!cancelling || effectiveApprovalMode.value !== 'auto') emit('update-approval', key)
  }
}

function clearFullAccessChoice(): void {
  fullAccessSelected.value = false
  fullAccessError.value = ''
  fullAccessIntent += 1
}

async function handleTargetPrimaryAction(): Promise<void> {
  if (!taskTargetStale.value) return
  const result = await continuation.reselectTarget()
  if (result?.clearedReason === 'task_missing') {
    targetNotice.value = '未找到该任务，已取消关联，可输入新指令继续对话。'
  } else if (result?.clearedReason === 'action_unavailable') {
    targetNotice.value = '任务当前状态已变化，原关联操作已失效，请重新选择操作。'
  }
}

function continuationInput(target: TaskResumeTarget, content: string) {
  const input = {
    content, modelRef: modelRef.value, presetId: presetId.value, reasoningEffort: effectiveReasoningEffort.value,
    approvalMode: approvalMode.value, attachmentIds: files.value.map((item) => item.info!.id),
  }
  const requestTarget = target.kind === 'task'
    ? { taskId: target.taskId, expectedRevision: target.revision }
    : { legacyRunId: target.runId }
  const requestId = taskStore.requestId(target.conversationId, JSON.stringify({ ...requestTarget, ...input, action: target.action, fullAccess: fullAccessMode.value }))
  return { input: { ...input, requestId, action: target.action }, requestTarget }
}

function finishTaskSend(target: TaskResumeTarget, requestId: string): void {
  if (taskStore.resumeTarget === target) taskStore.clearResume(target.conversationId)
  taskStore.finishRequest(target.conversationId, requestId)
  void taskStore.refresh(target.conversationId)
}

async function sendTask(target: TaskResumeTarget, content: string): Promise<void> {
  const draft = workspaceStore.captureComposerDraft()
  const { input } = continuationInput(target, content)
  taskSubmitting.value = true
  taskError.value = ''
  try {
    const result = await conversationStore.continueTask(target, input)
    if (!result) return
    workspaceStore.consumeComposerDraft(draft, input.attachmentIds)
    finishTaskSend(target, input.requestId)
    if (result.existing && target.kind === 'task' && conversationStore.activeId === target.conversationId) {
      const existingTask = taskStore.lists[target.conversationId]?.find((task) => task.id === target.taskId)
      if (existingTask) taskStore.openOverview(existingTask)
    }
  } catch (cause: unknown) {
    if (mounted && taskTarget.value === target) taskError.value = cause instanceof Error ? cause.message : String(cause)
    void refreshTaskAfterFailure(target)
  } finally {
    taskSubmitting.value = false
  }
}

async function refreshTaskAfterFailure(target: TaskResumeTarget): Promise<void> {
  await taskStore.refresh(target.conversationId)
  if (conversationStore.activeId !== target.conversationId || taskStore.resumeTarget !== target) return
  const reviewed = taskStore.lists[target.conversationId]?.find((task) =>
    task.status === 'needs_review' && (target.kind === 'task'
      ? task.id === target.taskId
      : task.source === 'legacy' && task.lastRunId === target.runId),
  )
  if (!reviewed) return
  if (target.kind === 'legacy') taskStore.requestResume(reviewed)
}

async function sendWithFullAccess(content: string, target: TaskResumeTarget | null, attachmentIDs: string[] = []): Promise<void> {
  const conversationId = props.conversationId
  if (!conversationId || !fullAccessEligible.value || !props.workspaceBound) return
  const draft = workspaceStore.captureComposerDraft()
  const draftKey = workspaceStore.stateKey
  const intent = ++fullAccessIntent
  const isSource = () => mounted &&
    conversationStore.activeId === conversationId && workspaceStore.stateKey === draftKey
  const isCurrent = () => isSource() && intent === fullAccessIntent
  const continuationRequest = target ? continuationInput(target, content) : null
  fullAccessPreparing.value = true
  fullAccessError.value = ''
  try {
    const preview = await conversationStore.prepareFullAccess({
      conversationId, content, modelRef: modelRef.value, presetId: presetId.value,
      reasoningEffort: effectiveReasoningEffort.value, attachmentIds: attachmentIDs,
      ...(continuationRequest ? { ...continuationRequest.requestTarget, requestId: continuationRequest.input.requestId, action: continuationRequest.input.action } : {}),
    })
    if (!isCurrent()) return
    if (target && taskTargetStale.value) {
      taskError.value = '任务状态已更新，刷新后再继续。'
      return
    }
    if (!preview?.id || preview.conversationId !== conversationId) throw new Error('未取得当前对话的授权范围，请重新发送。')
    const result = await conversationStore.confirmFullAccess(conversationId, preview.id)
    if (!result) {
      if (isSource()) clearFullAccessChoice()
      return
    }
    workspaceStore.consumeComposerDraft(draft, attachmentIDs)
    if (target && continuationRequest) finishTaskSend(target, continuationRequest.input.requestId)
    if (isSource()) {
      clearFullAccessChoice()
    }
    void fullAccessStore.refresh()
  } catch (cause: unknown) {
    if (isCurrent()) fullAccessError.value = cause instanceof Error ? cause.message : String(cause)
    if (target) void refreshTaskAfterFailure(target)
  } finally {
    fullAccessPreparing.value = false
  }
}

async function sendWithFullAccessSession(content: string, target: TaskResumeTarget | null, attachmentIDs: string[] = []): Promise<void> {
  const conversationId = props.conversationId
  const session = activeFullAccessSession.value
  if (!conversationId || !session || !ordinary.value || !props.workspaceBound) return
  const draft = workspaceStore.captureComposerDraft()
  const draftKey = workspaceStore.stateKey
  const intent = ++fullAccessIntent
  const isSource = () => mounted &&
    conversationStore.activeId === conversationId && workspaceStore.stateKey === draftKey
  const isCurrent = () => isSource() && intent === fullAccessIntent
  const continuationRequest = target ? continuationInput(target, content) : null
  const requestTarget = continuationRequest?.requestTarget ?? {}
  const action = continuationRequest?.input.action
  const requestIntent = JSON.stringify({
    conversationId, sessionId: session.id, content, modelRef: modelRef.value, presetId: presetId.value,
    reasoningEffort: effectiveReasoningEffort.value, attachmentIds: attachmentIDs, ...requestTarget, action,
  })
  if (fullAccessSessionRequest.intent !== requestIntent) fullAccessSessionRequest = { intent: requestIntent, id: crypto.randomUUID() }
  fullAccessPreparing.value = true
  fullAccessError.value = ''
  try {
    if (target && taskTargetStale.value) {
      taskError.value = '任务状态已更新，刷新后再继续。'
      return
    }
    const result = await conversationStore.sendWithFullAccessSession({
      conversationId, sessionId: session.id, requestId: fullAccessSessionRequest.id,
      content, modelRef: modelRef.value, presetId: presetId.value, reasoningEffort: effectiveReasoningEffort.value,
      attachmentIds: attachmentIDs, ...requestTarget, ...(action ? { action } : {}),
    })
    if (!result) return
    fullAccessSessionRequest = { intent: '', id: '' }
    workspaceStore.consumeComposerDraft(draft, attachmentIDs)
    if (target && continuationRequest) finishTaskSend(target, continuationRequest.input.requestId)
    if (isSource()) clearFullAccessChoice()
    void fullAccessStore.refresh()
  } catch (cause: unknown) {
    if (isCurrent()) fullAccessError.value = cause instanceof Error ? cause.message : String(cause)
    if (target) void refreshTaskAfterFailure(target)
  } finally {
    fullAccessPreparing.value = false
  }
}

async function submitQueue(delivery: 'auto' | 'steer'): Promise<void> {
  const conversationId = props.conversationId
  if (!conversationId || queueSubmitting.value || !queueEnabled.value) return
  const target = taskTarget.value
  if (target && taskTargetStale.value) return
  const pastedContent = pastedMessageContent(pastedTexts.value, text.value)
  const content = pastedContent || (target && delivery === 'auto' ? '继续' : '')
  if (delivery === 'steer' && !content) {
    queueSubmitError.value = '请输入插话内容后再发送。'
    return
  }
  if (!content && !files.value.length) return
  if (fullAccessSelected.value && !fullAccessSessionActive.value) {
    fullAccessError.value = '首次完全访问需要先完成确认，请等待当前轮结束后再发送。'
    return
  }
  const targetRunId = conversationStore.foregroundRunId || useChatQueueStore().snapshotFor(conversationId)?.activeRunId || ''
  if (delivery === 'steer' && !targetRunId) {
    queueSubmitError.value = chatQueueReasonText('steer_target_required')
    return
  }
  const attachmentIDs = files.value.map((item) => item.info!.id)
  const sessionId = fullAccessSessionActive.value && ordinary.value ? activeFullAccessSession.value!.id : ''
  const requestKey = JSON.stringify({
    conversationId, delivery, content, modelRef: modelRef.value, presetId: presetId.value,
    reasoningEffort: effectiveReasoningEffort.value, approvalMode: approvalMode.value,
    attachmentIDs, targetRun: delivery === 'steer' ? targetRunId : '',
    sessionId, task: target?.kind === 'task' ? [target.taskId, target.action, target.revision] : null,
  })
  if (queueRequestIntent.intent !== requestKey) queueRequestIntent = { intent: requestKey, id: crypto.randomUUID() }
  const payload: ChatInputSubmitInput = {
    conversationId, requestId: queueRequestIntent.id, delivery, content,
    modelRef: modelRef.value, presetId: presetId.value, reasoningEffort: effectiveReasoningEffort.value,
    approvalMode: approvalMode.value, attachmentIds: attachmentIDs,
    ...(delivery === 'steer' ? { expectedActiveRunId: targetRunId } : {}),
    ...(sessionId ? { fullAccessSessionId: sessionId } : {}),
    ...(target?.kind === 'task' ? { taskId: target.taskId, taskAction: target.action, expectedTaskRevision: target.revision } : {}),
  }
  const draft = workspaceStore.captureComposerDraft()
  const queueStore = useChatQueueStore()
  queueSubmitting.value = true
  queueSubmitError.value = ''
  try {
    const result = await conversationStore.submitChatInput(payload)
    if (result?.ok) {
      workspaceStore.consumeComposerDraft(draft, attachmentIDs)
      queueRequestIntent = { intent: '', id: '' }
      if (result.message && result.disposition === 'queued') queueStore.setFeedback(conversationId, result.message)
      if (target && taskStore.resumeTarget === target) taskStore.clearResume(conversationId)
      slashOpen.value = false
    } else {
      queueSubmitError.value = result?.message || queueStore.feedback[conversationId] || '消息发送未能完成，请稍后重试。'
    }
  } finally {
    queueSubmitting.value = false
  }
}

function isImeComposing(event: KeyboardEvent): boolean {
  return event.isComposing || event.keyCode === 229
}

function onInputEnter(event: KeyboardEvent) {
  if (event.shiftKey || event.altKey || isImeComposing(event)) return
  event.preventDefault()
  if (event.ctrlKey || event.metaKey) {
    if (canSteerNow.value) void submitQueue('steer')
    else if (!props.sending) onSend()
    return
  }
  onSend()
}

function onSend() {
  // 普通聊天统一走队列提交入口：空闲由后端原子立即启动，已有等待项时排队到队尾，
  // 避免前端按本地 sending=false 判断“空闲”后用旧接口插队越过尚未派发的队列消息。
  const plainChatQueueable = queueEnabled.value && !taskTarget.value && !fullAccessSelected.value &&
    !(ordinary.value && fullAccessSessionActive.value) && !goalAction.value && !planAction.value &&
    !refineTarget.value && !compareMode.value && !fullAccessWaiting.value && !taskSubmitting.value
  if (props.sending || plainChatQueueable) {
    void submitQueue('auto')
    return
  }
  const target = taskTarget.value
  if (target && taskTargetStale.value) {
    void handleTargetPrimaryAction()
    return
  }
  if (target && !taskTargetSubmittable.value) return
  const pastedContent = pastedMessageContent(pastedTexts.value, text.value)
  if (target?.action === 'supplement' && !pastedContent) {
    message.warning('请输入补充信息后再发送。')
    return
  }
  const allowContinueFallback = !target || target.kind === 'legacy' || target.action === 'continue'
  if (!pastedContent && !allowContinueFallback) {
    taskError.value = '请输入本次操作的内容后再发送。'
    return
  }
  if ((!pastedContent && !files.value.length) || !sendReady.value || planLocked.value || props.sending || props.goalStarting || fullAccessWaiting.value || taskSubmitting.value) return
  taskError.value = ''
  fullAccessError.value = ''
  targetNotice.value = ''
  const content = pastedContent || (target ? '继续' : '')
  const attachmentIDs = files.value.map(item => item.info!.id)
  if (fullAccessSelected.value) {
    void sendWithFullAccess(content, target, attachmentIDs)
    return
  }
  if (ordinary.value && fullAccessSessionActive.value) {
    void sendWithFullAccessSession(content, target, attachmentIDs)
    return
  }
  if (target) {
    void sendTask(target, content)
    return
  }
  if (goalAction.value) {
    if (!props.conversationId || goalDisabledReason.value || !actionRequestId.value) return
    text.value = ''
    workspaceStore.state.pastedTexts = []
    emit('goal', content, modelRef.value, presetId.value, approvalMode.value, actionRequestId.value)
    clearActionMode()
    slashOpen.value = false
    return
  }
  if (planAction.value || refineTarget.value || compareMode.value) {
    text.value = ''
    workspaceStore.state.pastedTexts = []
  }
  if (planAction.value) {
    emit('plan', content, modelRef.value, presetId.value, approvalMode.value)
    clearActionMode()
  } else if (refineTarget.value) {
    emit('refine', refineTarget.value, content, modelRef.value, presetId.value, approvalMode.value)
  } else if (compareMode.value) {
    // 去重后交给 store 走 CompareModels（后端同样拒绝重复引用）
    emit('compare', content, [...new Set(compareModels.value)], presetId.value)
  } else {
    emit('send', content, modelRef.value, presetId.value, effectiveReasoningEffort.value, approvalMode.value, attachmentIDs)
  }
  slashOpen.value = false
}

defineExpose({ focus: () => inputRef.value?.focus() })

function onCancel() {
  emit('cancel')
}

watch([presetId, entryPreset], ([, preset]) => {
  if (!preset || compareMode.value) return
  if (planAction.value && !presetAllowsEntry(preset, 'plan')) clearActionMode()
  else if (goalAction.value && !presetAllowsEntry(preset, 'goal')) clearActionMode()
  if (preset.id === 'chat') clearFullAccessChoice()
})

void loadPresets()
</script>

<style scoped>
.queue-submit-error {
  margin: var(--w-space-2) 0 0;
  color: var(--w-color-danger-text);
  font-size: var(--w-font-size-xs, 12px);
  line-height: 1.4;
}
.composer {
  position: relative;
  z-index: 3;
  padding: var(--w-space-3) var(--w-space-6) var(--w-space-4);
}
/* 空态悬浮：去掉停靠感，卡片直接浮在背景上（投影替代分隔线） */
.composer.is-center { padding: 0; }
.composer-status {
  width: 100%;
  max-width: var(--w-chat-content-width);
  margin: 0 auto var(--w-space-2);
  pointer-events: auto;
}
.composer-context-row,
.composer-context-primary {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  min-width: 0;
  gap: var(--w-space-1) var(--w-space-2);
  width: 100%;
}
.composer-context-primary { flex: 1 1 280px; }
.composer-git-branch {
  display: inline-flex;
  align-items: center;
  flex: 0 1 auto;
  gap: var(--w-space-2);
  max-width: min(100%, 260px);
  min-height: 28px;
  margin-inline-start: auto;
  padding: var(--w-space-1) var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-xs);
}
.composer-git-branch > .w-icon { flex-shrink: 0; color: var(--w-color-info); }
.composer-git-branch-name {
  min-width: 0;
  overflow: hidden;
  font-family: var(--w-font-mono);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.file-hint {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--w-space-2);
  width: 100%;
  margin-bottom: var(--w-space-2);
  color: var(--w-color-warning-text);
  font-size: var(--w-font-size-xs);
  overflow-wrap: anywhere;
}
.file-hint .w-icon { flex-shrink: 0; color: var(--w-color-warning); }
.file-hint button { border: 0; background: transparent; padding: 0; font: inherit; cursor: pointer; color: var(--w-color-link); }
.draft-files { display: flex; flex-wrap: wrap; gap: var(--w-space-2); margin-bottom: var(--w-space-2); max-height: 152px; overflow: auto; }
.pending-file { display: flex; gap: var(--w-space-2); align-items: center; background: var(--w-color-surface-2); border: 0; border-radius: var(--w-radius-sm); color: var(--w-color-text); padding: var(--w-space-2); max-width: 100%; cursor: pointer; }
.pending-file span { max-width: 140px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pending-file small { color: var(--w-color-warning-text); }
.pasted-text-list { display: flex; flex-wrap: wrap; gap: var(--w-space-1); margin-bottom: var(--w-space-1); }
.pasted-text-card { position: relative; flex: 0 1 360px; min-width: 0; max-width: 100%; }
.pasted-text-open {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  min-width: 0;
  padding: var(--w-space-1) 30px var(--w-space-1) var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.pasted-text-open:hover, .pasted-text-open:focus-visible { border-color: var(--w-color-primary); outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
.pasted-text-open > .w-icon { flex-shrink: 0; width: 14px; height: 14px; color: var(--w-color-primary); }
.pasted-text-copy { display: flex; flex: 1; align-items: baseline; gap: 6px; min-width: 0; }
.pasted-text-title { min-width: 0; overflow: hidden; font-size: var(--w-font-size-xs); font-weight: var(--w-font-weight-medium); text-overflow: ellipsis; white-space: nowrap; }
.pasted-text-meta { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.pasted-text-remove {
  position: absolute;
  top: 50%;
  right: 5px;
  display: grid;
  place-items: center;
  width: 20px;
  height: 20px;
  padding: 0;
  transform: translateY(-50%);
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--w-color-text-3);
  cursor: pointer;
}
.pasted-text-remove:hover, .pasted-text-remove:focus-visible { background: var(--w-color-surface); color: var(--w-color-text); outline: 1px solid var(--w-color-primary); }
.pasted-text-hover, .pasted-text-full {
  margin: 0;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font: var(--w-font-size-xs)/1.6 var(--w-font-mono);
}
.pasted-text-preview { display: grid; gap: var(--w-space-2); }
.pasted-text-hover { max-width: min(520px, 82vw); max-height: 240px; }
.pasted-text-more {
  display: inline-flex;
  align-items: center;
  justify-self: start;
  gap: var(--w-space-1);
  padding: var(--w-space-1) 0 0;
  border: 0;
  border-top: 1px solid var(--w-color-border);
  background: transparent;
  color: var(--w-color-link);
  font: inherit;
  font-size: var(--w-font-size-sm);
  cursor: pointer;
}
.pasted-text-more:hover, .pasted-text-more:focus-visible { color: var(--w-color-primary); outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.pasted-text-more .w-icon { width: 14px; height: 14px; }
.pasted-text-full { max-height: 65vh; }
.composer-card {
  max-width: var(--w-chat-content-width);
  margin: 0 auto;
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-lg);
  padding: var(--w-space-3) var(--w-space-3) var(--w-space-2);
  box-shadow: var(--w-shadow-composer);
  transition: border-color 0.15s ease, box-shadow 0.15s ease;
}
.composer.is-center .composer-card {
  box-shadow: var(--w-shadow-composer);
  padding: var(--w-space-3) var(--w-space-3) var(--w-space-2);
}
.composer-card:focus-within {
  border-color: var(--w-color-primary);
  box-shadow: var(--w-shadow-composer), 0 0 0 3px var(--w-color-primary-soft);
}
.composer.is-center .composer-card:focus-within {
  box-shadow: var(--w-shadow-composer), 0 0 0 3px var(--w-color-primary-soft);
}
.composer.is-disabled .composer-card { opacity: 0.7; }

.composer-card :deep(.n-input),
.composer-card :deep(.n-input .n-input-wrapper),
.composer-card :deep(.n-input textarea) {
  background-color: var(--w-color-surface) !important;
}
.composer-card :deep(.n-input .n-input-wrapper) { padding: 0; }
.composer-card :deep(.n-input textarea) { caret-color: var(--w-color-primary); }
.composer-input { font-size: var(--w-chat-font-size); line-height: var(--w-chat-line-height); }
.composer-action-chip {
  display: flex;
  align-items: center;
  gap: var(--w-space-1);
  width: max-content;
  max-width: 100%;
  flex-shrink: 0;
  padding: var(--w-space-1) var(--w-space-1) var(--w-space-1) var(--w-space-2);
  border-radius: var(--w-radius-md);
  background: var(--w-color-primary-soft);
  color: var(--w-color-selected-text);
  font-size: var(--w-font-size-sm);
  font-weight: var(--w-font-weight-medium);
}
.action-mode-clear {
  display: grid;
  place-items: center;
  min-inline-size: 24px;
  min-block-size: 24px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: inherit;
  cursor: pointer;
}
.action-mode-clear:hover { background: var(--w-color-border); color: var(--w-color-text); }
.action-mode-clear:focus-visible { outline: 1px solid var(--w-color-primary); }
.composer-task {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  flex: 1 1 360px;
  min-width: 0;
  max-width: 100%;
  min-height: 28px;
  padding: 0 var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  pointer-events: auto;
}
.composer-task > .w-icon { flex-shrink: 0; color: var(--w-color-primary); }
.composer-task.is-stale {
  border-color: color-mix(in srgb, var(--w-color-warning) 55%, var(--w-color-border));
  background: color-mix(in srgb, var(--w-color-warning) 9%, var(--w-color-surface-2));
}
.composer-task.is-stale > .w-icon { color: var(--w-color-warning); }
.task-target-label { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); white-space: nowrap; }
.task-target-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.task-target-stale {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  gap: var(--w-space-1);
  color: var(--w-color-warning-text);
  font-size: var(--w-font-size-xs);
  font-weight: var(--w-font-weight-medium);
  white-space: nowrap;
}
.task-target-stale > .w-icon { flex-shrink: 0; color: var(--w-color-warning); font-size: var(--w-font-size-sm); }
.composer-task-actions { display: flex; align-items: center; gap: var(--w-space-1); flex-shrink: 0; margin-inline-start: auto; }
.task-send-btn {
  min-height: 34px;
  padding-inline: var(--w-space-3);
  border-radius: var(--w-radius-md);
  font-weight: var(--w-font-weight-semibold);
  white-space: nowrap;
}

/* 底栏的发送按钮保持固定，其他控件以可用宽度换行。 */
.composer-foot {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: end;
  gap: var(--w-space-1) var(--w-space-2);
  margin-top: var(--w-space-2);
  padding-top: var(--w-space-2);
}
.composer-options,
.composer-mode-controls { display: flex; align-items: center; min-width: 0; gap: var(--w-space-1); }
.composer-options { flex-wrap: wrap; }
.composer-mode-controls { max-width: 100%; flex-wrap: wrap; }
.composer-mode-controls .composer-mode-control { min-width: 0; flex-shrink: 1; }
.composer-mode-control :deep(.approval-chip) { min-width: 0; max-width: 100%; font-weight: var(--w-font-weight-medium); color: var(--w-color-text-2); }
.composer-mode-control :deep(.full-access-chip) { color: var(--w-color-danger-text); }
.composer-mode-control :deep(.trigger-label),
.agent-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.composer-mode-control :deep(.trigger-label) { max-width: 120px; }
.composer-agent {
  display: inline-flex; align-items: center; gap: var(--w-space-1);
  padding: var(--w-space-1) var(--w-space-2);
  max-width: min(100%, 144px); min-width: 0;
  border: 0; border-radius: var(--w-radius-sm); background: transparent;
  color: var(--w-color-text-2); font: inherit; font-size: var(--w-font-size-sm);
  font-weight: var(--w-font-weight-medium);
  cursor: pointer;
}
.composer-agent:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.composer-agent:focus-visible { outline: 1px solid var(--w-color-primary); }
.model-select {
  flex: 1 1 112px;
  min-width: 0;
  max-width: min(100%, 200px);
  margin-inline-start: auto;
}
.model-select :deep(.n-base-selection) { background-color: transparent !important; }
.compare-select { max-width: min(100%, 260px); }
.compare-count { font-variant-numeric: tabular-nums; font-weight: var(--w-font-weight-semibold); }

/* 斜杠菜单：与 ComposerMenu 同款行结构（图标 + 名称 + 描述） */
.slash-menu { min-width: 280px; max-width: 420px; max-height: 240px; overflow-y: auto; padding: var(--w-space-1); }
.slash-item {
  display: flex; gap: var(--w-space-2); align-items: center;
  padding: var(--w-space-2); cursor: pointer;
  border-radius: var(--w-radius-sm);
}
.slash-item:hover { background: var(--w-color-surface-2); }
.slash-icon { color: var(--w-color-primary); font-size: var(--w-icon-size); flex-shrink: 0; }
.slash-name {
  font-family: var(--w-font-mono); color: var(--w-color-primary);
  font-size: var(--w-font-size-sm); font-weight: var(--w-font-weight-semibold); flex-shrink: 0;
}
.slash-desc {
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.slash-empty {
  padding: var(--w-space-3); text-align: center;
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
}
</style>
