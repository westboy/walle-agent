/* MarkdownContent：统一安全 Markdown 渲染入口，并在 DOM 更新后渲染 Mermaid。 */
<template>
  <component
    :is="as"
    ref="body"
    v-bind="$attrs"
    class="markdown-body"
    :innerHTML="html"
    @click="onClick"
    @auxclick="onAuxClick"
    @contextmenu="onContextMenu"
  />
  <Teleport to="body">
    <div
      v-if="linkMenuOpen"
      ref="linkMenuRoot"
      class="markdown-link-menu"
      role="menu"
      aria-label="链接操作"
      :style="{ left: `${linkMenuX}px`, top: `${linkMenuY}px` }"
      @contextmenu.prevent
      @mousedown.prevent
    >
      <button
        v-if="canOpenInWorkspace"
        type="button"
        role="menuitem"
        class="markdown-link-menu-item"
        @click="openMenuLink"
      >
        <Icon name="globe" class="markdown-link-menu-icon" />
        <span>在右侧打开</span>
      </button>
      <button
        v-if="linkMenuTarget?.kind !== 'unsafe'"
        type="button"
        role="menuitem"
        class="markdown-link-menu-item"
        @click="openMenuLinkInSystem"
      >
        <Icon name="external" class="markdown-link-menu-icon" />
        <span>{{ linkTarget === 'workspace' && linkMenuTarget?.kind === 'external' ? '在系统浏览器打开' : '打开链接' }}</span>
      </button>
      <button type="button" role="menuitem" class="markdown-link-menu-item" @click="copyMenuLink">
        <Icon name="copy" class="markdown-link-menu-icon" />
        <span>复制链接</span>
      </button>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { Browser } from '@/api'
import { hydrateMermaid } from '@/composables/mermaid'
import { classifyMarkdownLink, type MarkdownLinkTarget } from '@/composables/markdownLinks'
import { isLoginAuthorizationURL, openChatWebLink } from '@/composables/chatWebLinks'
import { renderMarkdown } from '@/composables/useMarkdown'
import { renderMarkdownCached } from '@/composables/markdownRenderCache'
import Icon from './Icon.vue'

defineOptions({ inheritAttrs: false })

const props = withDefaults(defineProps<{
  source: string
  sourceType?: 'chat' | 'file'
  as?: string
  cacheable?: boolean
  linkTarget?: 'system' | 'workspace'
}>(), {
  sourceType: 'chat',
  as: 'div',
  cacheable: true,
  linkTarget: 'system',
})
const emit = defineEmits<{
  (e: 'link-click', href: string): void
}>()

let message: ReturnType<typeof useMessage> | undefined
try {
  message = useMessage()
} catch {
  // 隔离预览与测试可能没有 Message Provider；链接安全行为不依赖提示能力。
}
const body = ref<HTMLElement | null>(null)
const html = computed(() => renderMarkdownCached(
  props.source ?? '',
  props.sourceType,
  props.cacheable,
  () => renderMarkdown(props.source ?? '', props.sourceType),
))
let renderTimer: number | undefined

const linkMenuOpen = ref(false)
const linkMenuX = ref(0)
const linkMenuY = ref(0)
const linkMenuHref = ref('')
const linkMenuTarget = ref<MarkdownLinkTarget>()
const linkMenuElement = ref<HTMLAnchorElement | null>(null)
const linkMenuRoot = ref<HTMLElement | null>(null)
const canOpenInWorkspace = computed(() => props.linkTarget === 'workspace' &&
  linkMenuTarget.value?.kind === 'external' && !!linkMenuTarget.value.url &&
  !isLoginAuthorizationURL(linkMenuTarget.value.url))

function scheduleMermaidRender(): void {
  if (renderTimer !== undefined) window.clearTimeout(renderTimer)
  renderTimer = window.setTimeout(() => {
    renderTimer = undefined
    if (body.value) hydrateMermaid(body.value)
  }, 180)
}

function closestLink(event: MouseEvent): HTMLAnchorElement | null {
  return event.target instanceof Element ? event.target.closest('a[href]') : null
}

function openExternal(url: string): void {
  void Browser.OpenURL(url).catch(() => message?.error('无法打开外部链接'))
}

function openLink(url: string): void {
  if (props.linkTarget !== 'workspace') {
    openExternal(url)
    return
  }
  void openChatWebLink(url).catch(() => message?.error('无法打开链接，请稍后重试。'))
}

function headingSlug(text: string): string {
  return text.trim().toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s+/g, '-')
}

function scrollToFragment(href: string): void {
  const root = body.value
  if (!root) return
  let fragment: string
  try {
    fragment = decodeURIComponent(href.slice(1))
  } catch {
    return
  }
  if (!fragment) return
  const byId = Array.from(root.querySelectorAll<HTMLElement>('[id]')).find(element => element.id === fragment)
  const byHeading = Array.from(root.querySelectorAll<HTMLElement>('h1,h2,h3,h4,h5,h6'))
    .find(element => headingSlug(element.textContent ?? '') === fragment.toLowerCase())
  const target = byId ?? byHeading
  target?.scrollIntoView({ block: 'start' })
}

function onClick(event: MouseEvent): void {
  const link = closestLink(event)
  if (!link) return
  const target = classifyMarkdownLink(link.getAttribute('href') ?? '')
  if (target.kind === 'external' && target.url) {
    event.preventDefault()
    event.stopPropagation()
    openLink(target.url)
    return
  }
  if (target.kind === 'unsafe') {
    event.preventDefault()
    event.stopPropagation()
    message?.warning('已阻止不安全的链接')
    return
  }
  if (props.sourceType === 'file') {
    event.preventDefault()
    event.stopPropagation()
    emit('link-click', target.href)
    return
  }
  if (target.kind === 'fragment') {
    event.preventDefault()
    event.stopPropagation()
    scrollToFragment(target.href)
    return
  }
  event.preventDefault()
  event.stopPropagation()
  message?.warning('仅支持网页链接和当前内容中的章节跳转')
}

function onAuxClick(event: MouseEvent): void {
  if (event.button !== 1) return
  const link = closestLink(event)
  if (!link) return
  const target = classifyMarkdownLink(link.getAttribute('href') ?? '')
  event.preventDefault()
  event.stopPropagation()
  if (target.kind === 'external' && target.url) openLink(target.url)
}

function onContextMenu(event: MouseEvent): void {
  const link = closestLink(event)
  if (!link) return
  event.preventDefault()
  event.stopPropagation()
  const href = link.getAttribute('href') ?? ''
  linkMenuElement.value = link
  linkMenuHref.value = href
  linkMenuTarget.value = classifyMarkdownLink(href)
  linkMenuX.value = event.clientX
  linkMenuY.value = event.clientY
  linkMenuOpen.value = true
}

function closeLinkMenu(): void {
  linkMenuOpen.value = false
  linkMenuElement.value = null
  linkMenuTarget.value = undefined
}

function menuItems(): HTMLButtonElement[] {
  return Array.from(linkMenuRoot.value?.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]:not(:disabled)') ?? [])
}

function focusItem(index: number): void {
  const items = menuItems()
  if (!items.length) return
  items[(index + items.length) % items.length]?.focus()
}

function onOutsideMouseDown(event: MouseEvent): void {
  if (!linkMenuRoot.value?.contains(event.target as Node)) closeLinkMenu()
}

function onMenuKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape' || event.key === 'Tab') {
    event.preventDefault()
    closeLinkMenu()
    return
  }
  const items = menuItems()
  const current = items.indexOf(document.activeElement as HTMLButtonElement)
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    focusItem(current + 1)
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    focusItem(current - 1)
  } else if (event.key === 'Home') {
    event.preventDefault()
    focusItem(0)
  } else if (event.key === 'End') {
    event.preventDefault()
    focusItem(items.length - 1)
  }
}

function addLinkMenuListeners(): void {
  document.addEventListener('mousedown', onOutsideMouseDown, true)
  document.addEventListener('keydown', onMenuKeydown, true)
}

function removeLinkMenuListeners(): void {
  document.removeEventListener('mousedown', onOutsideMouseDown, true)
  document.removeEventListener('keydown', onMenuKeydown, true)
}

watch(linkMenuOpen, (open) => {
  removeLinkMenuListeners()
  if (!open) return
  addLinkMenuListeners()
  void nextTick(() => focusItem(0))
})

function openMenuLink(): void {
  const link = linkMenuElement.value
  closeLinkMenu()
  if (link?.isConnected) link.click()
}

function openMenuLinkInSystem(): void {
  const link = linkMenuElement.value
  const target = linkMenuTarget.value
  closeLinkMenu()
  if (target?.kind === 'external' && target.url) {
    openExternal(target.url)
    return
  }
  if (link?.isConnected) link.click()
}

async function copyMenuLink(): Promise<void> {
  const href = linkMenuHref.value
  closeLinkMenu()
  if (!href) return
  try {
    await navigator.clipboard.writeText(href)
    message?.success('链接已复制')
  } catch {
    message?.error('无法复制链接')
  }
}

watch(html, scheduleMermaidRender, { flush: 'post' })
onMounted(scheduleMermaidRender)
onBeforeUnmount(() => {
  if (renderTimer !== undefined) window.clearTimeout(renderTimer)
  removeLinkMenuListeners()
})

defineExpose({ body })
</script>

<style scoped>
.markdown-link-menu {
  position: fixed;
  z-index: 3000;
  display: grid;
  gap: 2px;
  width: 176px;
  max-width: calc(100vw - 16px);
  padding: var(--w-space-1);
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  box-shadow: var(--w-shadow-pop);
  color: var(--w-color-text);
  font-family: var(--w-font-family);
  font-size: var(--w-font-size-menu);
}
.markdown-link-menu-item {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  width: 100%;
  min-height: 32px;
  padding: var(--w-space-1) var(--w-space-2);
  border: 0;
  border-radius: var(--w-radius-sm);
  background: transparent;
  color: var(--w-color-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.markdown-link-menu-item:hover,
.markdown-link-menu-item:focus-visible {
  background: var(--w-color-surface-2);
  color: var(--w-color-text);
  outline: none;
}
.markdown-link-menu-item:focus-visible { box-shadow: inset 0 0 0 1px var(--w-color-primary); }
.markdown-link-menu-icon { width: var(--w-icon-size); height: var(--w-icon-size); color: var(--w-color-primary); }
</style>
