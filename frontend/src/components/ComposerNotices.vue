/* ComposerNotices：输入卡内顶部的状态提示条，承载错误与上下文提示，不悬浮在消息区上方。 */
<template>
  <TransitionGroup
    v-if="items.length"
    name="composer-notice"
    tag="div"
    class="composer-notices"
    role="region"
    aria-label="输入状态提示"
  >
    <article
      v-for="item in items"
      :key="item.id"
      class="composer-notice"
      :class="`is-${item.tone}`"
      :role="item.tone === 'error' ? 'alert' : 'status'"
      :data-notice-id="item.id"
    >
      <Icon class="composer-notice-icon" :name="item.tone === 'info' ? 'info' : 'alert'" />
      <p class="composer-notice-copy">
        <strong class="composer-notice-title">{{ item.title }}</strong>
        <span v-if="item.description" class="composer-notice-description">{{ item.description }}</span>
      </p>
      <button
        type="button"
        class="composer-notice-dismiss"
        :aria-label="`关闭提示：${item.title}`"
        @click="emit('dismiss', item.id)"
      >
        <Icon name="close" />
      </button>
    </article>
  </TransitionGroup>
</template>

<script setup lang="ts">
import Icon from './Icon.vue'

export interface ComposerNoticeItem {
  id: string
  tone: 'info' | 'warning' | 'error'
  title: string
  description?: string
}

defineProps<{ items: ComposerNoticeItem[] }>()
const emit = defineEmits<{ (e: 'dismiss', id: string): void }>()
</script>

<style scoped>
.composer-notices {
  display: flex;
  flex-direction: column;
  gap: var(--w-space-2);
  margin-bottom: var(--w-space-2);
}
.composer-notice {
  --notice-color: var(--w-color-info);
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  align-items: start;
  gap: var(--w-space-2);
  padding: var(--w-space-2) var(--w-space-1) var(--w-space-2) var(--w-space-3);
  border: 1px solid color-mix(in srgb, var(--notice-color) 34%, var(--w-color-border));
  border-left: 3px solid var(--notice-color);
  border-radius: var(--w-radius-sm);
  background: color-mix(in srgb, var(--notice-color) 7%, var(--w-color-surface));
  color: var(--w-color-text);
  font-size: var(--w-font-size-sm);
  line-height: 1.5;
}
.composer-notice.is-warning { --notice-color: var(--w-color-warning); }
.composer-notice.is-error { --notice-color: var(--w-color-danger); }
.composer-notice-icon {
  margin-top: 2px;
  color: var(--notice-color);
  font-size: var(--w-icon-size);
}
.composer-notice-copy {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0 var(--w-space-2);
  min-width: 0;
  margin: 0;
}
.composer-notice-title {
  color: var(--w-color-text);
  font-weight: var(--w-font-weight-semibold);
  overflow-wrap: anywhere;
}
.composer-notice-description {
  color: var(--w-color-text-2);
  overflow-wrap: anywhere;
}
.is-error .composer-notice-title { color: var(--w-color-danger-text); }
.is-warning .composer-notice-title { color: var(--w-color-warning-text); }
.composer-notice-dismiss {
  display: grid;
  place-items: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
  cursor: pointer;
}
.composer-notice-dismiss:hover,
.composer-notice-dismiss:focus-visible {
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
  outline: 1px solid var(--w-color-primary);
  outline-offset: 1px;
}

.composer-notice-enter-from,
.composer-notice-leave-to { opacity: 0; transform: translateY(-4px); }
.composer-notice-enter-active,
.composer-notice-leave-active { transition: opacity 140ms ease, transform 140ms ease; }
.composer-notice-move { transition: transform 140ms ease; }

@media (prefers-reduced-motion: reduce) {
  .composer-notice-enter-active,
  .composer-notice-leave-active,
  .composer-notice-move { transition: none; }
}
</style>
