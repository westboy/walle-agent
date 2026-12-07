<template>
  <n-popover :show="open" trigger="manual" placement="top" :content-style="{ padding: '0' }" @clickoutside="close">
    <template #trigger>
      <button ref="trigger" type="button" class="run-metrics"
        :aria-label="scope + ' ' + label + ' ' + value" :aria-expanded="open" :aria-controls="open ? detailsId : undefined"
        @mouseenter="show" @mouseleave="scheduleClose" @focus="focusTrigger" @blur="blur" @click="activate">
        <span class="run-metric">
          <Icon v-if="icon" :name="icon" />
          <span v-if="shortLabel !== ''">{{ shortLabel ?? label }}</span>
          <span class="metric-value">{{ value }}</span>
        </span>
      </button>
    </template>
    <section :id="detailsId" ref="details" class="metric-details" :aria-label="scope + ' ' + label" tabindex="-1"
      @mouseenter="show" @mouseleave="scheduleClose" @focus="show" @blur="blur">
      <p class="metrics-scope">{{ scope }}</p>
      <dl>
        <dt>{{ label }} <span class="metric-value">{{ value }}</span></dt>
        <dd>{{ definition }}</dd>
        <dd v-for="line in breakdown" :key="line" class="metric-breakdown">{{ line }}</dd>
      </dl>
    </section>
  </n-popover>
</template>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import Icon from './Icon.vue'

const props = defineProps<{
  open: boolean
  label: string
  shortLabel?: string
  value: string
  definition: string
  breakdown?: string[]
  icon?: string
  scope: string
}>()
const emit = defineEmits<{ (e: 'update:open', value: boolean): void }>()
const trigger = ref<HTMLButtonElement>()
const details = ref<HTMLElement>()
const detailsId = useId()
let closeTimer: number | undefined
let restoringFocus = false

function clearTimer(): void {
  if (closeTimer === undefined) return
  window.clearTimeout(closeTimer)
  closeTimer = undefined
}

function show(): void {
  clearTimer()
  emit('update:open', true)
}

function close(): void {
  clearTimer()
  emit('update:open', false)
}

function isWithin(target: EventTarget | null): boolean {
  return target === trigger.value || !!(target && details.value?.contains(target as Node))
}

function scheduleClose(): void {
  if (isWithin(document.activeElement)) return
  clearTimer()
  closeTimer = window.setTimeout(close, 160)
}

function focusTrigger(): void {
  if (!restoringFocus) show()
}

function blur(event: FocusEvent): void {
  if (!isWithin(event.relatedTarget)) close()
}

async function activate(): Promise<void> {
  show()
  await nextTick()
  if (props.open) details.value?.focus()
}

function dismiss(event: KeyboardEvent): void {
  if (event.key !== 'Escape') return
  if (details.value?.contains(document.activeElement)) {
    restoringFocus = true
    trigger.value?.focus()
    restoringFocus = false
  }
  close()
}

watch(() => props.open, (open, _, onCleanup) => {
  if (!open) return
  document.addEventListener('keydown', dismiss)
  onCleanup(() => document.removeEventListener('keydown', dismiss))
})
onBeforeUnmount(clearTimer)
</script>

<style scoped>
.metric-details {
  width: min(300px, calc(100vw - var(--w-space-8)));
  max-height: min(320px, 55vh);
  overflow: auto;
  padding: var(--w-space-3);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  line-height: 1.5;
}
.metrics-scope { margin: 0 0 var(--w-space-2); }
.metric-details dl { margin: 0; }
.metric-details dt {
  display: flex; justify-content: space-between; gap: var(--w-space-2); color: var(--w-color-text); font-weight: 600;
}
.metric-details dd { margin: var(--w-space-1) 0 0; }
.metric-breakdown { font-variant-numeric: tabular-nums; }
.metric-value { font-family: var(--w-font-mono); font-variant-numeric: tabular-nums; }
</style>
