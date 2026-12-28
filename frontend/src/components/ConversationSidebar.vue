/* ConversationSidebar：项目与独立对话的固定分区导航。 */
<template>
  <aside id="conversation-sidebar" class="sidebar">
    <div class="sidebar-head">
      <div class="head-actions">
        <div class="main-menu">
          <button
            v-for="item in mainMenuItems"
            :key="item.key"
            type="button"
            class="main-menu-item"
            :disabled="item.key === 'new' && !canCreate"
            @click="onMainMenuSelect(item.key)"
          >
            <Icon :name="item.icon" class="main-menu-icon" />
            <span class="main-menu-label">{{ item.label }}</span>
            <kbd v-if="item.shortcut" class="main-menu-shortcut">{{ item.shortcut }}</kbd>
          </button>
        </div>
      </div>
    </div>

    <section class="conversation-section" aria-label="项目与对话">
      <div ref="conversationScrollEl" class="conversation-scroll" @scroll.passive="onConversationScroll">
        <section v-for="group in sidebarGroups" :key="group.key" class="sidebar-group" :class="`sidebar-group--${group.key}`" :aria-label="group.label">
          <div class="section-heading">
            <h2 class="section-title">
              <button
                type="button"
                class="section-toggle"
                :aria-label="`${group.collapsed ? '展开' : '折叠'}${group.label}分区`"
                :aria-expanded="!group.collapsed"
                :aria-controls="`sidebar-${group.key}-content`"
                @click="toggleSection(group.key)"
              >
                <Icon name="chevron-down" class="section-chevron" :class="{ collapsed: group.collapsed }" aria-hidden="true" />
                <span>{{ group.label }}</span>
              </button>
            </h2>
            <button
              v-if="group.key === 'projects'"
              type="button"
              class="project-add"
              :title="toggleAllProjectsLabel"
              :aria-label="toggleAllProjectsLabel"
              aria-controls="sidebar-projects-content"
              :disabled="projectStore.loading || !projectStore.openProjects.length"
              @click="toggleAllProjects"
            >
              <Icon :name="projectStore.allExpanded ? 'collapse-all' : 'expand-all'" aria-hidden="true" />
            </button>
            <button
              type="button"
              class="project-add"
              :title="group.addLabel"
              :aria-label="group.addLabel"
              :disabled="group.key === 'dialogues' && !canCreate"
              @click="group.key === 'projects' ? onAddProject() : onNew()"
            >
              <Icon :name="group.key === 'projects' ? 'folder-plus' : 'chat-plus'" aria-hidden="true" />
            </button>
          </div>
          <div :id="`sidebar-${group.key}-content`" v-show="!group.collapsed">
            <template v-for="row in group.rows" :key="sidebarRowKey(row)">
              <div v-if="row.kind === 'project'" class="project-row">
                <button
                  type="button"
                  class="project-main"
                  :title="row.project.path"
                  :aria-label="projectLabel(row.project)"
                  :aria-expanded="projectStore.expanded.has(row.project.id)"
                  @click="projectStore.toggle(row.project.id)"
                >
                  <Icon name="chevron-down" class="project-chevron" :class="{ collapsed: !projectStore.expanded.has(row.project.id) }" aria-hidden="true" />
                  <Icon :name="projectStore.expanded.has(row.project.id) ? 'folder-open' : 'folder'" class="project-folder" aria-hidden="true" />
                  <span class="project-name">{{ row.project.name }}</span>
                </button>
                <button
                  type="button"
                  class="project-action"
                  title="从项目新建对话"
                  :aria-label="`从项目 ${row.project.name} 新建对话`"
                  :disabled="!canCreate"
                  @click="onNewProjectConversation(row.project)"
                >
                  <Icon name="chat-plus" aria-hidden="true" />
                </button>
                <n-dropdown trigger="click" :options="projectMenuOptions" @select="(key) => onProjectMenu(key, row.project)">
                  <n-button quaternary size="tiny" class="more" :aria-label="`项目 ${row.project.name} 的操作`">
                    <template #icon><Icon name="dots" aria-hidden="true" /></template>
                  </n-button>
                </n-dropdown>
                <span
                  v-if="convStore.isProjectRunning(row.project.id) && !projectStore.expanded.has(row.project.id)"
                  class="project-running"
                  aria-hidden="true"
                  title="有对话运行中"
                >
                  <LoadingRing />
                </span>
              </div>

              <p v-else-if="row.kind === 'loading-projects'" class="empty-hint">正在加载项目…</p>
              <p v-else-if="row.kind === 'empty-projects'" class="empty-hint">暂无项目</p>
              <p v-else-if="row.kind === 'empty-project'" class="empty-hint">暂无对话</p>
              <p v-else-if="row.kind === 'empty-dialogues'" class="empty-hint">暂无对话</p>
              <p v-else-if="row.kind === 'loading-conversations'" class="empty-hint">正在加载对话…</p>
              <div v-else-if="row.kind === 'conversation-load-error'" class="conv-load-error" role="alert">
                <span>{{ row.message || '加载对话失败' }}</span>
                <button type="button" @click="onRetryConversations(row.groupKey)">重试</button>
              </div>
              <button
                v-else-if="row.kind === 'load-more-conversations'"
                type="button"
                class="conv-load-more"
                :disabled="convStore.conversationGroups[row.groupKey]?.loading"
                @click="onLoadMoreConversations(row.groupKey)"
              >
                {{ convStore.conversationGroups[row.groupKey]?.loading ? '正在加载…' : '加载更多' }}
              </button>
              <p v-else-if="row.kind === 'no-more-conversations'" class="conv-end">没有更多了</p>

              <div v-else-if="row.kind === 'conversation'" class="conv-item" :class="{ active: row.conversation.id === activeId, 'in-project': row.inProject }">
                <button
                  type="button"
                  class="conv-select"
                  :data-conversation-id="row.conversation.id"
                  :aria-current="row.conversation.id === activeId ? 'page' : undefined"
                  :aria-label="conversationLabel(row.conversation)"
                  @mouseenter="showConversationPreview(row.conversation, $event)"
                  @mouseleave="scheduleHidePreview"
                  @focus="showConversationPreview(row.conversation, $event)"
                  @blur="scheduleHidePreview"
                  @keydown.esc.stop="hidePreview"
                  @click="select(row.conversation.id)"
                >
                  <Icon name="chat" class="conv-icon" aria-hidden="true" />
                  <span class="conv-title" :title="dialogueTitle(row.conversation.title)">{{ dialogueTitle(row.conversation.title) }}</span>
                  <span v-if="convStore.isConversationRunning(row.conversation.id)" class="conv-running" aria-hidden="true" title="运行中">
                    <LoadingDot />
                  </span>
                  <Icon
                    v-if="!convStore.isConversationRunning(row.conversation.id) && hasUnacknowledgedCompletion(row.conversation)"
                    name="check-circle"
                    class="conv-complete"
                    title="任务已完成，点击标记为已读"
                  />
                  <Icon v-if="row.conversation.pinned" name="pin" class="conv-pin" title="已置顶" />
                </button>
                <n-dropdown trigger="click" :options="menuOptions(row.conversation)" @select="(key) => onMenu(key, row.conversation)">
                  <n-button quaternary size="tiny" class="more" :aria-label="`对话 ${dialogueTitle(row.conversation.title)} 的操作`">
                    <template #icon><Icon name="dots" aria-hidden="true" /></template>
                  </n-button>
                </n-dropdown>
              </div>
            </template>
          </div>
        </section>
      </div>
    </section>

    <div class="sidebar-foot">
      <div class="foot-row">
        <button class="nav-item foot-btn" @click="openSettings('general')">
          <Icon name="gear" /><span>设置</span>
        </button>
        <button class="theme-toggle" :title="effective === 'dark' ? '切换浅色' : '切换暗色'" @click="toggle">
          <Icon :name="effective === 'dark' ? 'sun' : 'moon'" />
        </button>
      </div>
    </div>
  </aside>

  <Teleport to="body">
    <div
      v-if="previewId"
      class="conversation-preview"
      :style="{ left: `${previewPosition.left}px`, top: `${previewPosition.top}px` }"
      @mouseenter="cancelHidePreview"
      @mouseleave="hidePreview"
    >
      <header class="preview-head">
        <strong>{{ previewTitle }}</strong>
        <span>{{ previewMessages.length }} 条最近消息</span>
      </header>
      <p v-if="previewLoading" class="preview-state">正在加载对话记录…</p>
      <p v-else-if="!previewMessages.length" class="preview-state">暂无消息</p>
      <div v-else class="preview-messages">
        <button
          v-for="message in previewMessages"
          :key="message.id"
          type="button"
          class="preview-message"
          @click="jumpToConversationMessage(previewId!, message.id)"
        >
          <span class="preview-role">{{ message.role === 'user' ? '你' : 'walle' }}</span>
          <span class="preview-text">{{ messagePreviewText(message) }}</span>
          <time>{{ formatPreviewTime(message.createdAt) }}</time>
        </button>
      </div>
      <footer class="preview-foot">点击消息快速跳转</footer>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useMessage } from 'naive-ui'
import { useConversationStore } from '@/stores/conversation'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useConfigStore } from '@/stores/config'
import { useProjectStore } from '@/stores/project'
import { useTheme } from '@/composables/useTheme'
import { useSettingsDialog } from '@/composables/useSettingsDialog'
import { useCommandPalette } from '@/composables/useCommandPalette'
import { useMessageJump } from '@/composables/useMessageJump'
import { useSidebarSections } from '@/composables/useSidebarSections'
import { dialogueDisplayTitle, messageDisplayText } from '@/composables/dialogueLabels'
import {
  conversationCompletionBadge,
  isCompletionBadgeAcknowledged,
  readAcknowledgedCompletions,
  writeAcknowledgedCompletions,
} from '@/composables/conversationCompletion'
import { CONVERSATION_PAGE_SIZE, groupConversationsForNavigation, sidebarConversationItems } from '@/stores/conversationNavigation'
import { ChatService, type ConversationSummaryDTO, type MessageDTO, type ProjectDTO } from '@/api'
import Icon from './Icon.vue'
import LoadingDot from './LoadingDot.vue'
import LoadingRing from './LoadingRing.vue'

const convStore = useConversationStore()
const taskStore = useConversationTasksStore()
const configStore = useConfigStore()
const projectStore = useProjectStore()
const message = useMessage()
const router = useRouter()
const { effective, toggle } = useTheme()
const { open: openSettings } = useSettingsDialog()
const { open: openPalette } = useCommandPalette()
const { request: requestMessageJump } = useMessageJump()
const { projectsCollapsed, dialoguesCollapsed, toggleProjects, toggleDialogues, expandProjects, expandDialogues } = useSidebarSections()

type SidebarRow =
  | { kind: 'project'; project: ProjectDTO }
  | { kind: 'conversation'; conversation: ConversationSummaryDTO; inProject: boolean }
  | { kind: 'loading-projects' | 'empty-projects' | 'empty-project' | 'empty-dialogues' }
  | { kind: 'loading-conversations' | 'load-more-conversations' | 'no-more-conversations'; groupKey: string }
  | { kind: 'conversation-load-error'; groupKey: string; message: string }

type SidebarSection = 'projects' | 'dialogues'
type SidebarGroup = { key: SidebarSection; label: string; addLabel: string; collapsed: boolean; rows: SidebarRow[] }

const conversationScrollEl = ref<HTMLElement>()
const scrollbarIdleMs = 750
let scrollbarHideAt = 0
let scrollbarTimer: number | undefined

const conversations = computed(() => convStore.visibleConversations)
const activeId = computed(() => convStore.activeId)
const activeProjectId = computed(() => conversations.value.find((conv) => conv.id === activeId.value)?.projectId)
const canCreate = computed(() => configStore.hasProvider())
const dialogueTitle = dialogueDisplayTitle
const acknowledgedCompletions = ref(readAcknowledgedCompletions())
const toggleAllProjectsLabel = computed(() => projectStore.allExpanded ? '收起全部项目' : '展开全部项目')

function toggleAllProjects(): void {
  if (projectStore.loading || !projectStore.openProjects.length) return
  hidePreview()
  const expanding = !projectStore.allExpanded
  projectStore.toggleAll()
  if (expanding) expandProjects()
}

function conversationRowsForGroup(groupKey: string, items: ConversationSummaryDTO[], inProject: boolean): SidebarRow[] {
  const state = convStore.conversationGroups[groupKey]
  if (!state?.loaded && items.length === 0) {
    if (state?.error) return [{ kind: 'conversation-load-error', groupKey, message: state.error }]
    return [{ kind: 'loading-conversations', groupKey }]
  }
  const rows: SidebarRow[] = items.length === 0
    ? [{ kind: inProject ? 'empty-project' : 'empty-dialogues' }]
    : sidebarConversationItems(items, activeId.value, items.length).map((conversation) => ({ kind: 'conversation', conversation, inProject }))
  if (state?.hasMore) rows.push({ kind: 'load-more-conversations', groupKey })
  else if (state?.loaded && items.length >= CONVERSATION_PAGE_SIZE) rows.push({ kind: 'no-more-conversations', groupKey })
  if (state?.error) rows.push({ kind: 'conversation-load-error', groupKey, message: state.error })
  return rows
}

const sidebarGroups = computed<SidebarGroup[]>(() => {
  const { projects, dialogues } = groupConversationsForNavigation(conversations.value, projectStore.openProjects)
  const rows: SidebarRow[] = []
  if (projectStore.loading && projects.length === 0) rows.push({ kind: 'loading-projects' })
  else if (projects.length === 0) rows.push({ kind: 'empty-projects' })

  for (const group of projects) {
    rows.push({ kind: 'project', project: group.project })
    if (!projectStore.expanded.has(group.project.id)) continue
    rows.push(...conversationRowsForGroup(`project:${group.project.id}`, group.items, true))
  }

  return [
    { key: 'projects', label: '项目', addLabel: '添加项目', collapsed: projectsCollapsed.value, rows },
    { key: 'dialogues', label: '对话', addLabel: '新建对话', collapsed: dialoguesCollapsed.value, rows: conversationRowsForGroup('dialogues', dialogues, false) },
  ]
})

function onLoadMoreConversations(groupKey: string): void {
  void convStore.loadMoreConversationGroup(groupKey)
}

function onRetryConversations(groupKey: string): void {
  const state = convStore.conversationGroups[groupKey]
  if (state?.loaded) void convStore.loadMoreConversationGroup(groupKey)
  else void convStore.ensureConversationGroupLoaded(groupKey)
}

function toggleSection(section: SidebarSection): void {
  if (section === 'projects') toggleProjects()
  else toggleDialogues()
}

function sidebarRowKey(row: SidebarRow): string {
  switch (row.kind) {
    case 'project': return `project:${row.project.id}`
    case 'conversation': return `conversation:${row.conversation.id}`
    case 'loading-conversations':
    case 'load-more-conversations':
    case 'no-more-conversations':
    case 'conversation-load-error': return `${row.kind}:${row.groupKey}`
    default: return row.kind
  }
}

function projectLabel(project: ProjectDTO): string {
  const label = [project.name]
  if (convStore.isProjectRunning(project.id)) label.push('有对话运行中')
  return label.join('，')
}

function completionBadgeFor(conversation: ConversationSummaryDTO) {
  return conversationCompletionBadge(conversation, taskStore.lists[conversation.id])
}

function hasUnacknowledgedCompletion(conversation: ConversationSummaryDTO): boolean {
  const badge = completionBadgeFor(conversation)
  return !!badge && !isCompletionBadgeAcknowledged(badge, acknowledgedCompletions.value[conversation.id])
}

function acknowledgeCompletion(conversationId: string): void {
  const conversation = conversations.value.find((entry) => entry.id === conversationId)
  if (!conversation) return
  const badge = completionBadgeFor(conversation)
  if (!badge) return
  acknowledgedCompletions.value[conversationId] = badge.token
  writeAcknowledgedCompletions(acknowledgedCompletions.value)
}

function conversationLabel(conversation: ConversationSummaryDTO): string {
  const label = [dialogueTitle(conversation.title)]
  if (convStore.isConversationRunning(conversation.id)) label.push('运行中')
  else if (hasUnacknowledgedCompletion(conversation)) label.push('任务已完成')
  if (conversation.pinned) label.push('已置顶')
  return label.join('，')
}

function onConversationScroll(): void {
  const el = conversationScrollEl.value
  if (!el) return
  if (scrollbarTimer === undefined && !el.matches(':hover')) {
    const focused = document.activeElement
    if (!focused || !el.contains(focused) || !focused.matches(':focus-visible')) return
  }
  scrollbarHideAt = performance.now() + scrollbarIdleMs
  // 一段连续滚动只切换一次可见状态，避免对话列表随滚动重渲染。
  if (scrollbarTimer === undefined) {
    el.setAttribute('data-scrolling', '')
    scrollbarTimer = window.setTimeout(hideIdleScrollbar, scrollbarIdleMs)
  }
}

function hideIdleScrollbar(): void {
  const remaining = scrollbarHideAt - performance.now()
  if (remaining > 0) {
    scrollbarTimer = window.setTimeout(hideIdleScrollbar, remaining)
    return
  }
  scrollbarTimer = undefined
  conversationScrollEl.value?.removeAttribute('data-scrolling')
}

watch(() => Array.from(projectStore.expanded), (projectIds) => {
  for (const projectId of projectIds) {
    if (projectStore.openProjects.some((project) => project.id === projectId)) {
      void convStore.ensureConversationGroupLoaded(`project:${projectId}`)
    }
  }
}, { immediate: true })

watch([activeId, activeProjectId], async ([id, projectId]) => {
  if (!id) return
  if (projectId && projectStore.openProjects.some((project) => project.id === projectId)) {
    projectStore.expanded.add(projectId)
    expandProjects()
  } else {
    expandDialogues()
  }
  await scrollActiveConversationIntoView()
}, { immediate: true })

watch([projectsCollapsed, dialoguesCollapsed], ([projects, dialogues], [previousProjects, previousDialogues]) => {
  hidePreview()
  const inProject = activeProjectId.value && projectStore.openProjects.some((project) => project.id === activeProjectId.value)
  if (inProject ? previousProjects && !projects : previousDialogues && !dialogues) {
    void scrollActiveConversationIntoView()
  }
})

async function scrollActiveConversationIntoView(): Promise<void> {
  const id = activeId.value
  if (!id) return
  await nextTick()
  if (id !== activeId.value) return
  const rows = conversationScrollEl.value?.querySelectorAll<HTMLButtonElement>('[data-conversation-id]')
  const row = Array.from(rows ?? []).find((item) => item.dataset.conversationId === id)
  if (row?.getClientRects().length) row.scrollIntoView({ block: 'nearest' })
}

const mainMenuItems = [
  { key: 'new', label: '新建对话', icon: 'plus', shortcut: 'Ctrl+N' },
  { key: 'search', label: '搜索', icon: 'search', shortcut: 'Ctrl+K' },
  { key: 'plugins', label: '插件', icon: 'package' },
  { key: 'tasks', label: '自动化', icon: 'target' },
]

function onMainMenuSelect(key: string) {
  if (key === 'new') {
    void onNew()
  } else if (key === 'search') {
    openPalette()
  } else if (key === 'plugins') {
    openSettings('plugins')
  } else if (key === 'tasks') {
    void router.push('/tasks')
  }
}

function onKeydown(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && (e.key === 'n' || e.key === 'N')) {
    e.preventDefault()
    if (canCreate.value) void onNew()
  }
}

onMounted(() => {
  window.addEventListener('keydown', onKeydown)
  try {
    localStorage.removeItem('walle:conversation-list-mode')
  } catch {
    // 旧视图偏好不影响固定分区。
  }
  void projectStore.load().catch((error) => message.error(String(error)))
})
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))

// 侧栏即对话入口：新建/选择对话时若不在对话页，一并导航回去
// （「对话」菜单项因此冗余，已移除；品牌 logo 同样链回对话页）
async function onNew() {
  const conversation = await convStore.createConversation(configStore.defaultModelRef)
  if (!conversation) return
  expandDialogues()
  if (router.currentRoute.value.name !== 'chat') await router.push('/')
}

async function select(id: string): Promise<void> {
  acknowledgeCompletion(id)
  hidePreview()
  try {
    await convStore.selectConversation(id)
    if (activeId.value === id && router.currentRoute.value.name !== 'chat') await router.push('/')
  } catch (error) {
    message.error(String(error))
  }
}

const projectMenuOptions = computed(() => [
  { label: '新建对话', key: 'new-conversation', icon: () => null, disabled: !canCreate.value },
  { label: '重命名', key: 'rename', icon: () => null },
  { label: '关闭项目', key: 'close', icon: () => null },
])

async function onAddProject(): Promise<void> {
  try {
    const project = await projectStore.chooseAndOpen()
    if (project) {
      projectStore.expanded.add(project.id)
      expandProjects()
    }
  } catch (error) {
    message.error(String(error))
  }
}

async function onNewProjectConversation(project: ProjectDTO | undefined): Promise<void> {
  if (!project || !canCreate.value) return
  try {
    const conversation = await projectStore.createConversation(project.id, configStore.defaultModelRef)
    if (!conversation) return
    convStore.upsertConversation(conversation)
    projectStore.expanded.add(project.id)
    expandProjects()
    await convStore.selectConversation(conversation.id)
    if (router.currentRoute.value.name !== 'chat') await router.push('/')
  } catch (error) {
    message.error(String(error))
  }
}

async function onProjectMenu(key: string, project: ProjectDTO | undefined): Promise<void> {
  if (!project) return
  if (key === 'new-conversation') {
    await onNewProjectConversation(project)
  } else if (key === 'rename') {
    const name = window.prompt('项目名称', project.name)
    if (!name?.trim()) return
    try {
      await projectStore.rename(project.id, name.trim())
    } catch (error) {
      message.error(String(error))
    }
  } else if (key === 'close') {
    try {
      await projectStore.close(project.id)
    } catch (error) {
      message.error(String(error))
    }
  }
}

async function onBindWorkspace(conversation: ConversationSummaryDTO): Promise<void> {
  try {
    const updated = await projectStore.chooseAndBind(conversation.id)
    if (!updated) return
    convStore.upsertConversation(updated)
  } catch (error) {
    message.error(String(error))
  }
}

function menuOptions(conv: ConversationSummaryDTO) {
  return [
    { label: conv.pinned ? '取消置顶' : '置顶', key: 'pin', icon: () => null },
    { label: '重命名', key: 'rename' },
    ...(conv.workspaceMode === 'unbound' ? [{ label: '选择工作目录', key: 'workspace', icon: () => null }] : []),
    { label: '删除', key: 'delete' },
  ]
}

async function onMenu(key: string, conv: ConversationSummaryDTO) {
  if (key === 'pin') {
    await convStore.togglePin(conv.id, !conv.pinned)
  } else if (key === 'rename') {
    const title = window.prompt('新标题', conv.title)
    if (title) await convStore.renameConversation(conv.id, title)
  } else if (key === 'workspace') {
    await onBindWorkspace(conv)
  } else if (key === 'delete') {
    if (window.confirm(`删除对话「${dialogueTitle(conv.title)}」？此操作不可恢复。`)) {
      await convStore.deleteConversation(conv.id)
    }
  }
}

const previewId = ref<string | null>(null)
const previewTitle = ref('')
const previewMessages = ref<MessageDTO[]>([])
const previewLoading = ref(false)
const previewPosition = ref({ left: 0, top: 0 })
const previewCache = new Map<string, MessageDTO[]>()
let previewRequestId = 0
let previewHideTimer: ReturnType<typeof setTimeout> | undefined

watch(conversations, (rows) => {
  if (previewId.value && !rows.some((conv) => conv.id === previewId.value)) hidePreview()
})

function messagePreviewText(message: MessageDTO): string {
  const text = messageDisplayText(message, ' ')
    .replace(/\s+/g, ' ')
    .trim()
  return text.length > 120 ? `${text.slice(0, 120)}…` : text
}

function formatPreviewTime(value: string): string {
  const date = new Date(value)
  const now = new Date()
  const sameDay = date.toDateString() === now.toDateString()
  return date.toLocaleString('zh-CN', sameDay
    ? { hour: '2-digit', minute: '2-digit' }
    : { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

async function showConversationPreview(conv: ConversationSummaryDTO, event: MouseEvent | FocusEvent) {
  cancelHidePreview()
  if (previewId.value === conv.id) return
  const target = event.currentTarget as HTMLElement
  const rect = (target.closest('.conv-item') ?? target).getBoundingClientRect()
  previewPosition.value = {
    left: rect.right + 8,
    top: Math.max(8, Math.min(rect.top, window.innerHeight - 380)),
  }
  previewId.value = conv.id
  previewTitle.value = dialogueTitle(conv.title)
  previewLoading.value = true
  previewMessages.value = previewCache.get(conv.id)?.slice(-4) ?? []

  const requestId = ++previewRequestId
  try {
    let messages = previewCache.get(conv.id)
    if (!messages) {
      messages = await ChatService.ListMessages(conv.id)
      previewCache.set(conv.id, messages)
      if (previewCache.size > 50) previewCache.delete(previewCache.keys().next().value!)
    }
    if (requestId === previewRequestId) previewMessages.value = messages.slice(-4)
  } catch {
    if (requestId === previewRequestId) previewMessages.value = []
  } finally {
    if (requestId === previewRequestId) previewLoading.value = false
  }
}

function scheduleHidePreview() {
  cancelHidePreview()
  previewHideTimer = setTimeout(hidePreview, 150)
}

function cancelHidePreview() {
  if (previewHideTimer) clearTimeout(previewHideTimer)
  previewHideTimer = undefined
}

function hidePreview() {
  cancelHidePreview()
  previewRequestId++
  previewId.value = null
}

async function jumpToConversationMessage(conversationId: string, messageId: string) {
  hidePreview()
  await convStore.selectConversation(conversationId)
  if (router.currentRoute.value.name !== 'chat') await router.push('/')
  requestMessageJump(messageId)
}

onBeforeUnmount(() => {
  if (scrollbarTimer !== undefined) window.clearTimeout(scrollbarTimer)
  cancelHidePreview()
  previewRequestId++
})
</script>

<style scoped>
.sidebar {
  --sidebar-inline-inset: var(--w-space-3);
  display: flex;
  flex-direction: column;
  width: var(--w-sidebar-width);
  flex-shrink: 0;
  height: 100%;
  background: var(--w-shell-bg);
  border-right: 1px solid var(--w-color-border);
  padding: var(--w-space-3) var(--sidebar-inline-inset);
  gap: var(--w-space-2);
}

/* ---- 头部：品牌 + 主操作 ---- */
.sidebar-head { display: flex; flex-direction: column; gap: var(--w-space-2); }
.head-actions { display: flex; flex-direction: column; gap: 2px; }
.main-menu { display: flex; flex-direction: column; gap: 2px; }
.main-menu-item {
  display: flex; align-items: center; gap: var(--w-space-2);
  width: 100%; padding: var(--w-space-2);
  border: none; background: transparent; cursor: pointer;
  border-radius: var(--w-radius-sm);
  font-family: inherit; font-size: var(--w-font-size); font-weight: var(--w-font-weight-medium);
  color: var(--w-color-text-2); text-align: left;
  transition: background 0.15s ease, color 0.15s ease;
}
.main-menu-item:hover:not(:disabled) { background: var(--w-color-surface-2); color: var(--w-color-text); }
.main-menu-item:hover:not(:disabled) .main-menu-icon { color: var(--w-color-primary); }
.main-menu-item:disabled { opacity: 0.5; cursor: not-allowed; }
.main-menu-icon { font-size: var(--w-icon-size); color: var(--w-color-text-2); flex-shrink: 0; }
.main-menu-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.main-menu-shortcut {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-xs); font-weight: var(--w-font-weight-normal);
  color: var(--w-color-text-3);
  border: 1px solid var(--w-color-border); border-radius: 4px;
  padding: 1px 5px; flex-shrink: 0;
}
.conversation-section {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-height: 0;
  border-top: 1px solid var(--w-color-border);
  padding-top: var(--w-space-2);
}

.section-heading {
  display: flex;
  align-items: center;
  gap: var(--w-space-1);
  padding-inline-end: var(--w-space-1);
}

.sidebar-group + .sidebar-group { margin-top: var(--w-space-2); }

/* 「对话」分区标题吸顶：长列表滚动时标题保持可见，便于折叠与新建。 */
.sidebar-group--dialogues > .section-heading {
  position: sticky;
  top: 0;
  z-index: 2;
  background: var(--w-shell-bg);
}
.section-title { flex: 1; min-width: 0; margin: 0; }
.section-toggle {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-height: 28px;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  padding: var(--w-space-1) var(--w-space-2);
  padding-inline-start: var(--sidebar-inline-inset);
  margin: 0;
  color: var(--w-color-text-2);
  font-family: inherit;
  font-size: var(--w-font-size-sm);
  font-weight: var(--w-font-weight-semibold);
  text-align: left;
  cursor: pointer;
}
.section-chevron { flex-shrink: 0; font-size: var(--w-font-size-xs); transition: transform 0.15s ease; }
.section-chevron.collapsed { transform: rotate(-90deg); }

.conversation-scroll {
  flex: 1;
  min-height: 0;
  min-width: 0;
  margin-inline: calc(var(--w-space-2) - var(--sidebar-inline-inset)) calc(0px - var(--sidebar-inline-inset));
  overflow-y: auto;
  scrollbar-gutter: stable;
}

@media (forced-colors: none) {
  .conversation-scroll {
    --conversation-scroll-thumb: transparent;
    scrollbar-width: thin;
    scrollbar-color: var(--conversation-scroll-thumb) transparent;
  }

  .conversation-scroll:is(:hover, :focus-visible, :has(:focus-visible), [data-scrolling]) {
    --conversation-scroll-thumb: var(--w-color-border);
  }

  @supports selector(::-webkit-scrollbar) {
    .conversation-scroll {
      scrollbar-width: auto;
      scrollbar-color: auto;
    }

    .conversation-scroll::-webkit-scrollbar {
      width: 10px;
    }

    .conversation-scroll::-webkit-scrollbar-track {
      background: transparent;
    }

    .conversation-scroll::-webkit-scrollbar-button {
      display: none;
    }

    .conversation-scroll::-webkit-scrollbar-thumb {
      min-height: 24px;
      border: 2px solid transparent;
      border-radius: 999px;
      background: var(--conversation-scroll-thumb) padding-box;
    }

    .conversation-scroll::-webkit-scrollbar-thumb:hover,
    .conversation-scroll::-webkit-scrollbar-thumb:active {
      background-color: var(--w-color-border);
    }
  }
}

@media (forced-colors: active) {
  .conversation-scroll { scrollbar-width: auto; scrollbar-color: auto; }
  .conversation-scroll::-webkit-scrollbar { width: 10px; }
  .conversation-scroll::-webkit-scrollbar-track { background: Canvas; }
  .conversation-scroll::-webkit-scrollbar-thumb { background: ButtonText; }
}

.project-add, .project-action {
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-3);
  font-size: var(--w-icon-size);
  cursor: pointer;
}
.project-add:hover:not(:disabled), .project-action:hover:not(:disabled) { background: var(--w-color-surface-2); color: var(--w-color-primary); }
.project-add:disabled, .project-action:disabled { opacity: 0.4; cursor: default; }
.project-row { display: flex; align-items: center; gap: 2px; padding-inline-end: var(--w-space-1); }
.project-row:hover { background: var(--w-color-surface-2); }
.project-main {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  flex: 1;
  min-width: 0;
  padding: var(--w-space-2);
  padding-inline-start: var(--sidebar-inline-inset);
  border: 0;
  background: transparent;
  color: var(--w-color-text);
  font: inherit;
  font-family: var(--w-font-family-compact);
  font-weight: var(--w-font-weight-medium);
  cursor: pointer;
  text-align: left;
}
.project-main:hover { color: var(--w-color-text); }
.project-chevron { font-size: var(--w-font-size-xs); transition: transform 0.15s ease; }
.project-chevron.collapsed { transform: rotate(-90deg); }
.project-folder { color: var(--w-color-primary); font-size: var(--w-icon-size); flex-shrink: 0; }
.project-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.conv-item {
  display: flex;
  align-items: center;
  min-width: 0;
  padding-inline-end: var(--w-space-1);
  color: var(--w-color-text-2);
}

.conv-select {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  flex: 1;
  min-width: 0;
  padding: var(--w-space-2);
  padding-inline-start: var(--sidebar-inline-inset);
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.conv-item:not(.in-project) {
  margin-inline-start: var(--w-space-2);
}

.conv-item.in-project .conv-select {
  padding-inline-start: calc(var(--sidebar-inline-inset) + var(--w-space-4));
}

.project-row, .project-main, .conv-item, .conv-select {
  border-radius: var(--w-radius-sm);
}

.project-add:focus-visible, .project-action:focus-visible,
.project-main:focus-visible, .conv-select:focus-visible, .section-toggle:focus-visible {
  outline: 1px solid var(--w-color-primary);
  outline-offset: -1px;
}
.conv-item:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.conv-item.active {
  background: var(--w-color-primary-soft);
  color: var(--w-color-selected-text);
  box-shadow: inset 2px 0 0 color-mix(in srgb, var(--w-color-primary) 72%, transparent);
  font-weight: var(--w-font-weight-medium);
}
.conv-item.active .conv-icon { color: var(--w-color-selected-text); }
.conv-icon { font-size: var(--w-icon-size); flex-shrink: 0; }
.conv-title { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.conv-running, .project-running {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: 12px;
  height: 12px;
}
.project-running { color: var(--w-color-primary); margin-inline-start: var(--w-space-1); }
.conv-complete { color: var(--w-color-success); font-size: var(--w-font-size-sm); flex-shrink: 0; }
.conv-pin { color: var(--w-color-primary); font-size: var(--w-font-size-sm); flex-shrink: 0; }
.more { opacity: 0; }
.project-row .project-action { opacity: 0; pointer-events: none; }
.conv-item:hover .more, .conv-item:focus-within .more,
.project-row:hover .more, .project-row:focus-within .more { opacity: 1; }
.project-row:is(:hover, :focus-within) .project-action { opacity: 1; pointer-events: auto; }
.project-row:is(:hover, :focus-within) .project-action:disabled { opacity: 0.4; }
.empty-hint { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); text-align: center; padding: var(--w-space-4); }
.conv-load-more {
  display: block;
  width: calc(100% - var(--w-space-3));
  margin: var(--w-space-1) auto;
  padding: var(--w-space-2);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-3);
  font-family: inherit;
  font-size: var(--w-font-size-sm);
  cursor: pointer;
}
.conv-load-more:hover:not(:disabled) { background: var(--w-color-surface-2); color: var(--w-color-primary); }
.conv-load-more:disabled { cursor: default; opacity: 0.6; }
.conv-load-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--w-space-2);
  margin: var(--w-space-1) var(--w-space-2);
  padding: var(--w-space-2);
  border-radius: var(--w-radius-sm);
  color: var(--w-color-danger-text);
  font-size: var(--w-font-size-sm);
}
.conv-load-error span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.conv-load-error button {
  flex-shrink: 0;
  border: 0;
  background: transparent;
  color: var(--w-color-primary);
  font-family: inherit;
  cursor: pointer;
}
.conv-end { margin: 0; padding: var(--w-space-2) var(--w-space-4); text-align: center; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }

@media (prefers-reduced-motion: reduce) {
  .section-chevron, .project-chevron { transition: none; }
}

/* ---- 功能导航 ---- */
.nav-section { display: flex; flex-direction: column; gap: 1px; }
.nav-item {
  display: flex; align-items: center; gap: var(--w-space-2);
  padding: var(--w-space-2);
  border-radius: var(--w-radius-sm);
  color: var(--w-color-text-2);
  text-decoration: none;
  font-size: var(--w-font-size);
  font-weight: var(--w-font-weight-medium);
}
.nav-item:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.nav-item.active { background: var(--w-color-primary-soft); color: var(--w-color-selected-text); }
.nav-item .w-icon { font-size: var(--w-icon-size); }

/* ---- 底部：设置入口（弹窗）+ 主题 ---- */
.sidebar-foot {
  border-top: 1px solid var(--w-color-border);
  padding-top: var(--w-space-2);
  display: flex; flex-direction: column; gap: 1px;
}
.foot-row { display: flex; align-items: center; gap: var(--w-space-1); }
.foot-row .nav-item, .foot-row .foot-btn { flex: 1; }
.foot-btn {
  display: flex; align-items: center; gap: var(--w-space-2);
  padding: var(--w-space-2);
  border-radius: var(--w-radius-sm);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size);
  font-weight: var(--w-font-weight-medium);
  cursor: pointer;
  border: none; background: transparent;
  text-align: left; font-family: inherit;
}
.foot-btn:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.theme-toggle {
  border: none; background: transparent; cursor: pointer;
  color: var(--w-color-text-3);
  padding: var(--w-space-2); border-radius: var(--w-radius-sm);
  display: grid; place-items: center; font-size: var(--w-icon-size);
}
.theme-toggle:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }

.conversation-preview {
  position: fixed;
  z-index: 10050;
  width: 360px;
  max-width: calc(100vw - 24px);
  max-height: 380px;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  box-shadow: var(--w-shadow-pop);
}
.preview-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--w-space-2);
  padding: var(--w-space-3) var(--w-space-4);
  border-bottom: 1px solid var(--w-color-border);
}
.preview-head strong { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.preview-head span { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.preview-state { padding: var(--w-space-6); text-align: center; color: var(--w-color-text-3); }
.preview-messages { overflow-y: auto; padding: var(--w-space-1); }
.preview-message {
  width: 100%;
  display: grid;
  grid-template-columns: 36px minmax(0, 1fr) auto;
  align-items: start;
  gap: var(--w-space-2);
  padding: var(--w-space-2) var(--w-space-3);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.preview-message:hover { background: var(--w-color-primary-soft); color: var(--w-color-text); }
.preview-role { color: var(--w-color-selected-text); font-weight: var(--w-font-weight-semibold); }
.preview-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.preview-message time { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.preview-foot {
  padding: var(--w-space-2) var(--w-space-4);
  border-top: 1px solid var(--w-color-border);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
}
</style>
