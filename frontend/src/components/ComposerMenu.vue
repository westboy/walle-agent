/* ComposerMenu：输入区通用弹出菜单（快捷操作和审批选择）。
 * 触发器为图标按钮（可带文字），菜单项 = 图标 + 标签 + 可选说明/悬停提示 + 右侧快捷键/选中态，
 * 参考成熟桌面 Agent 的单卡片输入区交互：入口收敛进菜单，底栏只留必要控件。
 * 菜单为锚点内绝对定位面板（向上展开）：点击项 emit select 后收起；
 * 点击面板外 / Esc 收起。不用 n-popover——其 clickoutside 指令无法忽略触发器，
 * 与手动 show 切换叠加会出现「再点触发器关不掉」。 */
<template>
  <div class="cmenu-anchor" ref="rootEl">
    <button
      ref="triggerEl"
      type="button"
      class="cmenu-trigger"
      :class="[{ active: show }, triggerClass]"
      :disabled="disabled"
      :title="title"
      :aria-label="title"
      :aria-expanded="show"
      @click="toggle"
    >
      <Icon :name="icon" class="trigger-icon" />
      <span v-if="label" class="trigger-label">{{ label }}</span>
      <Icon v-if="caret" name="chevron-down" class="trigger-caret" />
    </button>
    <div v-if="show" class="cmenu-panel">
      <template v-for="(item, i) in items" :key="item.key">
        <div v-if="item.section && item.section !== items[i - 1]?.section" class="cmenu-section">{{ item.section }}</div>
        <button
          type="button"
          class="cmenu-item"
          :class="{ active: item.active, disabled: item.disabled }"
          :aria-pressed="item.active"
          :title="item.title || item.desc"
          :disabled="item.disabled"
          @click="pick(item)"
        >
          <Icon :name="item.icon" class="cmenu-icon" />
          <span class="cmenu-text">
            <span class="cmenu-label">{{ item.label }}</span>
            <span v-if="item.desc" class="cmenu-desc">{{ item.desc }}</span>
          </span>
          <kbd v-if="item.shortcut" class="cmenu-kbd">{{ item.shortcut }}</kbd>
          <Icon v-else-if="item.active" name="check" class="cmenu-check" />
        </button>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import Icon from './Icon.vue'

export interface ComposerMenuItem {
  key: string
  icon: string
  label: string
  desc?: string
  title?: string
  shortcut?: string
  active?: boolean
  disabled?: boolean
  /** 分组标题：与上一项不同时在菜单内渲染分组标签。 */
  section?: string
}

const props = defineProps<{
  icon: string
  label?: string
  title?: string
  caret?: boolean
  disabled?: boolean
  triggerClass?: string
  items: ComposerMenuItem[]
}>()
const emit = defineEmits<{
  (e: 'select', key: string): void
  (e: 'open'): void
}>()

const show = ref(false)
const rootEl = ref<HTMLElement>()
const triggerEl = ref<HTMLButtonElement>()

// 面板打开期间监听外部点击和 Esc，菜单项沿用原生按钮的键盘行为。
watch(show, (visible) => {
  if (visible) {
    document.addEventListener('mousedown', onDocMouseDown, true)
    document.addEventListener('keydown', onDocKeydown, true)
  } else {
    removeDocumentListeners()
  }
})
watch(() => props.disabled, (disabled) => {
  if (disabled) show.value = false
})
onBeforeUnmount(removeDocumentListeners)

function removeDocumentListeners() {
  document.removeEventListener('mousedown', onDocMouseDown, true)
  document.removeEventListener('keydown', onDocKeydown, true)
}

function onDocMouseDown(e: MouseEvent) {
  if (!rootEl.value?.contains(e.target as Node)) show.value = false
}
function onDocKeydown(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  if (rootEl.value?.contains(e.target as Node)) triggerEl.value?.focus()
  show.value = false
}

function toggle() {
  const next = !show.value
  show.value = next
  if (next) emit('open')
}

function pick(item: ComposerMenuItem) {
  if (props.disabled || item.disabled) return
  show.value = false
  triggerEl.value?.focus()
  emit('select', item.key)
}
</script>

<style scoped>
.cmenu-anchor { position: relative; display: inline-flex; flex-shrink: 0; }
.cmenu-trigger {
  display: inline-flex; align-items: center; gap: var(--w-space-1);
  border: none; background: transparent; cursor: pointer;
  font-family: inherit; font-size: var(--w-font-size-sm);
  color: var(--w-color-text-2);
  padding: var(--w-space-1) var(--w-space-2);
  border-radius: var(--w-radius-sm);
  transition: color 0.15s ease, background 0.15s ease;
}
.cmenu-trigger:hover:not(:disabled) { color: var(--w-color-text); background: var(--w-color-surface-2); }
.cmenu-trigger.active { color: var(--w-color-selected-text); background: var(--w-color-primary-soft); }
.cmenu-trigger:disabled { opacity: 0.5; cursor: not-allowed; }
.trigger-icon { font-size: var(--w-icon-size); }
.trigger-label { font-weight: var(--w-font-weight-medium); }
.trigger-caret { font-size: var(--w-font-size-xs); }

/* 面板：向上展开，锚点左对齐 */
.cmenu-panel {
  position: absolute; bottom: calc(100% + 6px); left: 0; z-index: 20;
  min-width: 248px; max-width: 360px;
  padding: var(--w-space-1);
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  box-shadow: var(--w-shadow-pop);
}
.cmenu-item {
  display: flex; align-items: center; gap: var(--w-space-2);
  width: 100%; padding: var(--w-space-2);
  border: none; background: transparent; cursor: pointer;
  border-radius: var(--w-radius-sm);
  font-family: inherit; text-align: left;
  color: var(--w-color-text-2);
  transition: background 0.12s ease, color 0.12s ease;
}
.cmenu-item:hover:not(:disabled) { background: var(--w-color-surface-2); color: var(--w-color-text); }
.cmenu-item.active { color: var(--w-color-selected-text); }
.cmenu-item.disabled { opacity: 0.5; cursor: not-allowed; }
.cmenu-icon { font-size: var(--w-icon-size); flex-shrink: 0; }
.cmenu-text { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 1px; }
.cmenu-label { font-size: var(--w-font-size); font-weight: var(--w-font-weight-semibold); }
.cmenu-item.active .cmenu-label { color: var(--w-color-selected-text); }
.cmenu-desc {
  font-size: var(--w-font-size-sm); color: var(--w-color-text-3);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.cmenu-kbd {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-xs);
  color: var(--w-color-text-3);
  border: 1px solid var(--w-color-border); border-radius: 4px;
  padding: 1px 5px; flex-shrink: 0;
}
.cmenu-check { font-size: var(--w-font-size-sm); color: var(--w-color-primary); flex-shrink: 0; }
/* 分组标题：任务入口 / 工作区分区 */
.cmenu-section {
  display: flex; align-items: center; gap: var(--w-space-2);
  font-size: var(--w-font-size-sm); font-weight: var(--w-font-weight-semibold); letter-spacing: 0.06em;
  color: var(--w-color-text-3);
  padding: var(--w-space-2) var(--w-space-2) var(--w-space-1);
}
.cmenu-section:not(:first-child) {
  margin-top: var(--w-space-1);
  border-top: 1px solid var(--w-color-border);
}
</style>
