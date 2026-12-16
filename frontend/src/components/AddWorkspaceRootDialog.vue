<template>
  <div v-if="open" class="root-dialog-backdrop" role="presentation" @click.self="emit('update:open', false)">
    <section class="root-dialog" role="dialog" aria-modal="true" aria-labelledby="root-dialog-title">
      <h3 id="root-dialog-title">添加只读附加工作区</h3>
      <p>该链接指向工作区外。确认后仅允许浏览和读取真实目标目录，写入仍需单轮完全访问。</p>
      <label>
        链接路径
        <input :value="path" readonly aria-label="链接路径" />
      </label>
      <div class="root-dialog-actions">
        <button type="button" @click="emit('open-project')">在新工作区中打开</button>
        <button type="button" @click="emit('update:open', false)">取消</button>
        <button type="button" :disabled="loading" @click="emit('confirm')">添加为只读工作区</button>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
defineProps<{ open: boolean; path: string; loading?: boolean }>()
const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'confirm'): void
  (e: 'open-project'): void
}>()
</script>

<style scoped>
.root-dialog-backdrop {
  position: fixed;
  inset: 0;
  z-index: 100;
  display: grid;
  place-items: center;
  padding: var(--w-space-4);
  background: rgb(0 0 0 / .35);
}
.root-dialog {
  width: min(440px, 100%);
  display: grid;
  gap: var(--w-space-2);
  padding: var(--w-space-4);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface-1);
  color: var(--w-color-text-1);
  box-shadow: var(--w-shadow-lg);
}
.root-dialog h3, .root-dialog p { margin: 0; }
.root-dialog label { display: grid; gap: var(--w-space-1); }
.root-dialog input {
  width: 100%;
  box-sizing: border-box;
  padding: var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-1);
}
.root-dialog-actions { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
.root-dialog-actions button {
  padding: var(--w-space-1) var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-1);
  cursor: pointer;
}
</style>
