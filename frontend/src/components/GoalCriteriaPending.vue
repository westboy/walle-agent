<template>
  <section class="goal-criteria-pending" role="status" aria-live="polite" aria-atomic="true">
    <div class="goal-criteria-pending-mark" aria-hidden="true">
      <LoadingRing />
    </div>
    <div class="goal-criteria-pending-copy">
      <strong>正在推导完成标准…</strong>
      <p>walle 正在分析目标并整理可客观验收的完成条件，请稍候。</p>
    </div>
  </section>
</template>

<script setup lang="ts">
import LoadingRing from './LoadingRing.vue'
</script>

<style scoped>
.goal-criteria-pending {
  display: flex;
  align-items: center;
  gap: var(--w-space-4);
  width: min(100%, 460px);
  padding: var(--w-space-6);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-lg);
  background: var(--w-color-surface);
  box-shadow: var(--w-shadow-composer);
}
.goal-criteria-pending-mark {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 40px;
  height: 40px;
  border-radius: 50%;
  background: var(--w-color-primary-soft);
  color: var(--w-color-primary);
}
.goal-criteria-pending-mark :deep(.loading-ring) {
  width: 18px;
  height: 18px;
  border-width: 2px;
}
.goal-criteria-pending-copy { min-width: 0; }
.goal-criteria-pending-copy strong {
  display: block;
  color: var(--w-color-text);
  font-size: var(--w-font-size-lg);
  font-weight: var(--w-font-weight-semibold);
}
.goal-criteria-pending-copy p {
  margin-top: var(--w-space-1);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
}
@container (max-width: 520px) {
  .goal-criteria-pending {
    align-items: flex-start;
    padding: var(--w-space-4);
  }
}
</style>
