<template>
  <div class="media-preview">
    <div class="media-toolbar" role="toolbar" aria-label="图片缩放">
      <button type="button" class="media-button" aria-label="缩小图片" :disabled="!loaded || failed" @click="zoomOut">−</button>
      <span class="zoom-label">{{ actualSize ? `${Math.round(zoom * 100)}%` : '适应窗口' }}</span>
      <button type="button" class="media-button" aria-label="放大图片" :disabled="!loaded || failed" @click="zoomIn">+</button>
      <button type="button" class="media-button media-button-wide" :class="{ active: !actualSize }" @click="fit">适应</button>
      <button type="button" class="media-button media-button-wide" :class="{ active: actualSize && zoom === 1 }" :disabled="!loaded || failed" @click="original">原始大小</button>
    </div>
    <div class="media-stage" :class="{ 'is-actual': actualSize }" :aria-busy="!loaded && !failed">
      <div v-if="failed" class="media-state media-error" role="alert">
        <p>图片无法解码或已被损坏。</p>
        <button type="button" class="media-button" @click="retry">重试</button>
      </div>
      <template v-else>
        <img
          :key="imageVersion"
          class="media-image"
          :class="{ 'actual-size': actualSize }"
          :src="src"
          :alt="name"
          :style="imageStyle"
          draggable="false"
          @load="onLoad"
          @error="failed = true"
        />
        <div v-if="!loaded" class="media-state media-loading">正在加载图片…</div>
      </template>
    </div>
    <p v-if="dimensions" class="media-meta">{{ dimensions }}<span v-if="contentType"> · {{ contentType }}</span></p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'

const props = defineProps<{ src: string; name: string; contentType?: string }>()
const loaded = ref(false)
const failed = ref(false)
const naturalWidth = ref(0)
const naturalHeight = ref(0)
const zoom = ref(1)
const actualSize = ref(false)
const imageVersion = ref(0)

const dimensions = computed(() => naturalWidth.value > 0 && naturalHeight.value > 0
  ? `${naturalWidth.value} × ${naturalHeight.value}`
  : '')
const imageStyle = computed(() => {
  if (!actualSize.value) return { maxWidth: '100%', maxHeight: '65vh', width: 'auto', height: 'auto' }
  return {
    width: naturalWidth.value ? `${Math.round(naturalWidth.value * zoom.value)}px` : 'auto',
    height: naturalHeight.value ? `${Math.round(naturalHeight.value * zoom.value)}px` : 'auto',
    maxWidth: 'none',
    maxHeight: 'none',
  }
})

watch(() => props.src, () => {
  loaded.value = false
  failed.value = false
  naturalWidth.value = 0
  naturalHeight.value = 0
  zoom.value = 1
  actualSize.value = false
})

function onLoad(event: Event): void {
  const image = event.currentTarget as HTMLImageElement
  naturalWidth.value = image.naturalWidth
  naturalHeight.value = image.naturalHeight
  loaded.value = true
  failed.value = false
}

function zoomOut(): void {
  actualSize.value = true
  zoom.value = Math.max(0.1, Math.round((zoom.value - 0.25) * 100) / 100)
}

function zoomIn(): void {
  actualSize.value = true
  zoom.value = Math.min(8, Math.round((zoom.value + 0.25) * 100) / 100)
}

function fit(): void {
  actualSize.value = false
  zoom.value = 1
}

function original(): void {
  actualSize.value = true
  zoom.value = 1
}

function retry(): void {
  imageVersion.value += 1
  loaded.value = false
  failed.value = false
}
</script>

<style scoped>
.media-preview { display: flex; flex-direction: column; gap: var(--w-space-3); min-width: 0; }
.media-toolbar {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 2px;
  width: fit-content;
  max-width: 100%;
  margin: 0 auto;
  padding: 2px;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: transparent;
  flex-wrap: wrap;
}
.media-button {
  min-width: 28px;
  height: 26px;
  padding: 0 var(--w-space-2);
  border: 0;
  border-radius: calc(var(--w-radius-sm) - 2px);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  font-size: var(--w-font-size-xs);
  cursor: pointer;
}
.media-button:hover:not(:disabled), .media-button.active { background: var(--w-workspace-active-bg); color: var(--w-color-selected-text); }
.media-button:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
.media-button:disabled { opacity: .5; cursor: default; }
.media-button-wide { padding-inline: var(--w-space-2); }
.zoom-label { min-width: 58px; padding: 0 var(--w-space-1); color: var(--w-color-text-3); font-size: var(--w-font-size-xs); text-align: center; font-variant-numeric: tabular-nums; }
.media-stage {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 240px;
  overflow: auto;
  scrollbar-width: thin;
  scrollbar-color: var(--w-scrollbar-thumb) transparent;
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background-color: var(--w-color-surface-2);
  background-image:
    linear-gradient(45deg, color-mix(in srgb, var(--w-color-text) 6%, transparent) 25%, transparent 25%),
    linear-gradient(-45deg, color-mix(in srgb, var(--w-color-text) 6%, transparent) 25%, transparent 25%),
    linear-gradient(45deg, transparent 75%, color-mix(in srgb, var(--w-color-text) 6%, transparent) 75%),
    linear-gradient(-45deg, transparent 75%, color-mix(in srgb, var(--w-color-text) 6%, transparent) 75%);
  background-position: 0 0, 0 8px, 8px -8px, -8px 0;
  background-size: 16px 16px;
}
.media-image { display: block; margin: auto; object-fit: contain; }
.media-stage.is-actual { display: block; }
.media-stage.is-actual .media-image { margin: 0; }
.media-state { padding: var(--w-space-6); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); text-align: center; }
.media-state p { margin: 0 0 var(--w-space-2); }
.media-loading { position: absolute; inset: 0; display: grid; place-items: center; background: var(--w-color-surface-2); }
.media-error { color: var(--w-color-danger-text); }
.media-meta { margin: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); text-align: center; font-variant-numeric: tabular-nums; }
</style>
