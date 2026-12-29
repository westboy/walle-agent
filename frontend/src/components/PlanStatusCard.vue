<template>
  <aside class="plan-status-card" :class="`is-${status.tone}`" aria-label="计划执行状态">
    <div class="plan-status-main">
      <Icon :name="status.active ? 'refresh' : status.tone === 'error' ? 'alert' : 'clock'" :class="{ spinning: status.active }" />
      <div class="plan-status-copy">
        <div class="plan-status-heading">
          <strong role="status" aria-live="polite" aria-atomic="true">{{ status.label }}</strong>
          <span v-if="elapsed" class="plan-status-elapsed" aria-hidden="true">已用时 {{ elapsed }}</span>
        </div>
        <p v-if="status.detail">{{ status.detail }}</p>
      </div>
    </div>
    <button v-if="status.canView" type="button" class="plan-status-view" @click="emit('view')">查看计划</button>
  </aside>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { formatPlanElapsed, type PlanStatusPresentation } from '@/composables/planPresentation'
import Icon from './Icon.vue'

const props = defineProps<{ status: PlanStatusPresentation }>()
const emit = defineEmits<{ (e: 'view'): void }>()
const now = ref(Date.now())
let timer: ReturnType<typeof setInterval> | undefined

const elapsed = computed(() => formatPlanElapsed(props.status.startedAt, now.value))

function syncTimer(): void {
  if (timer !== undefined) {
    clearInterval(timer)
    timer = undefined
  }
  if (!props.status.active || props.status.startedAt === undefined) return
  now.value = Date.now()
  timer = setInterval(() => { now.value = Date.now() }, 1_000)
}

watch(() => [props.status.active, props.status.startedAt] as const, syncTimer, { immediate: true })
onBeforeUnmount(() => {
  if (timer !== undefined) clearInterval(timer)
})
</script>

<style scoped>
.plan-status-card {
  display: flex;
  align-items: center;
  gap: var(--w-space-2) var(--w-space-3);
  width: fit-content;
  max-width: min(100%, var(--w-chat-content-width));
  min-width: 0;
  margin: 0 auto var(--w-space-2);
  padding: var(--w-space-2) var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.plan-status-card.is-error { border-color: var(--w-color-danger); color: var(--w-color-danger-text); }
.plan-status-card.is-warning { border-color: var(--w-color-warning); color: var(--w-color-warning-text); }
.plan-status-main { display: flex; align-items: center; gap: var(--w-space-2); flex: 1; min-width: 0; }
.plan-status-main > .w-icon { flex-shrink: 0; color: var(--w-color-primary); }
.is-error .plan-status-main > .w-icon { color: var(--w-color-danger-text); }
.is-warning .plan-status-main > .w-icon { color: var(--w-color-warning-text); }
.plan-status-copy { display: flex; align-items: baseline; flex-wrap: wrap; gap: var(--w-space-1) var(--w-space-2); min-width: 0; }
.plan-status-heading { display: inline-flex; flex-wrap: wrap; align-items: baseline; gap: var(--w-space-1) var(--w-space-2); }
.plan-status-heading strong { color: var(--w-color-text); font-weight: var(--w-font-weight-medium); }
.plan-status-elapsed { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); font-variant-numeric: tabular-nums; }
.plan-status-copy p { margin: 0; overflow-wrap: anywhere; }
.plan-status-view {
  flex-shrink: 0;
  min-height: 24px;
  padding: 0 var(--w-space-1);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-link);
  font: inherit;
  cursor: pointer;
}
.plan-status-view:hover { background: var(--w-color-border); color: var(--w-color-primary); }
.plan-status-view:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.spinning { animation: plan-status-spin 1.4s linear infinite; }
@keyframes plan-status-spin { to { transform: rotate(360deg); } }
@media (max-width: 640px) {
  .plan-status-card { align-items: flex-start; flex-wrap: wrap; }
  .plan-status-view { margin-inline-start: auto; }
}
@media (prefers-reduced-motion: reduce) {
  .spinning { animation: none; }
}
</style>
