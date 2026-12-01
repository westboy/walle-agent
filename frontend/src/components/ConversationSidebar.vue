/* ConversationSidebar：侧栏。平铺主菜单（新建/搜索/插件/任务）+
 * 会话列表（按日期分组）+ 底部设置与主题切换。
 * 信息架构：主操作平铺置顶 → 会话主体 → 次级/设置沉底。 */
<template>
  <aside class="sidebar">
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

    <div class="conv-section">
      <div class="section-label">会话</div>
      <div class="conv-list">
        <template v-for="group in groupedConversations" :key="group.label">
          <div class="group-label">{{ group.label }}</div>
          <div
            v-for="conv in group.items"
            :key="conv.id"
            class="conv-item"
            :class="{ active: conv.id === activeId }"
            @mouseenter="showConversationPreview(conv, $event)"
            @mouseleave="scheduleHidePreview"
            @focus="showConversationPreview(conv, $event)"
            @blur="scheduleHidePreview"
            @click="select(conv.id)"
          >
            <Icon name="chat" class="conv-icon" />
            <span class="conv-title" :title="conv.title">{{ conv.title || '新会话' }}</span>
            <n-dropdown trigger="click" :options="menuOptions(conv)" @select="(key) => onMenu(key, conv)">
              <n-button quaternary size="tiny" class="more" @click.stop>
                <template #icon><Icon name="dots" /></template>
              </n-button>
            </n-dropdown>
          </div>
        </template>
        <p v-if="conversations.length === 0" class="empty-hint">暂无会话</p>
      </div>
    </div>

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
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useConversationStore } from '@/stores/conversation'
import { useConfigStore } from '@/stores/config'
import { useTheme } from '@/composables/useTheme'
import { useSettingsDialog } from '@/composables/useSettingsDialog'
import { useCommandPalette } from '@/composables/useCommandPalette'
import { useMessageJump } from '@/composables/useMessageJump'
import { ChatService, type ConversationDTO, type MessageDTO } from '@/api'
import Icon from './Icon.vue'

const convStore = useConversationStore()
const configStore = useConfigStore()
const router = useRouter()
const { effective, toggle } = useTheme()
const { open: openSettings } = useSettingsDialog()
const { open: openPalette } = useCommandPalette()
const { request: requestMessageJump } = useMessageJump()

const conversations = computed(() => convStore.conversations)
const activeId = computed(() => convStore.activeId)
const canCreate = computed(() => configStore.hasProvider())

const mainMenuItems = [
  { key: 'new', label: '新建会话', icon: 'plus', shortcut: 'Ctrl+N' },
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

onMounted(() => window.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))

// 侧栏即对话入口：新建/选择会话时若不在对话页，一并导航回去
// （「对话」菜单项因此冗余，已移除；品牌 logo 同样链回对话页）
async function onNew() {
  await convStore.createConversation(configStore.defaultModelRef)
  if (router.currentRoute.value.name !== 'chat') await router.push('/')
}

function select(id: string) {
  convStore.selectConversation(id)
  if (router.currentRoute.value.name !== 'chat') void router.push('/')
}

// 会话按更新时间分组：今天 / 昨天 / 更早
const groupedConversations = computed(() => {
  const startOfToday = new Date()
  startOfToday.setHours(0, 0, 0, 0)
  const startOfYesterday = startOfToday.getTime() - 86400000
  const today: any[] = []
  const yesterday: any[] = []
  const earlier: any[] = []
  for (const c of conversations.value) {
    const t = new Date(c.updatedAt).getTime()
    if (t >= startOfToday.getTime()) today.push(c)
    else if (t >= startOfYesterday) yesterday.push(c)
    else earlier.push(c)
  }
  const groups: { label: string; items: any[] }[] = []
  if (today.length) groups.push({ label: '今天', items: today })
  if (yesterday.length) groups.push({ label: '昨天', items: yesterday })
  if (earlier.length) groups.push({ label: '更早', items: earlier })
  return groups
})

function menuOptions(conv: any) {
  return [
    { label: conv.pinned ? '取消置顶' : '置顶', key: 'pin', icon: () => null },
    { label: '重命名', key: 'rename' },
    { label: '删除', key: 'delete' },
  ]
}

async function onMenu(key: string, conv: any) {
  if (key === 'pin') {
    await convStore.togglePin(conv.id, !conv.pinned)
  } else if (key === 'rename') {
    const title = window.prompt('新标题', conv.title)
    if (title) await convStore.renameConversation(conv.id, title)
  } else if (key === 'delete') {
    if (window.confirm(`删除会话「${conv.title}」？此操作不可恢复。`)) {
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

function messagePreviewText(message: MessageDTO): string {
  const text = message.parts
    .filter((part) => part.type === 'text')
    .map((part) => part.content)
    .join(' ')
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

async function showConversationPreview(conv: ConversationDTO, event: MouseEvent | FocusEvent) {
  cancelHidePreview()
  if (previewId.value === conv.id) return
  const target = event.currentTarget as HTMLElement
  const rect = target.getBoundingClientRect()
  previewPosition.value = {
    left: rect.right + 8,
    top: Math.max(8, Math.min(rect.top, window.innerHeight - 380)),
  }
  previewId.value = conv.id
  previewTitle.value = conv.title || '新会话'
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
  previewHideTimer = setTimeout(() => { previewId.value = null }, 150)
}

function cancelHidePreview() {
  if (previewHideTimer) clearTimeout(previewHideTimer)
  previewHideTimer = undefined
}

function hidePreview() {
  cancelHidePreview()
  previewId.value = null
}

async function jumpToConversationMessage(conversationId: string, messageId: string) {
  hidePreview()
  await convStore.selectConversation(conversationId)
  if (router.currentRoute.value.name !== 'chat') await router.push('/')
  requestMessageJump(messageId)
}

onBeforeUnmount(() => {
  cancelHidePreview()
  previewRequestId++
})
</script>

<style scoped>
.sidebar {
  display: flex;
  flex-direction: column;
  height: 100%;
  background: var(--w-shell-bg);
  border-right: 1px solid var(--w-color-border);
  padding: var(--w-space-3);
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
  font-family: inherit; font-size: var(--w-font-size);
  color: var(--w-color-text-2); text-align: left;
  transition: background 0.15s ease, color 0.15s ease;
}
.main-menu-item:hover:not(:disabled) { background: var(--w-color-surface-2); color: var(--w-color-text); }
.main-menu-item:hover:not(:disabled) .main-menu-icon { color: var(--w-color-primary); }
.main-menu-item:disabled { opacity: 0.5; cursor: not-allowed; }
.main-menu-icon { font-size: 14px; color: var(--w-color-text-3); flex-shrink: 0; }
.main-menu-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.main-menu-shortcut {
  font-family: var(--w-font-mono); font-size: 11px;
  color: var(--w-color-text-3);
  border: 1px solid var(--w-color-border); border-radius: 4px;
  padding: 1px 5px; flex-shrink: 0;
}
/* ---- 分区标签 ---- */
.section-label {
  font-size: 11px; font-weight: 600; letter-spacing: 0.06em;
  color: var(--w-color-text-3); text-transform: uppercase;
  padding: var(--w-space-1) var(--w-space-2);
}

/* ---- 会话列表（主体，可滚动） ---- */
.conv-section {
  flex: 1; min-height: 0; display: flex; flex-direction: column;
  border-top: 1px solid var(--w-color-border);
  padding-top: var(--w-space-2);
}
.conv-list { flex: 1; overflow-y: auto; display: flex; flex-direction: column; gap: 1px; }
.group-label {
  font-size: 11px; color: var(--w-color-text-3);
  padding: var(--w-space-2) var(--w-space-2) var(--w-space-1);
}
.conv-item {
  display: flex; align-items: center; gap: var(--w-space-2);
  padding: var(--w-space-2) var(--w-space-2);
  border-radius: var(--w-radius-sm);
  cursor: pointer; color: var(--w-color-text-2);
  font-size: var(--w-font-size);
}
.conv-item:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.conv-item.active { background: var(--w-color-primary-soft); color: var(--w-color-primary); }
.conv-icon { font-size: 14px; opacity: 0.7; }
.conv-title { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.more { opacity: 0; }
.conv-item:hover .more { opacity: 1; }
.empty-hint { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); text-align: center; padding: var(--w-space-4); }

/* ---- 功能导航 ---- */
.nav-section { display: flex; flex-direction: column; gap: 1px; }
.nav-item {
  display: flex; align-items: center; gap: var(--w-space-2);
  padding: var(--w-space-2);
  border-radius: var(--w-radius-sm);
  color: var(--w-color-text-2);
  text-decoration: none;
  font-size: var(--w-font-size);
}
.nav-item:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.nav-item.active { background: var(--w-color-primary-soft); color: var(--w-color-primary); }
.nav-item .w-icon { font-size: 15px; }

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
  cursor: pointer;
  border: none; background: transparent;
  text-align: left; font-family: inherit;
}
.foot-btn:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.theme-toggle {
  border: none; background: transparent; cursor: pointer;
  color: var(--w-color-text-3);
  padding: var(--w-space-2); border-radius: var(--w-radius-sm);
  display: grid; place-items: center; font-size: 15px;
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
.preview-role { color: var(--w-color-primary); font-weight: 600; }
.preview-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.preview-message time { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.preview-foot {
  padding: var(--w-space-2) var(--w-space-4);
  border-top: 1px solid var(--w-color-border);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
}
</style>
