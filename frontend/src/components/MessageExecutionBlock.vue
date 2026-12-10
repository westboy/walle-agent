<template>
  <section class="execution-block" :class="{ 'has-rail': rail }" @keydown.esc="onEscape">
    <button
      ref="headerEl"
      type="button"
      class="execution-block-header"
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
      <slot :expanded="expanded" :toggle="toggle" />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import Icon from './Icon.vue'

const props = defineProps<{
  title: string
  expanded?: boolean
  defaultExpanded?: boolean
  rail?: boolean
}>()
const emit = defineEmits<{ (e: 'update:expanded', value: boolean): void }>()

const panelId = useId()
const headerEl = ref<HTMLButtonElement>()
const internalExpanded = ref(props.defaultExpanded ?? false)
const expanded = computed(() => props.expanded ?? internalExpanded.value)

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
</script>

<style scoped>
.execution-block { min-width: 0; }
.execution-block-header {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-height: 32px;
  padding: 0;
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.execution-block-header:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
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
