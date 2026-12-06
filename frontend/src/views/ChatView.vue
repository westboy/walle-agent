/* ChatView：对话与工作区共享页头，保留会话内的输入与执行状态。 */
<template>
  <section ref="chatViewEl" class="chat-view" :class="{ 'is-narrow': narrow }" :style="workspaceStyle">
    <ChatHeader
      v-if="activeId"
      ref="chatHeaderEl"
      :project-name="activeProjectName"
      :conversation-title="activeTitle"
      :directory-label="directoryLabel"
      :directory-tooltip="directoryTooltip"
      :status-label="headerStatus?.label"
      :status-type="headerStatus?.type"
      :latest-run-id="liveRunId || latestAssistantRunId"
      :workspace-open="workspaceOpen"
      :workspace-visible="showWorkspace"
      :narrow="narrow"
      @toggle-workspace="toggleWorkspace"
    >
      <template #todos>
        <RunTodosButton :conversation-id="activeId" :run-id="todosRunId" :running="!!liveRunId" />
      </template>
    </ChatHeader>

    <div class="chat-main" :class="{ 'is-narrow': narrow }">
      <div v-show="showChat" class="chat-column">
      <GoalPanel :conversation-id="activeId" />
      <main ref="chatBodyEl" class="chat-body" :class="{ 'is-empty': isEmpty, 'has-messages': !isEmpty }" @click="onChatReferenceClick">
      <!-- 空态：问候 + 输入卡整体居中 -->
      <template v-if="isEmpty">
        <div class="hero">
          <WalleLogo class="hero-mark" interactive />
          <h2 class="hero-title">你好，我是 walle</h2>
          <p class="hero-sub">本地优先的个人智能体。输入消息开始对话，输入 / 触发技能，Enter 发送。</p>
        </div>
        <PlanCard
          v-if="currentPlan"
          :plan="currentPlan"
          :busy="planActing"
          @refine="focusComposer"
          @confirm="onConfirmPlan"
          @cancel="onCancelPlan"
          @cancel-run="onCancelImplementation"
          @view-run="onViewRun"
        />
        <Composer
          v-if="hasProvider"
          ref="centerComposerEl"
          class="is-center"
          :sending="sending"
          :stopping="stopping"
          :can-send="!!activeId"
          :conversation-id="activeId"
          :active-model-ref="activeModelRef"
          :active-preset-id="activePresetId"
          :goal-running="hasRunningGoal"
          :goal-present="hasActiveGoal"
          :active-plan="activePlan"
          :workspace-bound="workspaceBound"
          @send="onSend"
          @compare="onCompareSend"
          @plan="onPlan"
          @refine="onRefine"
          @choose-workspace="onChooseWorkspace"
          @cancel="onCancel"
        />
        <div v-else class="no-provider-card">
          还没有配置模型 Provider —— <a class="no-provider-link" @click="openSettings('provider')">去设置</a>
        </div>
      </template>

      <!-- 会话态：消息流铺满整个 chat-body，输入卡浮动覆盖在底部 -->
      <template v-else>
        <MessageList :messages="currentMessages" :sending="sending" :conversation-id="activeId">
          <!-- 多模型对比结果随消息流滚动，不挤占滚动区高度（M5 D6） -->
          <template #footer>
            <PlanCard
              v-if="currentPlan"
              :plan="currentPlan"
              :busy="planActing"
              @refine="focusComposer"
              @confirm="onConfirmPlan"
              @cancel="onCancelPlan"
              @cancel-run="onCancelImplementation"
              @view-run="onViewRun"
            />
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
                  <div class="col-body markdown-body" v-html="renderMarkdown(slot.answer)"></div>
                  <p v-if="slot.status === 'error'" class="col-error">{{ slot.error || '该模型调用失败' }}</p>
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

        <Composer
          v-if="hasProvider"
          ref="dockedComposerEl"
          class="docked"
          :sending="sending"
          :stopping="stopping"
          :can-send="!!activeId"
          :conversation-id="activeId"
          :active-model-ref="activeModelRef"
          :active-preset-id="activePresetId"
          :goal-running="hasRunningGoal"
          :goal-present="hasActiveGoal"
          :active-plan="activePlan"
          :workspace-bound="workspaceBound"
          @send="onSend"
          @compare="onCompareSend"
          @plan="onPlan"
          @refine="onRefine"
          @choose-workspace="onChooseWorkspace"
          @cancel="onCancel"
        />
        <div v-else class="no-provider-card">
          还没有配置模型 Provider —— <a class="no-provider-link" @click="openSettings('provider')">去设置</a>
        </div>
      </template>

      <p v-if="displayError" class="error-banner">{{ displayError }}</p>
      </main>
      </div>
      <div
        v-if="showWorkspace && !narrow"
        class="workspace-resizer"
        role="separator"
        aria-label="调整工作区宽度"
        aria-orientation="vertical"
        :aria-valuenow="workspaceWidth"
        tabindex="0"
        @pointerdown="startResize"
        @keydown.left.prevent="resizeByKeyboard(8)"
        @keydown.right.prevent="resizeByKeyboard(-8)"
      ></div>
      <WorkspacePanel v-show="showWorkspace" class="workspace-pane" />
    </div>
    <nav v-if="narrow && workspaceOpen" class="mobile-pane-switch" aria-label="窄窗区域切换">
      <n-button size="tiny" :type="mobilePane === 'chat' ? 'primary' : 'tertiary'" @click="workspaceStore.setMobilePane('chat')">对话</n-button>
      <n-button size="tiny" :type="mobilePane === 'workspace' ? 'primary' : 'tertiary'" @click="workspaceStore.setMobilePane('workspace')">工作区</n-button>
    </nav>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import MessageList from '@/components/MessageList.vue'
import Composer from '@/components/Composer.vue'
import GoalPanel from '@/components/GoalPanel.vue'
import PlanCard from '@/components/PlanCard.vue'
import WorkspacePanel from '@/components/WorkspacePanel.vue'
import ChatHeader from '@/components/ChatHeader.vue'
import RunTodosButton from '@/components/RunTodosButton.vue'
import WalleLogo from '@/components/WalleLogo.vue'
import { renderMarkdown } from '@/composables/useMarkdown'
import { useSettingsDialog } from '@/composables/useSettingsDialog'
import { useConversationStore, type CompareSlotState } from '@/stores/conversation'
import { useConfigStore } from '@/stores/config'
import { useGoalStore } from '@/stores/goal'
import { usePlanStore } from '@/stores/plan'
import { useProjectStore } from '@/stores/project'
import { useWorkspaceStore } from '@/stores/workspace'
import { useFileStore } from '@/stores/file'
import { useFilePreview } from '@/composables/useFilePreview'
import { useMessageJump } from '@/composables/useMessageJump'

const convStore = useConversationStore()
const configStore = useConfigStore()
const goalStore = useGoalStore()
const planStore = usePlanStore()
const projectStore = useProjectStore()
const workspaceStore = useWorkspaceStore()
const { open: openSettings } = useSettingsDialog()

const fileStore = useFileStore()
const { requestedPath: requestedFilePath, consume: consumeFilePreview } = useFilePreview()
const { requestedMessageId, consume: consumeMessageJump } = useMessageJump()
const message = useMessage()
const adopting = ref(false)
const planActing = ref(false)
const comparePanelEl = ref<HTMLElement>()
const chatViewEl = ref<HTMLElement>()
const chatBodyEl = ref<HTMLElement>()
const chatHeaderEl = ref<{ focusWorkspaceToggle: () => void }>()
const centerComposerEl = ref<any>(null)
const dockedComposerEl = ref<any>(null)
const narrow = ref(false)
let composerObserver: ResizeObserver | undefined
let viewResizeObserver: ResizeObserver | undefined
let resizing = false

// 输入卡浮动覆盖在消息区上：把实时高度写给 CSS，用于消息底部留白与遮罩位置
function syncComposerHeight() {
  const body = chatBodyEl.value
  const el = dockedComposerEl.value?.$el as HTMLElement | undefined
  if (!body || !el) return
  body.style.setProperty('--composer-height', `${el.offsetHeight}px`)
}

const activeId = computed(() => convStore.activeId)
const activeConversation = computed(() => convStore.conversations.find((entry) => entry.id === activeId.value))
const activeTitle = computed(() => activeConversation.value?.title || '新会话')
const currentMessages = computed(() =>
  activeId.value ? convStore.messages[activeId.value] ?? [] : [],
)
const sending = computed(() => convStore.sending)
const stopping = computed(() => convStore.stopping)
const displayError = computed(() => convStore.error || planStore.error)
const currentPlan = computed(() => planStore.latestPlan)
const activePlan = computed(() => planStore.activePlan)
const workspaceBound = computed(() => activeConversation.value?.workspaceMode !== 'unbound')
const directoryPath = computed(() =>
  activeConversation.value?.effectiveWorkspace || activeConversation.value?.workspacePath || '',
)
const directoryName = computed(() => directoryPath.value.split(/[\\/]/).filter(Boolean).pop() || directoryPath.value)
const activeProjectName = computed(() => {
  const projectId = activeConversation.value?.projectId
  if (!projectId) return '未分组'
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
const workspaceWidth = computed(() => workspaceStore.width)
const mobilePane = computed(() => workspaceStore.mobilePane)
const showChat = computed(() => !narrow.value || mobilePane.value === 'chat')
const showWorkspace = computed(() => workspaceOpen.value && (!narrow.value || mobilePane.value === 'workspace'))
const workspaceStyle = computed(() => ({ '--workspace-width': `${workspaceWidth.value}px` }))
const compareSlots = computed(() => convStore.compareSlots)
const comparing = computed(() => convStore.comparing)
const hasProvider = computed(() => configStore.hasProvider())
const hasActiveGoal = computed(() => !!goalStore.activeGoal())
const hasRunningGoal = computed(() => goalStore.activeGoal()?.status === 'active')
const activeImplementation = computed(() => {
  const plan = activePlan.value
  return plan?.runs.findLast((run) =>
    run.source === 'plan_implementation' &&
    run.planVersion === plan.currentVersion &&
    ['pending', 'running'].includes(run.status),
  )
})
const liveRunId = computed(() =>
  activeImplementation.value?.id ||
  convStore.foregroundRunId ||
  currentMessages.value.findLast((item) => item.role === 'assistant' && item.status === 'streaming' && item.runId)?.runId ||
  null,
)
const latestAssistantRunId = computed(() =>
  currentMessages.value.findLast((item) => item.role === 'assistant' && item.runId)?.runId || null,
)
const headerStatus = computed(() => {
  if (stopping.value) return { label: '正在停止', type: 'info' } as const
  if (activeImplementation.value?.status === 'pending') return { label: '待启动', type: 'info' } as const
  if (activeImplementation.value?.status === 'running') return { label: '实施中', type: 'info' } as const
  if (comparing.value) return { label: '对比中', type: 'info' } as const
  if (activePlan.value?.status === 'draft') return { label: '计划生成中', type: 'info' } as const
  if (activePlan.value?.status === 'refining') return { label: '计划细化中', type: 'info' } as const
  if (hasRunningGoal.value) return { label: '目标执行中', type: 'info' } as const
  if (sending.value || liveRunId.value) return { label: '生成中', type: 'info' } as const
  if (activePlan.value?.status === 'awaiting') return { label: '待确认', type: 'warning' } as const
  if (activePlan.value?.status === 'needs_update') return { label: '计划需更新', type: 'warning' } as const
  if (activeConversation.value?.workspaceError) return { label: '目录不可用', type: 'error' } as const
  return undefined
})
const todosRunId = computed(() => {
  if (liveRunId.value) return liveRunId.value
  if (sending.value || planActing.value || hasRunningGoal.value || ['draft', 'refining', 'confirmed'].includes(activePlan.value?.status ?? '')) {
    return null
  }
  const tab = workspaceStore.activeTab
  if (workspaceOpen.value && tab?.kind === 'run') return tab.runId
  return latestAssistantRunId.value
})
// 空会话（含生成前的瞬态）：问候 + 输入卡整体居中
const isEmpty = computed(() => currentMessages.value.length === 0 && !sending.value)
// 主会话绑定模型：切换会话 / 接力后同步给 Composer 的模型选择
const activeModelRef = computed(
  () => convStore.conversations.find((c) => c.id === convStore.activeId)?.modelRef ?? '',
)
// 主会话绑定预设（运行模式）：切换会话时同步给 Composer 的模式选择
const activePresetId = computed(
  () => convStore.conversations.find((c) => c.id === convStore.activeId)?.presetId ?? '',
)

watch(activeId, (id) => {
  void planStore.selectConversation(id).catch((cause: unknown) => {
    if (id === activeId.value) planStore.error = cause instanceof Error ? cause.message : String(cause)
  })
}, { immediate: true })

watch(
  [activeId, () => activeConversation.value?.effectiveWorkspace, () => activeConversation.value?.workspacePath],
  ([id]) => {
    const root = activeConversation.value?.effectiveWorkspace || activeConversation.value?.workspacePath || 'unbound'
    workspaceStore.syncConversation(id, root)
  },
  { immediate: true },
)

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
  workspaceStore.openFile(path)
  await fileStore.revealFile(path)
  consumeFilePreview()
}, { immediate: true })

watch(isEmpty, async () => {
  await nextTick()
  composerObserver?.disconnect()
  const el = dockedComposerEl.value?.$el as HTMLElement | undefined
  if (!el) return
  composerObserver = new ResizeObserver(syncComposerHeight)
  composerObserver.observe(el)
  syncComposerHeight()
}, { immediate: true })

onBeforeUnmount(() => {
  composerObserver?.disconnect()
  viewResizeObserver?.disconnect()
  stopResize()
})

function updateNarrow(): void {
  narrow.value = (chatViewEl.value?.clientWidth ?? 0) < 1000
}

function toggleWorkspace(): void {
  workspaceStore.toggle()
  if (!workspaceOpen.value) void nextTick(() => chatHeaderEl.value?.focusWorkspaceToggle())
}

function startResize(event: PointerEvent): void {
  if (narrow.value) return
  resizing = true
  document.body.style.cursor = 'col-resize'
  document.body.style.userSelect = 'none'
  window.addEventListener('pointermove', onResize)
  window.addEventListener('pointerup', stopResize)
  event.preventDefault()
}

function onResize(event: PointerEvent): void {
  if (!resizing || !chatViewEl.value) return
  const right = chatViewEl.value.getBoundingClientRect().right
  workspaceStore.setWidth(right - event.clientX)
}

function stopResize(): void {
  if (!resizing) return
  resizing = false
  document.body.style.cursor = ''
  document.body.style.userSelect = ''
  window.removeEventListener('pointermove', onResize)
  window.removeEventListener('pointerup', stopResize)
}

function resizeByKeyboard(delta: number): void {
  workspaceStore.setWidth(workspaceWidth.value + delta)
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

async function onSend(content: string, modelRef: string, presetId: string, reasoningEffort: string) {
  await convStore.send(content, modelRef, presetId, reasoningEffort)
}

async function onCompareSend(content: string, modelRefs: string[], presetId: string) {
  await convStore.sendCompare(content, modelRefs, presetId)
}

async function onPlan(content: string, modelRef: string, presetId: string) {
  const conversationId = activeId.value
  if (!conversationId || planActing.value) return
  planActing.value = true
  try {
    await planStore.generate(conversationId, content, modelRef, presetId)
    await convStore.reloadMessages(conversationId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '生成计划失败')
  } finally {
    planActing.value = false
  }
}

async function onRefine(target: { planId: string; version: number }, content: string, modelRef: string, presetId: string) {
  if (planActing.value) return
  planActing.value = true
  try {
    await planStore.refine(target.planId, target.version, content, modelRef, presetId)
    await convStore.reloadMessages()
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '细化计划失败')
  } finally {
    planActing.value = false
  }
}

async function onConfirmPlan(planId: string, version: number) {
  if (planActing.value) return
  planActing.value = true
  try {
    await planStore.confirm(planId, version)
    await convStore.reloadMessages()
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '确认计划失败')
  } finally {
    planActing.value = false
  }
}

async function onCancelPlan(planId: string, version: number) {
  if (planActing.value) return
  planActing.value = true
  try {
    await planStore.cancel(planId, version)
    await convStore.reloadMessages()
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '取消计划失败')
  } finally {
    planActing.value = false
  }
}

function onViewRun(runId: string): void {
  workspaceStore.openRun(runId)
}

async function onCancelImplementation(runId: string) {
  if (planActing.value) return
  planActing.value = true
  try {
    await planStore.cancelRun(runId)
    await convStore.reloadMessages()
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '取消实施失败')
  } finally {
    planActing.value = false
  }
}

async function onChooseWorkspace() {
  const conversationId = activeId.value
  if (!conversationId) return
  try {
    const updated = await projectStore.chooseAndBind(conversationId)
    if (!updated) return
    const target = convStore.conversations.find((entry) => entry.id === conversationId)
    if (target) Object.assign(target, updated)
    message.success('工作目录已绑定，可以再次选择「计划」')
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '选择工作目录失败')
  }
}

async function focusComposer() {
  await nextTick()
  const composer = dockedComposerEl.value ?? centerComposerEl.value
  composer?.focus?.()
}

function onChatReferenceClick(event: MouseEvent): void {
  const target = event.target
  if (!(target instanceof Element)) return
  const code = target.closest('code')
  const raw = code?.textContent?.trim() ?? ''
  if (!raw || raw.length > 240 || raw.includes('\n') || /^https?:/i.test(raw)) return
  const path = raw.replace(/\\/g, '/').replace(/^\.\//, '')
  if (!path || path.startsWith('/') || path.split('/').includes('..')) return
  if (!path.includes('/') && !/\.[A-Za-z0-9]{1,8}$/.test(path)) return
  workspaceStore.openFile(path)
  void fileStore.revealFile(path).catch((cause: unknown) => {
    message.error(cause instanceof Error ? cause.message : '打开文件失败')
  })
}

// 接力：选中回答落入主会话，并切换主会话模型
async function onAdopt(slot: CompareSlotState) {
  adopting.value = true
  try {
    if (await convStore.adoptCompare(slot)) message.success('已接力为主会话回答')
  } finally {
    adopting.value = false
  }
}

async function onCancel() {
  if (convStore.comparing) {
    await convStore.cancelCompare()
    return
  }
  await convStore.cancelActiveRun()
}

onMounted(async () => {
  viewResizeObserver = new ResizeObserver(updateNarrow)
  if (chatViewEl.value) viewResizeObserver.observe(chatViewEl.value)
  updateNarrow()
  await configStore.load()
  await convStore.loadConversations()
})
</script>

<style scoped>
.chat-view { display: flex; flex-direction: column; height: 100%; min-width: 0; background: var(--w-chat-bg); }
.chat-main { flex: 1; min-height: 0; min-width: 0; display: flex; overflow: hidden; }
.chat-column { flex: 1; min-width: 0; min-height: 0; display: flex; flex-direction: column; }
.workspace-pane { width: var(--workspace-width, 460px); flex-shrink: 0; min-width: 0; min-height: 0; border-left: 1px solid var(--w-color-border); }
.workspace-resizer { width: 6px; flex-shrink: 0; cursor: col-resize; background: transparent; transition: background 0.15s ease; }
.workspace-resizer:hover, .workspace-resizer:focus-visible { background: var(--w-color-primary-soft); outline: none; }
.chat-main.is-narrow .workspace-pane { width: 100%; border-left: 0; }
.mobile-pane-switch { display: flex; justify-content: center; gap: var(--w-space-1); padding: var(--w-space-1); border-top: 1px solid var(--w-color-border); background: var(--w-color-surface); }
.chat-body { position: relative; flex: 1; min-height: 0; display: flex; flex-direction: column; }
/* 会话态：消息区铺满整个 chat-body，输入卡浮动覆盖，滚动条可一直到窗口底部 */
.chat-body.has-messages .message-list-wrap { position: absolute; inset: 0; }
.chat-body.has-messages .composer.docked {
  position: absolute; left: 0; right: 0; bottom: 0;
  pointer-events: none;
}
.chat-body.has-messages .composer.docked :deep(.composer-card) { pointer-events: auto; }
.chat-body.has-messages .no-provider-card {
  position: absolute; left: 50%; bottom: var(--w-space-4);
  transform: translateX(-50%); z-index: 4;
}
/* 空态：问候 + 输入卡整体垂直居中 */
.chat-body.is-empty { justify-content: center; padding: var(--w-space-6); gap: var(--w-space-6); }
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
.no-provider-card {
  max-width: var(--w-chat-max-width); width: 100%; margin: 0 auto;
  padding: var(--w-space-4); text-align: center;
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-lg);
  color: var(--w-color-text-2); font-size: var(--w-font-size-sm);
}
.no-provider-link { color: var(--w-color-primary); cursor: pointer; text-decoration: underline; }
.error-banner {
  position: absolute; top: var(--w-space-2); left: 50%;
  transform: translateX(-50%); z-index: 6;
  margin: 0;
  max-width: var(--w-chat-max-width); width: calc(100% - 2 * var(--w-space-6));
  padding: var(--w-space-2) var(--w-space-3);
  background: var(--w-color-danger); color: #fff;
  font-size: var(--w-font-size-sm);
  border-radius: var(--w-radius-sm);
}

/* 对比结果分列（M5 D6） */
.compare-panel {
  max-width: var(--w-chat-max-width); margin: 0 auto var(--w-space-4);
  padding: 0 var(--w-space-6); width: 100%;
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
  display: flex; gap: var(--w-space-3); margin-bottom: var(--w-space-2);
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm); font-family: var(--w-font-mono);
}
.col-body {
  flex: 1; max-height: 420px; overflow-y: auto;
  font-size: var(--w-font-size); line-height: var(--w-line-height);
  word-break: break-word;
}
.col-error {
  margin-top: var(--w-space-2); padding: var(--w-space-2) var(--w-space-3);
  background: var(--w-color-surface-2); border-radius: var(--w-radius-sm);
  color: var(--w-color-danger); font-size: var(--w-font-size-sm);
}
.col-footer { margin-top: var(--w-space-2); display: flex; justify-content: flex-end; }
</style>
