/* ConversationSidebar：侧栏。品牌 + 新会话 + 会话列表（按日期分组）+
 * 功能导航（分区图标）+ 底部次级入口与主题切换。
 * 信息架构：主操作置顶 → 会话主体 → 功能分区 → 次级/设置沉底。 */
<template>
  <aside class="sidebar">
    <div class="sidebar-head">
      <router-link to="/" class="brand" title="返回对话">
        <span class="logo">W</span>
        <span class="name">walle</span>
      </router-link>
      <div class="head-actions">
        <n-button type="primary" size="small" class="new-conv" @click="onNew" :disabled="!canCreate">
          <template #icon><Icon name="plus" /></template>
          新会话
        </n-button>
        <n-button size="small" class="search-btn" title="搜索会话与命令（Ctrl+K）" @click="openPalette">
          <template #icon><Icon name="search" /></template>
        </n-button>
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

    <nav class="nav-section">
      <router-link to="/tasks" class="nav-item" active-class="active">
        <Icon name="target" /><span>任务中心</span>
      </router-link>
    </nav>

    <div class="sidebar-foot">
      <div class="foot-row">
        <button class="nav-item foot-btn" @click="openSettings('general')">
          <Icon name="sliders" /><span>设置</span>
        </button>
        <button class="theme-toggle" :title="effective === 'dark' ? '切换浅色' : '切换暗色'" @click="toggle">
          <Icon :name="effective === 'dark' ? 'sun' : 'moon'" />
        </button>
      </div>
    </div>
  </aside>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import { useConversationStore } from '@/stores/conversation'
import { useConfigStore } from '@/stores/config'
import { useTheme } from '@/composables/useTheme'
import { useSettingsDialog } from '@/composables/useSettingsDialog'
import { useCommandPalette } from '@/composables/useCommandPalette'
import Icon from './Icon.vue'

const convStore = useConversationStore()
const configStore = useConfigStore()
const router = useRouter()
const { effective, toggle } = useTheme()
const { open: openSettings } = useSettingsDialog()
const { open: openPalette } = useCommandPalette()

const conversations = computed(() => convStore.conversations)
const activeId = computed(() => convStore.activeId)
const canCreate = computed(() => configStore.hasProvider())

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
</script>

<style scoped>
.sidebar {
  display: flex;
  flex-direction: column;
  height: 100%;
  background: var(--w-color-surface);
  border-right: 1px solid var(--w-color-border);
  padding: var(--w-space-3);
  gap: var(--w-space-2);
}

/* ---- 头部：品牌 + 主操作 ---- */
.sidebar-head { display: flex; flex-direction: column; gap: var(--w-space-2); }
.head-actions { display: flex; align-items: center; gap: var(--w-space-2); }
.head-actions .new-conv { flex: 1; }
.search-btn { flex-shrink: 0; }
.brand {
  display: flex; align-items: center; gap: var(--w-space-2);
  padding: var(--w-space-1) var(--w-space-2);
  text-decoration: none; color: inherit; cursor: pointer;
}
.logo {
  width: 24px; height: 24px; border-radius: 7px;
  background: var(--w-color-primary); color: #fff;
  display: grid; place-items: center; font-weight: 700; font-size: 13px;
}
.name { font-size: var(--w-font-size-lg); font-weight: 600; }
.new-conv { --n-font-size: 13px; }

/* ---- 分区标签 ---- */
.section-label {
  font-size: 11px; font-weight: 600; letter-spacing: 0.06em;
  color: var(--w-color-text-3); text-transform: uppercase;
  padding: var(--w-space-1) var(--w-space-2);
}

/* ---- 会话列表（主体，可滚动） ---- */
.conv-section { flex: 1; min-height: 0; display: flex; flex-direction: column; }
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
</style>
