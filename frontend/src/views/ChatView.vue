/* ChatView：对话主页面。消息流 + Goal 进度位（M3）+ 多模型对比结果分列（M5 D6）
 * + 输入区 + 审批弹层 + 错误横幅。
 * 布局：空会话时问候语与输入卡整体垂直居中（悬浮态，对齐成熟桌面 Agent）；
 * 有消息时输入卡停靠底部（停靠态）。
 * 入口分工：「+」菜单只放发起动作（目标/对比），运行模式芯片按预设/权限选择；
 * 轨迹/产物/文件属查看面板，放页头图标按钮，不与输入快捷动作混排。 */
<template>
  <section class="chat-view">
    <PageHeader v-if="!isEmpty" :title="activeTitle">
      <template #actions>
        <n-tag v-if="sending" size="small" :bordered="false" type="info">生成中</n-tag>
        <div class="header-actions">
          <n-button
            quaternary
            size="small"
            class="header-btn"
            title="轨迹：查看执行步骤与工具调用"
            :disabled="!currentRunId"
            @click="trajOpen = true"
          >
            <template #icon><Icon name="activity" /></template>
          </n-button>
          <n-button
            quaternary
            size="small"
            class="header-btn"
            title="文件"
            aria-label="文件"
            @click="filesOpen = !filesOpen"
          >
            <template #icon><Icon name="folder" /></template>
          </n-button>
          <n-button
            quaternary
            size="small"
            class="header-btn"
            title="产物：浏览会话产出的文件"
            @click="artifactsOpen = true"
          >
            <template #icon><Icon name="layers" /></template>
          </n-button>
        </div>
      </template>
    </PageHeader>

    <GoalPanel :conversation-id="activeId" />

    <main ref="chatBodyEl" class="chat-body" :class="{ 'is-empty': isEmpty, 'has-messages': !isEmpty }">
      <!-- 空态：问候 + 输入卡整体居中 -->
      <template v-if="isEmpty">
        <div class="hero">
          <div class="hero-mark">W</div>
          <h2 class="hero-title">你好，我是 walle</h2>
          <p class="hero-sub">本地优先的个人智能体。输入消息开始对话，输入 / 触发技能，Enter 发送。</p>
        </div>
        <Composer
          v-if="hasProvider"
          class="is-center"
          :sending="sending"
          :stopping="stopping"
          :can-send="!!activeId"
          :conversation-id="activeId"
          :active-model-ref="activeModelRef"
          :active-preset-id="activePresetId"
          :goal-running="hasRunningGoal"
          :goal-present="hasActiveGoal"
          @send="onSend"
          @compare="onCompareSend"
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
          @send="onSend"
          @compare="onCompareSend"
          @cancel="onCancel"
        />
        <div v-else class="no-provider-card">
          还没有配置模型 Provider —— <a class="no-provider-link" @click="openSettings('provider')">去设置</a>
        </div>
      </template>

      <p v-if="error" class="error-banner">{{ error }}</p>
    </main>

    <TrajectoryDrawer v-model="trajOpen" :run-id="currentRunId" />
    <FileTreePanel v-model:show="filesOpen" />
    <ArtifactsPanel v-model="artifactsOpen" :conversation-id="activeId" />
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import MessageList from '@/components/MessageList.vue'
import Composer from '@/components/Composer.vue'
import GoalPanel from '@/components/GoalPanel.vue'
import TrajectoryDrawer from '@/components/TrajectoryDrawer.vue'
import FileTreePanel from '@/components/FileTreePanel.vue'
import ArtifactsPanel from '@/components/ArtifactsPanel.vue'
import PageHeader from '@/components/PageHeader.vue'
import { renderMarkdown } from '@/composables/useMarkdown'
import { useSettingsDialog } from '@/composables/useSettingsDialog'
import { useConversationStore, type CompareSlotState } from '@/stores/conversation'
import { useConfigStore } from '@/stores/config'
import { useGoalStore } from '@/stores/goal'
import { useFileStore } from '@/stores/file'
import { useFilePreview } from '@/composables/useFilePreview'
import { useMessageJump } from '@/composables/useMessageJump'
import Icon from '@/components/Icon.vue'

const convStore = useConversationStore()
const configStore = useConfigStore()
const goalStore = useGoalStore()
const { open: openSettings } = useSettingsDialog()
const trajOpen = ref(false)
const filesOpen = ref(false)
const artifactsOpen = ref(false)

const fileStore = useFileStore()
const { requestedPath: requestedFilePath, consume: consumeFilePreview } = useFilePreview()
const { requestedMessageId, consume: consumeMessageJump } = useMessageJump()
const message = useMessage()
const adopting = ref(false)
const comparePanelEl = ref<HTMLElement>()
const chatBodyEl = ref<HTMLElement>()
const dockedComposerEl = ref<any>(null)
let composerObserver: ResizeObserver | undefined

// 输入卡浮动覆盖在消息区上：把实时高度写给 CSS，用于消息底部留白与遮罩位置
function syncComposerHeight() {
  const body = chatBodyEl.value
  const el = dockedComposerEl.value?.$el as HTMLElement | undefined
  if (!body || !el) return
  body.style.setProperty('--composer-height', `${el.offsetHeight}px`)
}

// 任务通知 toast（后台/定时任务完成时）
watch(
  () => convStore.notifications.length,
  () => {
    const list = [...convStore.notifications]
    for (const n of list) {
      message.info(`${n.title}：${n.body}`, { duration: 5000 })
      const idx = convStore.notifications.findIndex((x) => x.id === n.id)
      if (idx >= 0) convStore.notifications.splice(idx, 1)
    }
  },
)

const activeTitle = computed(
  () => convStore.conversations.find((c) => c.id === convStore.activeId)?.title ?? '新会话',
)
const activeId = computed(() => convStore.activeId)
const currentMessages = computed(() =>
  convStore.activeId ? convStore.messages[convStore.activeId] ?? [] : [],
)
const sending = computed(() => convStore.sending)
const stopping = computed(() => convStore.stopping)
const error = computed(() => convStore.error)
const compareSlots = computed(() => convStore.compareSlots)
const comparing = computed(() => convStore.comparing)
const hasProvider = computed(() => configStore.hasProvider())
const hasActiveGoal = computed(() => !!goalStore.activeGoal())
const hasRunningGoal = computed(() => goalStore.activeGoal()?.status === 'active')
// 空会话（含生成前的瞬态）：问候 + 输入卡整体居中
const isEmpty = computed(() => currentMessages.value.length === 0 && !sending.value)
const currentRunId = computed(
  () => currentMessages.value.findLast((m) => m.runId)?.runId ?? '',
)
// 主会话绑定模型：切换会话 / 接力后同步给 Composer 的模型选择
const activeModelRef = computed(
  () => convStore.conversations.find((c) => c.id === convStore.activeId)?.modelRef ?? '',
)
// 主会话绑定预设（运行模式）：切换会话时同步给 Composer 的模式选择
const activePresetId = computed(
  () => convStore.conversations.find((c) => c.id === convStore.activeId)?.presetId ?? '',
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
  filesOpen.value = true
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

onBeforeUnmount(() => composerObserver?.disconnect())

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
  await configStore.load()
  await convStore.loadConversations()
})
</script>

<style scoped>
.chat-view { display: flex; flex-direction: column; height: 100%; min-width: 0; background: var(--w-chat-bg); }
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
  width: 44px; height: 44px; border-radius: 12px;
  background: var(--w-color-primary); color: #fff;
  display: grid; place-items: center;
  font-size: 20px; font-weight: 700;
  margin-bottom: var(--w-space-1);
}
.hero-title { font-size: 20px; font-weight: 600; color: var(--w-color-text); }
.hero-sub { font-size: var(--w-font-size); color: var(--w-color-text-3); max-width: 420px; line-height: var(--w-line-height); }
/* 页头右侧查看类入口（轨迹/文件/产物）：弱化图标按钮，不抢标题 */
.header-actions { margin-left: auto; display: flex; align-items: center; gap: var(--w-space-1); }
.header-btn { color: var(--w-color-text-3); }
.header-btn:hover:not(:disabled) { color: var(--w-color-primary); }
.header-btn:disabled { opacity: 0.4; }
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
