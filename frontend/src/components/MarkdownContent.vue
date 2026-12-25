/* MarkdownContent：统一安全 Markdown 渲染入口，并在 DOM 更新后渲染 Mermaid。 */
<template>
  <component :is="as" ref="body" class="markdown-body" :innerHTML="html" />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { hydrateMermaid } from '@/composables/mermaid'
import { renderMarkdown } from '@/composables/useMarkdown'

const props = withDefaults(defineProps<{
  source: string
  sourceType?: 'chat' | 'file'
  as?: string
}>(), {
  sourceType: 'chat',
  as: 'div',
})

const body = ref<HTMLElement | null>(null)
const html = computed(() => renderMarkdown(props.source ?? '', props.sourceType))
let renderTimer: number | undefined

function scheduleMermaidRender(): void {
  if (renderTimer !== undefined) window.clearTimeout(renderTimer)
  renderTimer = window.setTimeout(() => {
    renderTimer = undefined
    if (body.value) hydrateMermaid(body.value)
  }, 180)
}

watch(html, scheduleMermaidRender, { flush: 'post' })
onMounted(scheduleMermaidRender)
onBeforeUnmount(() => {
  if (renderTimer !== undefined) window.clearTimeout(renderTimer)
})

defineExpose({ body })
</script>
