<template>
  <section class="browser-new-tab" aria-label="新标签页">
    <div class="browser-new-tab-content">
      <span class="browser-new-tab-mark" aria-hidden="true">
        <Icon name="globe" />
      </span>
      <h1>新建网页</h1>
      <p>输入网址，在右侧开始浏览。</p>
      <form class="browser-new-tab-form" @submit.prevent="submit">
        <input
          v-model="address"
          type="text"
          inputmode="url"
          autocomplete="off"
          spellcheck="false"
          aria-label="新标签页地址"
          placeholder="例如 example.com"
          @keydown.esc="address = ''"
        >
        <button type="submit" class="browser-new-tab-submit" :disabled="busy || !address.trim()">打开</button>
      </form>
    </div>
  </section>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import Icon from './Icon.vue'

withDefaults(defineProps<{ busy?: boolean }>(), { busy: false })
const emit = defineEmits<{ (e: 'open', url: string): void }>()
const address = ref('')

function submit(): void {
  const value = address.value.trim()
  if (!value) return
  emit('open', value)
}
</script>

<style scoped>
.browser-new-tab { display: flex; flex: 1; min-width: 0; min-height: 0; align-items: center; justify-content: center; padding: var(--w-space-6); background: var(--w-color-surface); color: var(--w-color-text); }
.browser-new-tab-content { width: min(100%, 420px); text-align: center; }
.browser-new-tab-mark { display: inline-grid; place-items: center; width: 52px; height: 52px; margin-bottom: var(--w-space-3); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-lg); background: var(--w-color-surface-2); color: var(--w-color-primary); font-size: 26px; }
.browser-new-tab h1 { margin: 0 0 var(--w-space-1); font-size: var(--w-font-size-lg); font-weight: 600; }
.browser-new-tab p { margin: 0 0 var(--w-space-4); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.browser-new-tab-form { display: flex; gap: var(--w-space-2); }
.browser-new-tab-form input { flex: 1; min-width: 0; height: 34px; padding: 0 var(--w-space-3); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); outline: none; background: var(--w-color-surface-2); color: var(--w-color-text); font: inherit; font-size: var(--w-font-size-sm); }
.browser-new-tab-form input:focus { border-color: var(--w-color-primary); }
.browser-new-tab-submit { flex-shrink: 0; padding: 0 var(--w-space-3); border: 1px solid var(--w-color-primary); border-radius: var(--w-radius-sm); background: var(--w-color-primary); color: var(--w-color-on-primary); font: inherit; font-size: var(--w-font-size-sm); cursor: pointer; }
.browser-new-tab-submit:disabled { cursor: default; opacity: .45; }
.browser-new-tab-form input:focus-visible, .browser-new-tab-submit:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
</style>
