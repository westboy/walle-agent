<template>
  <div class="companion-bubble" :class="`is-${tone}`" role="status">
    <button class="companion-bubble-text" type="button" @click="emit('open')">{{ text }}</button>
    <button class="companion-bubble-close" type="button" aria-label="关闭气泡" @click="emit('close')">×</button>
  </div>
</template>

<script setup lang="ts">
const emit = defineEmits<{ open: []; close: [] }>()
withDefaults(defineProps<{ text: string; tone?: 'neutral' | 'success' | 'warning' | 'danger' }>(), {
  tone: 'neutral',
})
</script>

<style scoped>
.companion-bubble {
  display: flex;
  align-items: flex-start;
  gap: 4px;
  max-width: 100%;
  padding: 7px 8px 7px 12px;
  border: 1px solid color-mix(in srgb, var(--w-color-primary) 16%, var(--w-color-border));
  border-radius: 14px 14px 14px 4px;
  background: color-mix(in srgb, var(--w-color-surface) 94%, transparent);
  box-shadow: var(--w-shadow-composer);
  color: var(--w-color-text);
  font-size: var(--w-font-size-sm);
  line-height: 1.45;
  text-align: center;
  backdrop-filter: blur(8px);
  -webkit-app-region: no-drag;
}
.companion-bubble-text {
  flex: 1;
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  line-height: inherit;
  text-align: inherit;
  cursor: pointer;
}
.companion-bubble-close {
  flex: none;
  width: 18px;
  height: 18px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--w-color-text-3);
  font-size: 14px;
  line-height: 18px;
  cursor: pointer;
}
.companion-bubble-close:hover,
.companion-bubble-close:focus-visible {
  background: color-mix(in srgb, var(--w-color-primary) 10%, transparent);
  color: var(--w-color-text);
}
.companion-bubble.is-success { color: var(--w-color-success-text); }
.companion-bubble.is-warning { color: var(--w-color-warning-text); }
.companion-bubble.is-danger { color: var(--w-color-danger-text); }
</style>
