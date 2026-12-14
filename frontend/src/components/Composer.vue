/* Composer：会话输入、发起动作与本轮审批选择。Agent 配置由当前会话提供。 */
<template>
  <div class="composer" :class="{ 'is-disabled': !canSend }" @paste.capture="receiveFiles($event, addFiles)"
    @dragover.prevent @drop="receiveFiles($event, addFiles)">
    <div v-if="(showStatus && $slots.status) || planHint || fileHint" class="composer-status">
      <slot v-if="showStatus" name="status" />
      <span v-if="planHint" class="plan-hint" role="status">
        <Icon :name="planLocked ? 'clock' : 'edit'" />
        <span>{{ planHint }}</span>
      </span>
      <span v-else-if="fileHint" class="plan-hint file-hint" role="status">
        <Icon name="alert" /><span>{{ fileHint }}</span>
        <button v-if="switchForImage" type="button" @click="picker?.show()">切换模型</button>
        <button v-if="switchForImage" type="button" @click="openSettings('provider')">模型设置</button>
        <button v-if="fileError" type="button" aria-label="关闭附件提示" @click="fileError = ''">×</button>
      </span>
    </div>
    <div class="composer-card">
      <input ref="fileInput" type="file" hidden multiple :accept="acceptAttachments" aria-label="添加图片或文件" @change="chooseFiles" />
      <div v-if="conversationId && files.length" class="draft-files" aria-label="待发送附件">
        <template v-for="item in files" :key="item.key">
          <AttachmentCard v-if="item.info" :file="item.info" :conversation-id="conversationId" draft :disabled="sending" @remove="removeFile(item)" />
          <button v-else type="button" class="pending-file" :title="item.error || item.name" @click="removeFile(item)">
            <span>{{ item.name }}</span><small>{{ item.error || '处理中' }}</small><Icon name="close" />
          </button>
        </template>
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
            @keydown.enter.exact.prevent="onSend"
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

      <div v-if="taskTarget" class="composer-task" aria-label="继续任务的发送目标">
        <Icon name="list" />
        <span class="task-target-name" :title="taskTarget.title">
          {{ taskTarget.kind === 'legacy' ? '从此轮继续' : '继续：' + taskTarget.title }}
        </span>
        <n-button size="tiny" quaternary aria-label="清除继续任务的目标" :disabled="taskSubmitting || fullAccessWaiting" @click="continuation.clearTarget">
          <Icon name="close" />
        </n-button>
        <n-button v-if="taskTargetStale" size="tiny" secondary @click="continuation.reselectTarget">刷新任务</n-button>
        <n-button v-else-if="taskTargetPrimaryAction" size="tiny" secondary @click="handleTargetPrimaryAction">
          {{ taskTargetPrimaryLabel }}
        </n-button>
      </div>

      <!-- 发送和停止固定在尾列，其他控件随输入卡的可用宽度排列。 -->
      <div class="composer-foot">
        <div class="composer-options">
          <div class="composer-mode-controls">
            <ComposerMenu
              icon="plus"
              title="快捷操作"
              :disabled="!canSend"
              :items="plusItems"
              @select="onPlusSelect"
            />
            <ComposerMenu
              v-if="!compareMode"
              class="composer-mode-control"
              icon="key"
              :label="approvalLabel"
              :title="approvalTitle"
              :disabled="sending || planLocked || !canSend"
              caret
              :trigger-class="fullAccessSelected ? 'approval-chip full-access-chip' : 'approval-chip'"
              :items="approvalItems"
              @select="onApprovalSelect"
            />
            <div
              v-if="actionModeChip"
              class="composer-action-chip"
              :title="goalAction ? '输入目标描述，Enter 直接创建并执行' : '下一条消息先出计划，确认后实施'"
            >
              <Icon :name="actionModeChip.icon" />
              <span>{{ actionModeChip.label }}</span>
              <button type="button" class="action-mode-clear" :aria-label="`退出${actionModeChip.label}模式`" @click="clearActionMode">
                <Icon name="close" />
              </button>
            </div>
          </div>

          <button
            v-if="presetId !== 'standard'"
            type="button"
            class="composer-agent"
            :title="`当前运行模式 · ${agentName}`"
            :aria-label="`当前运行模式 · ${agentName}，打开运行模式`"
            @click="openSettings('presets')"
          >
            <Icon name="layers" />
            <span class="agent-name">{{ agentName }}</span>
          </button>

          <ModelPicker
            v-if="!compareMode"
            ref="picker"
            :require-image="hasImages"
            :models="configStore.availableModels()"
            :selected="selectedModel"
            :effort="effectiveReasoningEffort"
            :allow-effort="ordinary"
            :disabled="sending || planLocked"
            @select="modelRef = $event"
            @effort="reasoningEffort = $event"
          />
          <n-select
            v-else
            v-model:value="compareModels"
            :options="compareOptions"
            multiple
            filterable
            size="small"
            class="model-select compare-select"
            placeholder="选择 1-4 个对比模型"
            :disabled="sending || planLocked"
            max-tag-count="responsive"
          />
        </div>

        <n-button
          v-if="!sending && taskTarget && !taskTargetSubmittable"
          type="primary"
          class="send-btn task-state-btn"
          :disabled="!canSend || planLocked || fullAccessWaiting || taskSubmitting"
          @click="handleTargetPrimaryAction"
        >{{ taskTargetPrimaryLabel }}</n-button>
        <n-button
          v-else-if="!sending && taskTargetSubmittable"
          type="primary"
          class="send-btn task-send-btn"
          :disabled="!canSend || planLocked || !sendReady || fullAccessWaiting || taskSubmitting"
          :loading="fullAccessWaiting || taskSubmitting"
          title="继续执行（Enter）"
          @click="onSend"
        >{{ taskSubmitLabel }}</n-button>
        <n-button
          v-else-if="!sending"
          type="primary"
          circle
          class="send-btn"
          :disabled="!canSend || planLocked || (!text.trim() && !files.length) || !sendReady || fullAccessWaiting || taskSubmitting"
          :loading="fullAccessWaiting || taskSubmitting"
          title="发送（Enter）"
          @click="onSend"
        >
          <template #icon><Icon name="arrow-up" /></template>
        </n-button>
        <n-button v-else type="error" circle class="send-btn" :title="stopping ? '正在停止' : '停止生成'" :loading="stopping" @click="onCancel">
          <template #icon><Icon name="square" /></template>
        </n-button>

        <span v-if="compareMode" class="composer-hint">对比 <b class="compare-count">{{ compareModels.length }}</b>/4 · 仅比较回答</span>
        <span v-else-if="taskError || taskTargetStale" class="composer-hint full-access-error" role="alert">
          {{ taskError || '任务状态已更新，刷新后再继续。' }}
        </span>
        <span v-else-if="fullAccessError" class="composer-hint full-access-error" role="alert">{{ fullAccessError }}</span>
        <span v-else-if="fullAccessPreparing && !conversationStore.fullAccessConfirming" class="composer-hint" role="status">正在核对授权范围</span>
        <span v-else-if="!canSend" class="composer-hint"><Icon name="alert" class="hint-icon" />请先创建对话</span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { ChatService, ConfigService, SkillService, type ConversationTaskDTO, type PlanDTO, type PresetDTO } from '@/api'
import { acceptAttachments, attachmentIssue, fileBytes, receiveFiles, stageFile, type DraftAttachment } from '@/composables/attachments'
import { useConfigStore } from '@/stores/config'
import { useConversationStore } from '@/stores/conversation'
import { useConversationTasksStore, type TaskResumeTarget } from '@/stores/conversationTasks'
import { useFullAccessStore } from '@/stores/fullAccess'
import { useWorkspaceStore } from '@/stores/workspace'
import { approvalModeDescription, approvalModeLabel } from '@/composables/approvalLabels'
import { useComposerActionMode } from '@/composables/useComposerActionMode'
import { useSettingsDialog } from '@/composables/useSettingsDialog'
import { planNeedsAnswers } from '@/composables/planReview'
import { useTaskContinuation } from '@/composables/useTaskContinuation'
import { taskCanContinue, taskPrimaryLabel, type TaskAction } from '@/composables/taskPresentation'
import Icon from './Icon.vue'
import ModelPicker from './ModelPicker.vue'
import AttachmentCard from './AttachmentCard.vue'
import ComposerMenu, { type ComposerMenuItem } from './ComposerMenu.vue'

const props = defineProps<{
  sending: boolean
  stopping: boolean
  canSend: boolean
  conversationId: string | null
  activeModelRef?: string
  activePresetId?: string
  approvalMode?: string
  goalRunning?: boolean
  goalPresent?: boolean
  showStatus?: boolean
  activePlan?: PlanDTO | null
  workspaceBound?: boolean
  showWorkspaceAction?: boolean
}>()
const emit = defineEmits<{
  (e: 'send', content: string, modelRef: string, presetId: string, reasoningEffort: string, approvalMode: string, attachmentIds?: string[]): void
  (e: 'compare', content: string, modelRefs: string[], presetId: string): void
  (e: 'plan', content: string, modelRef: string, presetId: string, approvalMode: string): void
  (e: 'goal', content: string, modelRef: string, presetId: string, approvalMode: string, requestId: string): void
  (e: 'refine', target: { planId: string; version: number }, content: string, modelRef: string, presetId: string, approvalMode: string): void
  (e: 'update-approval', approvalMode: string): void
  (e: 'update-model', conversationId: string | null, modelRef: string): void
  (e: 'task-action', action: TaskAction, task: ConversationTaskDTO): void
  (e: 'choose-workspace', source?: 'full-access'): void
  (e: 'cancel'): void
}>()

const configStore = useConfigStore()
const conversationStore = useConversationStore()
const taskStore = useConversationTasksStore()
const fullAccessStore = useFullAccessStore()
const workspaceStore = useWorkspaceStore()
const { open: openSettings } = useSettingsDialog()
const text = ref(workspaceStore.state.composerDraft)
const inputRef = ref<any>(null)
const fileInput = ref<HTMLInputElement>()
const picker = ref<InstanceType<typeof ModelPicker>>()
const files = computed(() => workspaceStore.state.attachments ?? [])
const fileError = ref('')
const { chip: actionModeChip, planAction, goalAction, requestId: actionRequestId, select: selectActionMode, clear: clearActionMode } = useComposerActionMode()
const fullAccessSelected = ref(false)
const fullAccessPreparing = ref(false)
const fullAccessWaiting = computed(() => fullAccessPreparing.value || conversationStore.fullAccessConfirming)
const fullAccessError = ref('')
const taskError = ref('')
const taskSubmitting = ref(false)
let fullAccessIntent = 0
let mounted = true
// 从 props 初始化：组件随空态/会话态切换会重挂载，watch 不会在挂载时补同步
const modelRef = ref(props.activeModelRef || configStore.defaultModelRef)
const reasoningEffort = ref('')

const presetId = computed(() => props.activePresetId || 'standard')
const presets = ref<PresetDTO[]>([])
const selectedPreset = computed(() => presets.value.find((preset) => preset.id === presetId.value))
const agentName = computed(() => {
  if (presetId.value === 'plan') return '只读分析（旧版）'
  if (presetId.value === 'auto') return '自动（旧版）'
  return selectedPreset.value?.name || (presetId.value === 'standard' ? '标准' : '运行模式')
})

const approvalMode = computed(() => props.approvalMode ?? '')
const inheritedApprovalMode = computed(() => {
  if (selectedPreset.value) return selectedPreset.value.permissionMode
  if (presetId.value === 'auto') return 'auto'
  if (presetId.value === 'plan' || presetId.value === 'minimal') return 'strict'
  if (['standard', 'creator', 'ptc'].includes(presetId.value)) return 'balanced'
  return ''
})
const effectiveApprovalMode = computed(() => approvalMode.value || inheritedApprovalMode.value)
const approvalLabel = computed(() =>
  fullAccessSelected.value ? '完全访问权限 · 待确认' : approvalModeLabel(effectiveApprovalMode.value),
)
const approvalTitle = computed(() => {
  if (fullAccessSelected.value) return '完全访问权限 · 待确认。发送时查看范围并确认，仅用于这条消息。'
  const description = approvalModeDescription(effectiveApprovalMode.value)
  return description ? `${approvalLabel.value}。${description}。` : approvalLabel.value
})

// 对比模式比较相同提示词下的文字回答，工具在后端禁用。
const compareMode = ref(false)
const compareModels = ref<string[]>([])
const refineTarget = computed<{ planId: string; version: number } | null>(() => {
  const plan = props.activePlan
  if (!plan || !['awaiting', 'needs_update', 'interrupted'].includes(plan.status)) return null
  return { planId: plan.id, version: plan.currentVersion }
})
const planLocked = computed(() => {
  const plan = props.activePlan
  return !!plan && ['draft', 'refining', 'confirmed'].includes(plan.status)
})
const planHint = computed(() => {
  if (planLocked.value) return '计划处理中，普通发送已暂停'
  if (!refineTarget.value) return ''
  return planNeedsAnswers(props.activePlan) ? '请回答计划中的问题，提交后重新审阅' : '补充计划 · 实施请从计划卡确认'
})
const ordinary = computed(() => !props.activePlan && !compareMode.value && !planAction.value && !goalAction.value)
const continuation = useTaskContinuation(() => props.conversationId, () => ordinary.value)
const { target: taskTarget, targetTask, stale: taskTargetStale } = continuation
const taskTargetSubmittable = computed(() => {
  const target = taskTarget.value
  if (!target || taskTargetStale.value) return false
  return target.kind === 'legacy' || (!!targetTask.value && taskCanContinue(targetTask.value))
})
const taskTargetPrimaryAction = computed<TaskAction | ''>(() => {
  const target = taskTarget.value
  if (!target || taskTargetSubmittable.value || taskTargetStale.value || !targetTask.value) return ''
  const action = targetTask.value.recovery.primaryAction
  return action === 'view_run' ? 'review' : action as TaskAction
})
const taskTargetPrimaryLabel = computed(() => {
  if (taskTargetStale.value) return '刷新任务'
  if (!targetTask.value) return '查看任务'
  switch (taskTargetPrimaryAction.value) {
    case 'view_plan': return '查看计划'
    case 'view_goal': return '查看目标'
    case 'open_settings': return '检查模型配置'
    case 'review': return '查看任务'
    case 'recheck': return '重新核对工作区'
    default: return taskPrimaryLabel(targetTask.value)
  }
})
const taskSubmitLabel = computed(() => taskTarget.value?.kind === 'legacy' ? '从此轮继续' : '继续执行')
const fullAccessEligible = computed(() =>
  fullAccessStore.available && !!props.conversationId && !props.activePlan &&
  !compareMode.value && !planAction.value && !goalAction.value && presetId.value !== 'plan',
)
const inputDisabled = computed(() => !props.canSend || planLocked.value)
const placeholder = computed(() => {
  if (planLocked.value) return '计划正在处理，请等待计划卡更新'
  if (refineTarget.value) {
    if (planNeedsAnswers(props.activePlan)) return '补充问题答案，Enter 生成新版本'
    const version = refineTarget.value.version
    return version > 0 ? `补充计划 v${version}，Enter 提交` : '补充计划，Enter 提交'
  }
  if (planAction.value) return '描述要交付的结果，Enter 生成只读计划'
  if (goalAction.value) return '描述要达成的目标，Enter 直接创建并执行'
  if (files.value.length) return '可直接发送附件，或补充你的问题…'
  return '输入消息，以 / 开头使用命令或技能'
})
watch([() => props.conversationId, () => workspaceStore.stateKey], () => {
  text.value = workspaceStore.state.composerDraft
  fileError.value = ''
  compareMode.value = false
  clearActionMode()
})
watch([() => props.conversationId, () => workspaceStore.stateKey, fullAccessEligible], clearFullAccessChoice, { flush: 'sync' })
watch(text, (value) => workspaceStore.setComposerDraft(value))
watch(() => workspaceStore.state.composerDraft, (draft) => {
  if (draft !== text.value) text.value = draft
})
watch(() => props.activePlan?.status, (status) => {
  if (planAction.value && (!status || ['done', 'cancelled'].includes(status))) clearActionMode()
})
watch(() => props.goalPresent, (present, previous) => {
  if (!present || previous || !goalAction.value) return
  clearActionMode()
  text.value = ''
  workspaceStore.setComposerDraft('')
})

const selectedModel = computed(() =>
  configStore.availableModels().find((m) => m.ref === modelRef.value),
)

const effectiveReasoningEffort = computed(() => {
  const override = reasoningEffort.value
  if (override && selectedModel.value?.reasoningEfforts?.includes(override)) return override
  return selectedModel.value?.reasoningEffort ?? ''
})

watch([text, modelRef, presetId, effectiveReasoningEffort, taskTarget], () => {
  fullAccessIntent += 1
  fullAccessError.value = ''
  taskError.value = ''
}, { flush: 'sync' })
onBeforeUnmount(() => { mounted = false })

watch([modelRef, () => props.conversationId], () => {
  reasoningEffort.value = ''
})
watch([() => props.conversationId, modelRef], ([conversationId, selected]) => {
  emit('update-model', conversationId, selected)
}, { immediate: true, flush: 'post' })

// 达到 4 路上限后禁用未选项，与后端 MaxCompareModels 对齐
const compareOptions = computed(() =>
  configStore.availableModels().map((m) => ({
    label: m.label,
    value: m.ref,
    disabled: compareModels.value.length >= 4 && !compareModels.value.includes(m.ref),
  })),
)

// 按钮与回车共用同一发送条件，不允许特殊模式静默丢弃已添加的材料。
const fileMode = computed(() => ordinary.value && !taskTarget.value && !fullAccessSelected.value)
const hasImages = computed(() => files.value.some(item => !!item.info?.width))
const fileIssue = computed(() => attachmentIssue(files.value, selectedModel.value?.imageSupport ?? 'unknown', fileMode.value))
const fileHint = computed(() => fileError.value || fileIssue.value)
const switchForImage = computed(() => fileMode.value && hasImages.value && selectedModel.value?.imageSupport !== 'supported')
const sendReady = computed(() => !fileHint.value && (compareMode.value ? compareModels.value.length > 0 : !!selectedModel.value))

function addFiles(list: File[]) {
  const id = props.conversationId
  if (!id || props.sending || inputDisabled.value) return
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
  if (item.info) {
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

// 开关对比模式：开启时以当前单选模型预选，关闭时清空多选
watch(compareMode, (on) => {
  compareModels.value = on && modelRef.value ? [modelRef.value] : []
})

// 斜杠命令：输入 "/" 时展示技能列表
const slashOpen = ref(false)
const slashQuery = ref('')
const slashSkills = ref<{ name: string; description: string }[]>([])

watch(text, (v) => {
  if (v.startsWith('/') && !v.includes(' ')) {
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

// 「+」快捷菜单：添加本轮材料、发起动作与打开工作区。
// 轨迹、产物属查看面板，不放此处——移入 ChatView 页头图标按钮
const goalDisabledReason = computed(() => {
  if (compareMode.value) return '退出对比模式后可设定目标'
  if (refineTarget.value || props.activePlan) return '请先完成或取消当前计划'
  if (presetId.value === 'plan') return '当前运行模式为只读分析，无法启动目标'
  if (props.goalPresent) return '请先完成或终止当前目标'
  if (!modelRef.value) return '请先选择模型'
  return ''
})

const plusItems = computed<ComposerMenuItem[]>(() => [
  { key: 'attach', icon: 'file-image', label: '添加图片或文件', desc: 'PNG、JPEG、WebP、TXT、Markdown · 最多 4 个',
    disabled: props.sending || inputDisabled.value || !fileMode.value || files.value.length >= 4 },
  {
    key: 'plan',
    icon: 'file-text',
    label: '计划',
    desc: props.activePlan
      ? '当前对话已有计划，请在计划卡继续'
      : presetId.value === 'plan'
        ? '请先切换到可写入的运行模式'
        : !props.workspaceBound
          ? '先为当前对话选择工作目录'
          : '下一条消息先出计划，确认后实施',
    active: planAction.value,
    disabled: !!props.activePlan || compareMode.value || presetId.value === 'plan',
  },
  {
    key: 'goal',
    icon: 'target',
    label: '目标',
    desc: goalDisabledReason.value || '输入目标描述，直接创建并持续推进',
    active: goalAction.value,
    disabled: !!goalDisabledReason.value,
  },
  { key: 'compare', icon: 'columns', label: '对比模式', desc: '多模型并行回答同一问题，工具不可用', active: compareMode.value, disabled: planAction.value || goalAction.value || !!refineTarget.value || !!props.activePlan },
  ...(props.showWorkspaceAction ? [{
    key: 'workspace',
    icon: 'columns',
    label: '工作区',
    desc: workspaceStore.open ? '折叠右侧工作区' : '打开右侧工作区',
    active: workspaceStore.open,
  }] : []),
])

const approvalItems = computed<ComposerMenuItem[]>(() => [
  {
    key: 'balanced',
    icon: 'key',
    label: approvalModeLabel('balanced'),
    desc: approvalModeDescription('balanced'),
    active: !fullAccessSelected.value && ['strict', 'balanced'].includes(effectiveApprovalMode.value),
  },
  {
    key: 'auto',
    icon: 'zap',
    label: approvalModeLabel('auto'),
    desc: approvalModeDescription('auto'),
    active: !fullAccessSelected.value && effectiveApprovalMode.value === 'auto',
  },
  ...(fullAccessEligible.value ? [{
    key: 'full-access',
    icon: 'key',
    label: '完全访问权限',
    desc: props.workspaceBound ? '仅授权下一条消息，发送时确认' : '先为当前对话选择工作目录',
    active: fullAccessSelected.value,
  }] : []),
])

function onPlusSelect(key: string) {
  if (key === 'attach') {
    fileInput.value?.click()
  } else if (key === 'plan') {
    if (props.activePlan || compareMode.value || presetId.value === 'plan') return
    if (!props.workspaceBound) {
      emit('choose-workspace')
      return
    }
    continuation.clearTarget()
    selectActionMode('plan')
    compareMode.value = false
    nextTick(() => inputRef.value?.focus())
  } else if (key === 'goal') {
    if (!props.conversationId || goalDisabledReason.value) return
    continuation.clearTarget()
    clearFullAccessChoice()
    selectActionMode('goal')
    compareMode.value = false
    nextTick(() => inputRef.value?.focus())
  } else if (key === 'compare') {
    if (!compareMode.value) continuation.clearTarget()
    compareMode.value = !compareMode.value
  } else if (key === 'workspace') {
    workspaceStore.toggle()
  }
}

function onApprovalSelect(key: string) {
  const cancelling = fullAccessSelected.value
  clearFullAccessChoice()
  if (key === 'full-access') {
    if (!fullAccessEligible.value || cancelling) return
    if (props.workspaceBound) fullAccessSelected.value = true
    else emit('choose-workspace', 'full-access')
    return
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

function handleTargetPrimaryAction(): void {
  const target = taskTarget.value
  if (!target) return
  if (taskTargetStale.value) {
    void continuation.reselectTarget()
    return
  }
  const task = targetTask.value
  const action = taskTargetPrimaryAction.value
  if (task && action) emit('task-action', action, task)
}

function continuationInput(target: TaskResumeTarget, content: string) {
  const input = {
    content, modelRef: modelRef.value, presetId: presetId.value, reasoningEffort: effectiveReasoningEffort.value,
    approvalMode: approvalMode.value,
  }
  const requestTarget = target.kind === 'task'
    ? { taskId: target.taskId, expectedRevision: target.revision }
    : { legacyRunId: target.runId }
  const requestId = taskStore.requestId(target.conversationId, JSON.stringify({ ...requestTarget, ...input, fullAccess: fullAccessSelected.value }))
  return { input: { ...input, requestId }, requestTarget }
}

function consumeTaskDraft(target: TaskResumeTarget, requestId: string, draftKey: string, draft: string): void {
  const cleared = workspaceStore.clearComposerDraft(draftKey, draft)
  if (mounted && workspaceStore.stateKey === draftKey && cleared && text.value === draft) text.value = ''
  if (taskStore.resumeTarget === target) taskStore.clearResume(target.conversationId)
  taskStore.finishRequest(target.conversationId, requestId)
  void taskStore.refresh(target.conversationId)
}

async function sendTask(target: TaskResumeTarget, content: string): Promise<void> {
  const draft = text.value
  const draftKey = workspaceStore.stateKey
  const { input } = continuationInput(target, content)
  taskSubmitting.value = true
  taskError.value = ''
  try {
    const result = await conversationStore.continueTask(target, input)
    if (!result) return
    consumeTaskDraft(target, input.requestId, draftKey, draft)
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
  taskStore.openOverview(reviewed)
}

async function sendWithFullAccess(content: string, target: TaskResumeTarget | null): Promise<void> {
  const conversationId = props.conversationId
  if (!conversationId || !fullAccessEligible.value || !props.workspaceBound) return
  const draft = text.value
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
      reasoningEffort: effectiveReasoningEffort.value,
      ...(continuationRequest ? { ...continuationRequest.requestTarget, requestId: continuationRequest.input.requestId } : {}),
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
    if (target && continuationRequest) {
      consumeTaskDraft(target, continuationRequest.input.requestId, draftKey, draft)
    } else {
      const cleared = workspaceStore.clearComposerDraft(draftKey, draft)
      if (isSource() && cleared && text.value === draft) text.value = ''
    }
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

function onSend() {
  const target = taskTarget.value
  if (target && !taskTargetSubmittable.value) {
    handleTargetPrimaryAction()
    return
  }
  const content = text.value.trim() || (target ? '继续' : '')
  if ((!content && !files.value.length) || !sendReady.value || planLocked.value || props.sending || fullAccessWaiting.value || taskSubmitting.value) return
  if (files.value.length) {
    emit('send', content, modelRef.value, presetId.value, effectiveReasoningEffort.value, approvalMode.value, files.value.map(item => item.info!.id))
    return
  }
  if (fullAccessSelected.value) {
    void sendWithFullAccess(content, target)
    return
  }
  if (target) {
    void sendTask(target, content)
    return
  }
  if (goalAction.value) {
    if (!props.conversationId || goalDisabledReason.value || !actionRequestId.value) return
    text.value = ''
    workspaceStore.setComposerDraft('')
    emit('goal', content, modelRef.value, presetId.value, approvalMode.value, actionRequestId.value)
    clearActionMode()
    slashOpen.value = false
    return
  }
  // 首次发送会立即切换到常规输入区，先清除共享草稿以免重挂载时读回已发送的内容。
  text.value = ''
  workspaceStore.setComposerDraft('')
  if (planAction.value) {
    emit('plan', content, modelRef.value, presetId.value, approvalMode.value)
  } else if (refineTarget.value) {
    emit('refine', refineTarget.value, content, modelRef.value, presetId.value, approvalMode.value)
  } else if (compareMode.value) {
    // 去重后交给 store 走 CompareModels（后端同样拒绝重复引用）
    emit('compare', content, [...new Set(compareModels.value)], presetId.value)
  } else {
    emit('send', content, modelRef.value, presetId.value, effectiveReasoningEffort.value, approvalMode.value)
  }
  clearActionMode()
  slashOpen.value = false
}

defineExpose({ focus: () => inputRef.value?.focus() })

function onCancel() {
  emit('cancel')
}

watch(presetId, async (_, _previous, onCleanup) => {
  let current = true
  onCleanup(() => { current = false })
  try {
    const list = await ConfigService.ListPresets()
    if (current) presets.value = list
  } catch {
    // 保留当前运行模式，设置页仍可复核。
  }
}, { immediate: true })
</script>

<style scoped>
.composer {
  position: relative;
  z-index: 3;
  padding: var(--w-space-3) var(--w-space-6) var(--w-space-4);
}
/* 空态悬浮：去掉停靠感，卡片直接浮在背景上（投影替代分隔线） */
.composer.is-center { padding: 0; }
.composer-status {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--w-space-1) var(--w-space-2);
  width: 100%;
  max-width: var(--w-chat-max-width);
  margin: 0 auto var(--w-space-2);
  pointer-events: auto;
}
.plan-hint {
  display: inline-flex;
  align-items: center;
  gap: var(--w-space-2);
  margin-inline-start: auto;
  max-width: 100%;
  padding: var(--w-space-1) var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-xs);
  overflow-wrap: anywhere;
}
.plan-hint .w-icon { flex-shrink: 0; color: var(--w-color-warning); }
.file-hint { flex-wrap: wrap; }
.file-hint button { border: 0; background: transparent; padding: 0; font: inherit; cursor: pointer; color: var(--w-color-primary); }
.draft-files { display: flex; flex-wrap: wrap; gap: var(--w-space-2); margin-bottom: var(--w-space-2); max-height: 152px; overflow: auto; }
.pending-file { display: flex; gap: var(--w-space-2); align-items: center; background: var(--w-color-surface-2); border: 0; border-radius: var(--w-radius-sm); color: var(--w-color-text); padding: var(--w-space-2); max-width: 100%; cursor: pointer; }
.pending-file span { max-width: 140px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pending-file small { color: var(--w-color-warning); }
.composer-card {
  max-width: var(--w-chat-max-width);
  margin: 0 auto;
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-lg);
  padding: var(--w-space-3) var(--w-space-3) var(--w-space-2);
  box-shadow: var(--w-shadow-pop);
  transition: border-color 0.15s ease, box-shadow 0.15s ease;
}
.composer.is-center .composer-card {
  box-shadow: var(--w-shadow-pop);
  padding: var(--w-space-3) var(--w-space-3) var(--w-space-2);
}
.composer-card:focus-within {
  border-color: var(--w-color-primary);
  box-shadow: 0 0 0 3px var(--w-color-primary-soft);
}
.composer.is-center .composer-card:focus-within {
  box-shadow: 0 0 0 3px var(--w-color-primary-soft), var(--w-shadow-pop);
}
.composer.is-disabled .composer-card { opacity: 0.7; }

.composer-card :deep(.n-input),
.composer-card :deep(.n-input .n-input-wrapper),
.composer-card :deep(.n-input textarea) {
  background-color: var(--w-color-surface) !important;
}
.composer-card :deep(.n-input .n-input-wrapper) { padding: 0; }
.composer-card :deep(.n-input textarea) { caret-color: var(--w-color-primary); }
.composer-input { font-size: var(--w-font-size-lg); }
.composer-action-chip {
  display: flex;
  align-items: center;
  gap: var(--w-space-1);
  width: max-content;
  max-width: 100%;
  flex-shrink: 0;
  padding: var(--w-space-1) var(--w-space-1) var(--w-space-1) var(--w-space-2);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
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
  color: var(--w-color-text-3);
  cursor: pointer;
}
.action-mode-clear:hover { background: var(--w-color-border); color: var(--w-color-text); }
.action-mode-clear:focus-visible { outline: 1px solid var(--w-color-primary); }
.composer-task {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--w-space-1);
  margin-top: var(--w-space-1);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.task-target-name { min-width: 0; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.task-send-btn, .task-state-btn {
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
  margin-top: var(--w-space-1);
}
.composer-options,
.composer-mode-controls { display: flex; align-items: center; min-width: 0; gap: var(--w-space-1); }
.composer-options { flex-wrap: wrap; }
.composer-mode-controls { max-width: 100%; flex-wrap: wrap; }
.composer-mode-controls .composer-mode-control { min-width: 0; flex-shrink: 1; }
.composer-mode-control :deep(.approval-chip) { min-width: 0; max-width: 100%; font-weight: var(--w-font-weight-medium); color: var(--w-color-text-2); }
.composer-mode-control :deep(.full-access-chip), .full-access-error { color: var(--w-color-danger); }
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
.compare-count { color: var(--w-color-primary); font-family: var(--w-font-mono); font-weight: var(--w-font-weight-semibold); }
.composer-hint {
  grid-column: 1 / -1;
  overflow-wrap: anywhere;
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
}
.hint-icon { color: var(--w-color-warning); font-size: var(--w-font-size-sm); vertical-align: -2px; margin-inline-end: var(--w-space-1); }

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
