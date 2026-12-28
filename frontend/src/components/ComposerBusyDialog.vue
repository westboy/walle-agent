/* ComposerBusyDialog：输入区阻塞等待（准备完全访问授权、推导目标完成标准）时的居中弹窗。
 * 传送门挂到 body，避免被输入区所在列的布局包含块裁切；操作完成后由调用方关闭。 */
<template>
  <Teleport to="body">
    <Transition name="composer-busy">
      <div v-if="show" class="composer-busy" data-composer-busy>
        <div
          class="composer-busy-card"
          role="dialog"
          aria-modal="true"
          :aria-labelledby="titleId"
          aria-busy="true"
        >
          <span class="composer-busy-ring"><LoadingRing /></span>
          <strong :id="titleId" class="composer-busy-title">{{ title }}</strong>
          <p v-if="description" class="composer-busy-description">{{ description }}</p>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
import { useId } from 'vue'
import LoadingRing from './LoadingRing.vue'

defineProps<{ show: boolean; title: string; description?: string }>()
const titleId = useId()
</script>

<style scoped>
.composer-busy {
  position: fixed;
  inset: 0;
  z-index: 2000;
  display: grid;
  place-items: center;
  padding: var(--w-space-6);
  background: rgba(0, 0, 0, 0.32);
}
.composer-busy-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--w-space-2);
  min-width: 240px;
  max-width: min(360px, 100%);
  padding: var(--w-space-6) var(--w-space-8);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-lg);
  background: var(--w-color-surface);
  box-shadow: var(--w-shadow-pop);
  text-align: center;
}
.composer-busy-ring {
  display: grid;
  place-items: center;
  margin-bottom: var(--w-space-1);
  color: var(--w-color-primary);
}
.composer-busy-ring :deep(.loading-ring) {
  width: 28px;
  height: 28px;
  border-width: 2.5px;
}
.composer-busy-title {
  color: var(--w-color-text);
  font-size: var(--w-font-size-lg);
  font-weight: var(--w-font-weight-semibold);
}
.composer-busy-description {
  margin: 0;
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
  line-height: var(--w-line-height);
  overflow-wrap: anywhere;
}

.composer-busy-enter-from,
.composer-busy-leave-to { opacity: 0; }
/* 进入延迟 140ms：操作很快完成时弹窗不闪烁，慢操作才真正显形。 */
.composer-busy-enter-active { transition: opacity 140ms ease 140ms; }
.composer-busy-leave-active { transition: opacity 140ms ease; }
.composer-busy-enter-from .composer-busy-card,
.composer-busy-leave-to .composer-busy-card { transform: translateY(6px) scale(0.98); }
.composer-busy-enter-active .composer-busy-card { transition: transform 140ms ease 140ms; }
.composer-busy-leave-active .composer-busy-card { transition: transform 140ms ease; }

@media (prefers-reduced-motion: reduce) {
  .composer-busy-enter-active,
  .composer-busy-leave-active,
  .composer-busy-enter-active .composer-busy-card,
  .composer-busy-leave-active .composer-busy-card { transition: none; }
}
</style>
