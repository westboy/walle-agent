/* CommandPalette：全局命令面板（Ctrl/Cmd+K 唤起）。
 * 动作由 App.vue 装配后经 props 传入（会话切换/新建、设置分类跳转、任务中心、主题），
 * 面板本身只负责搜索过滤与键盘导航（↑↓ 选择、Enter 执行、Esc 关闭）。 */
<template>
  <n-modal
    v-model:show="visible"
    :auto-focus="true"
    :mask-closable="true"
    style="width: 640px; max-width: 92vw; margin-top: 12vh"
    @after-leave="query = ''"
  >
    <div class="palette">
      <div class="palette-search">
        <Icon name="search" class="search-icon" />
        <input
          ref="inputEl"
          v-model="query"
          class="palette-input"
          type="text"
          placeholder="搜索对话、工作区文件或执行命令…"
          @keydown.down.prevent="move(1)"
          @keydown.up.prevent="move(-1)"
          @keydown.enter.prevent="runActive"
          @keydown.esc.prevent="close"
        />
        <kbd class="palette-kbd">Esc</kbd>
      </div>

      <p v-if="conversationLoading" class="palette-loading">正在搜索对话…</p>
      <p v-else-if="conversationError" class="palette-loading" role="alert">{{ conversationError }}</p>
      <p v-else-if="conversationTruncated" class="palette-loading">{{ conversationTruncationLabel }}</p>
      <p v-if="fileLoading" class="palette-loading">正在搜索工作区文件…</p>
      <p v-else-if="fileError" class="palette-loading" role="alert">{{ fileError }}</p>
      <p v-else-if="fileTruncated" class="palette-loading">{{ fileTruncationLabel }}</p>
      <div v-if="filteredGroups.length" class="palette-list">
        <template v-for="group in filteredGroups" :key="group.name">
          <div class="palette-group">{{ group.name }}</div>
          <button
            v-for="item in group.items"
            :key="item.id"
            type="button"
            class="palette-item"
            :class="{ active: flatItems[activeIndex] === item }"
            @mouseenter="activeIndex = flatItems.indexOf(item)"
            @click="run(item)"
          >
            <Icon v-if="item.icon" :name="item.icon" class="item-icon" />
            <span class="item-label">{{ item.label }}</span>
            <span v-if="item.hint" class="item-hint">{{ item.hint }}</span>
          </button>
        </template>
      </div>
      <p v-else-if="!conversationLoading && !conversationError && !conversationTruncated && !fileLoading && !fileError && !fileTruncated" class="palette-empty">没有匹配的结果</p>

      <footer class="palette-foot">
        <span><kbd>↑</kbd><kbd>↓</kbd> 选择</span>
        <span><kbd>Enter</kbd> 执行</span>
        <span><kbd>Esc</kbd> 关闭</span>
      </footer>
    </div>
  </n-modal>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import type { PaletteAction } from '@/composables/useCommandPalette'
import { useCommandPalette } from '@/composables/useCommandPalette'
import { useConversationSearch } from '@/composables/useConversationSearch'
import { useFileSearch } from '@/composables/useFileSearch'
import { useFilePreview } from '@/composables/useFilePreview'
import { dialogueDisplayTitle } from '@/composables/dialogueLabels'
import { useConversationStore } from '@/stores/conversation'
import Icon from './Icon.vue'

const props = defineProps<{ actions: PaletteAction[] }>()

const { visible, close } = useCommandPalette()
const router = useRouter()
const conversationStore = useConversationStore()
const { request: requestFilePreview } = useFilePreview()
const query = ref('')
const { results: conversationResults, loading: conversationLoading, truncated: conversationTruncated, error: conversationError } = useConversationSearch(query)
const { results: fileResults, loading: fileLoading, truncated: fileTruncated, stopReason: fileStopReason, error: fileError } = useFileSearch(query)
const conversationTruncationLabel = '结果较多，仅显示前 50 个对话。请缩小搜索范围。'
const fileTruncationLabel = computed(() => fileStopReason.value === 'visit_limit'
  ? '搜索已达到访问上限，结果可能不完整。请缩小搜索范围。'
  : '结果较多，仅显示前 50 个文件。请缩小搜索范围。')
const activeIndex = ref(0)
const inputEl = ref<HTMLInputElement>()

// 打开时聚焦输入框并重置选择
watch(visible, (v) => {
  if (v) {
    query.value = ''
    activeIndex.value = 0
    void nextTick(() => inputEl.value?.focus())
  }
})

const conversationActions = computed<PaletteAction[]>(() => conversationResults.value.map((conversation) => ({
  id: `conv:${conversation.id}`,
  label: dialogueDisplayTitle(conversation.title),
  hint: '对话',
  group: '对话',
  icon: 'chat',
  run: () => {
    conversationStore.upsertConversation(conversation)
    void router.push('/')
    void conversationStore.selectConversation(conversation.id)
  },
})))

const fileActions = computed<PaletteAction[]>(() => fileResults.value.map((file) => ({
  id: `file:${file.path}`,
  label: file.name,
  hint: file.path,
  group: '文件',
  icon: 'file-text',
  run: () => {
    void router.push('/').then(() => requestFilePreview(file.path))
  },
})))

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  const actions = props.actions.filter((action) => !q
    || action.label.toLowerCase().includes(q)
    || action.hint?.toLowerCase().includes(q)
    || action.keywords?.toLowerCase().includes(q))
  const files = q ? fileActions.value.filter((action) => action.label.toLowerCase().includes(q)
    || action.hint?.toLowerCase().includes(q)) : fileActions.value
  return [...conversationActions.value, ...files, ...actions]
})

// 保持声明顺序分组（会话在前、命令在后），空组不占位
const filteredGroups = computed(() => {
  const groups: { name: string; items: PaletteAction[] }[] = []
  for (const a of filtered.value) {
    let g = groups.find((x) => x.name === a.group)
    if (!g) {
      g = { name: a.group, items: [] }
      groups.push(g)
    }
    g.items.push(a)
  }
  return groups
})

const flatItems = computed(() => filteredGroups.value.flatMap((g) => g.items))

// 过滤后索引可能越界：钳位回首项，保证 Enter 始终有可执行目标
watch(flatItems, () => {
  if (activeIndex.value >= flatItems.value.length) activeIndex.value = 0
})

function move(delta: number) {
  const n = flatItems.value.length
  if (!n) return
  activeIndex.value = (activeIndex.value + delta + n) % n
}

function runActive() {
  const item = flatItems.value[activeIndex.value]
  if (item) run(item)
}

function run(item: PaletteAction) {
  close()
  item.run()
}
</script>

<style scoped>
.palette {
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  box-shadow: var(--w-shadow-pop);
  overflow: hidden;
}
.palette-search {
  display: flex; align-items: center; gap: var(--w-space-2);
  padding: var(--w-space-3) var(--w-space-4);
  border-bottom: 1px solid var(--w-color-border);
}
.search-icon { color: var(--w-color-text-3); font-size: 15px; }
.palette-input {
  flex: 1; border: none; outline: none; background: transparent;
  font-family: inherit; font-size: var(--w-font-size);
  color: var(--w-color-text);
}
.palette-input::placeholder { color: var(--w-color-text-3); }
.palette-kbd {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-xs);
  color: var(--w-color-text-3);
  border: 1px solid var(--w-color-border); border-radius: 4px;
  padding: 1px 5px;
}
.palette-list { max-height: 380px; overflow-y: auto; padding: var(--w-space-2); }
.palette-group {
  font-size: var(--w-font-size-sm); font-weight: var(--w-font-weight-semibold); letter-spacing: 0.06em;
  color: var(--w-color-text-3); text-transform: uppercase;
  padding: var(--w-space-2) var(--w-space-2) var(--w-space-1);
}
.palette-item {
  display: flex; align-items: center; gap: var(--w-space-2);
  width: 100%; padding: var(--w-space-2) var(--w-space-3);
  border: none; background: transparent; cursor: pointer;
  border-radius: var(--w-radius-sm);
  font-family: inherit; font-size: var(--w-font-size);
  color: var(--w-color-text-2); text-align: left;
}
.palette-item.active { background: var(--w-color-primary-soft); color: var(--w-color-selected-text); }
.item-icon { font-size: var(--w-icon-size); flex-shrink: 0; }
.item-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.item-hint { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); flex-shrink: 0; }
.palette-item.active .item-hint { color: var(--w-color-selected-text); }
.palette-loading {
  padding: var(--w-space-2) var(--w-space-4);
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
}
.palette-empty {
  padding: var(--w-space-8); text-align: center;
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
}
.palette-foot {
  display: flex; gap: var(--w-space-4);
  padding: var(--w-space-2) var(--w-space-4);
  border-top: 1px solid var(--w-color-border);
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
}
.palette-foot kbd {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-xs);
  border: 1px solid var(--w-color-border); border-radius: 4px;
  padding: 0 4px; margin-right: 2px;
}
</style>
