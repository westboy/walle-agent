<template>
  <section class="execution-block" :class="{ 'has-rail': rail }" @keydown.esc="onEscape">
    <button
      ref="headerEl"
      type="button"
      class="execution-block-header"
      :title="title"
      :aria-expanded="expanded"
      :aria-controls="panelId"
      @click="toggle"
    >
      <span class="disclosure-slot">
        <Icon :name="expanded ? 'chevron-down' : 'chevron-right'" />
      </span>
      <span class="block-title">{{ title }}</span>
    </button>
    <div v-if="expanded" :id="panelId" class="execution-block-body">
      <div ref="scrollEl" class="execution-block-scroll" @scroll="onScroll" @click="onContentClick">
        <slot :expanded="expanded" :toggle="toggle" />
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref, useId, watch } from 'vue'
import { createScrollTail } from '@/composables/scrollTail'
import Icon from './Icon.vue'

const props = defineProps<{
  title: string
  expanded?: boolean
  defaultExpanded?: boolean
  rail?: boolean
  contentRevision?: string
}>()
const emit = defineEmits<{ (e: 'update:expanded', value: boolean): void }>()

const panelId = useId()
const headerEl = ref<HTMLButtonElement>()
const scrollEl = ref<HTMLElement>()
const internalExpanded = ref(props.defaultExpanded ?? false)
const expanded = computed(() => props.expanded ?? internalExpanded.value)
const scrollTail = createScrollTail()

watch(() => props.defaultExpanded, (value) => {
  if (props.expanded === undefined) internalExpanded.value = value ?? false
})

function setExpanded(value: boolean): void {
  if (props.expanded !== undefined) emit('update:expanded', value)
  else internalExpanded.value = value
}

function toggle(): void {
  setExpanded(!expanded.value)
}

function onEscape(event: KeyboardEvent): void {
  if (!expanded.value) return
  event.stopPropagation()
  setExpanded(false)
  headerEl.value?.focus()
}

function scrollToLatest(): void {
  const el = scrollEl.value
  if (!el) return
  const top = scrollTail.targetScrollTop(el.scrollHeight)
  if (top !== undefined) el.scrollTop = top
}

function onScroll(): void {
  const el = scrollEl.value
  if (el) scrollTail.sync(el.scrollTop, el.clientHeight, el.scrollHeight)
}

// 点开块内详情后按更新后的真实位置重新判定跟随：内容变长就停下来，让用户看完所点的内容。
function onContentClick(): void {
  void nextTick(() => onScroll())
}

// 展开和执行块内容追加（新步骤、思考增长）时停在最新步骤；用户上翻后不再拉回。
watch(expanded, (value) => {
  if (!value) return
  scrollTail.reset()
  scrollToLatest()
}, { flush: 'post' })

watch(() => props.contentRevision, () => {
  if (expanded.value) scrollToLatest()
}, { flush: 'post' })

onMounted(() => {
  if (expanded.value) scrollTail.reset()
  scrollToLatest()
})
</script>

<style scoped>
.execution-block { min-width: 0; }
.execution-block-header {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-height: 32px;
  padding: var(--w-space-1) var(--w-space-2);
  margin-inline: calc(0px - var(--w-space-2));
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background 0.15s ease, color 0.15s ease;
}
.execution-block-header:hover { background: var(--w-color-surface-2); color: var(--w-color-text); }
.execution-block-header:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
.disclosure-slot {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  flex-shrink: 0;
  font-size: 14px;
}
.block-title { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--w-font-size-sm); font-weight: 600; letter-spacing: 0.01em; }
.execution-block-body { margin-left: var(--w-space-6); }
.execution-block-scroll {
  max-height: min(360px, 50vh);
  overflow-y: auto;
  scrollbar-gutter: stable;
}
.execution-block.has-rail .execution-block-body { position: relative; }
.execution-block.has-rail .execution-block-body::before {
  content: '';
  position: absolute;
  left: -14px;
  top: 8px;
  bottom: 8px;
  border-left: 1px dashed var(--w-color-border);
  pointer-events: none;
}
.execution-block.has-rail .execution-block-body > * { position: relative; }
</style>
