/* MessageOutputs：助手消息中的生成文件与固定产物版本卡片。 */
<template>
  <div v-if="error" class="message-outputs-error" role="alert">
    <Icon name="alert" />
    <span>未能读取本次生成的文件。</span>
    <button type="button" @click="emit('retry')">重试</button>
  </div>
  <ul v-else-if="items.length" class="message-outputs" aria-label="本次生成的文件">
    <li v-for="item in items" :key="item.id">
      <button
        v-if="item.kind === 'artifact' || !item.outsideWorkspace"
        type="button"
        class="message-output"
        :aria-label="openLabel(item)"
        @click="open(item)"
      >
        <span class="output-icon"><Icon :name="item.icon" /></span>
        <span class="output-main">
          <span class="output-title" :title="item.title">{{ item.title }}</span>
          <span class="output-meta">{{ metaLabel(item) }}</span>
        </span>
        <Icon name="chevron-right" class="output-open" />
      </button>
      <div v-else class="message-output is-disabled" title="项目外文件无法从右侧工作区打开">
        <span class="output-icon"><Icon :name="item.icon" /></span>
        <span class="output-main">
          <span class="output-title" :title="item.title">{{ item.title }}</span>
          <span class="output-meta">{{ metaLabel(item) }}</span>
        </span>
        <span class="output-note">项目外文件</span>
      </div>
    </li>
  </ul>
</template>

<script setup lang="ts">
import { useWorkspaceStore } from '@/stores/workspace'
import type { MessageOutputItem } from '@/composables/messageOutputs'
import Icon from './Icon.vue'

defineProps<{ items: MessageOutputItem[]; error?: string }>()
const emit = defineEmits<{ (e: 'retry'): void }>()
const workspaceStore = useWorkspaceStore()

function metaLabel(item: MessageOutputItem): string {
  const version = item.kind === 'artifact' ? ` · v${item.version}` : ''
  return `${item.label}${version} · ${item.timeLabel}`
}

function openLabel(item: MessageOutputItem): string {
  const version = item.kind === 'artifact' ? `，版本 ${item.version}` : ''
  return `打开${item.kind === 'artifact' ? '产物' : '文件'}：${item.title}，${item.label}${version}`
}

function open(item: MessageOutputItem): void {
  if (item.kind === 'artifact') {
    workspaceStore.openArtifact(item.artifactId, item.version, item.title, item.label)
  } else if (!item.outsideWorkspace) {
    workspaceStore.openFile(item.path)
  }
}
</script>

<style scoped>
.message-outputs { display: grid; gap: var(--w-space-2); list-style: none; margin: var(--w-space-3) 0 0; padding: 0; }
.message-output {
  display: flex;
  align-items: center;
  gap: var(--w-space-3);
  width: 100%;
  min-height: 56px;
  padding: var(--w-space-3);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: border-color 0.15s ease, background-color 0.15s ease;
}
.message-output:hover { border-color: var(--w-color-primary); background: var(--w-color-primary-soft); }
.message-output:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
.output-icon {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  border-radius: var(--w-radius-sm);
  background: var(--w-color-primary-soft);
  color: var(--w-color-primary);
  font-size: 18px;
}
.output-main { display: flex; flex: 1; min-width: 0; flex-direction: column; gap: 2px; }
.output-title { overflow: hidden; color: var(--w-color-text); font-size: var(--w-font-size); font-weight: 600; text-overflow: ellipsis; white-space: nowrap; }
.output-meta { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.output-open { color: var(--w-color-text-3); font-size: 16px; }
.message-output:hover .output-open { color: var(--w-color-primary); }
.message-output.is-disabled { cursor: default; }
.is-disabled .output-icon { background: var(--w-color-surface-2); color: var(--w-color-text-3); }
.output-note { flex-shrink: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.message-outputs-error { display: flex; align-items: center; gap: var(--w-space-2); margin-top: var(--w-space-3); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.message-outputs-error button { padding: 2px 4px; border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-primary); font: inherit; cursor: pointer; }
.message-outputs-error button:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
</style>
