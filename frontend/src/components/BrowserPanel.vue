<template>
  <section class="browser-panel" aria-label="浏览器">
    <form class="browser-toolbar" :class="{ 'is-loading': panelTab?.loading }" @submit.prevent="submitAddress">
      <button type="button" class="browser-icon-button" title="返回" aria-label="返回上一个网页" :disabled="!panelTab?.canGoBack || browserStore.busy" @click="goBack">
        <Icon name="chevron-left" aria-hidden="true" />
      </button>
      <button type="button" class="browser-icon-button" title="刷新" aria-label="刷新当前网页" :disabled="!hasPage || browserStore.busy" @click="reload">
        <Icon name="refresh" aria-hidden="true" />
      </button>
      <input
        v-model="address"
        class="browser-address"
        type="text"
        inputmode="url"
        autocomplete="off"
        spellcheck="false"
        aria-label="网页地址"
        placeholder="输入网址"
        @keydown.esc="address = panelTab?.url ?? ''"
      >
      <details ref="moreMenu" class="browser-more" @toggle="onMoreToggle">
        <summary class="browser-icon-button" title="更多浏览器操作" aria-label="更多浏览器操作">
          <Icon name="dots" aria-hidden="true" />
        </summary>
        <div class="browser-menu" role="menu">
          <button type="button" role="menuitem" :disabled="!hasPage" @click="copyAddress">复制网页地址</button>
          <button type="button" role="menuitem" :disabled="!hasPage" @click="openSystem">在系统浏览器打开</button>
        </div>
      </details>
      <span v-if="panelTab?.loading" class="browser-loading-bar" aria-hidden="true"></span>
    </form>

    <p v-if="displayError" class="browser-error" role="alert">{{ displayError }}</p>

    <div v-if="!browserStore.running && !browserStore.busy" class="browser-empty">
      <Icon name="globe" aria-hidden="true" />
      <p>浏览器未启动</p>
      <button type="button" class="browser-primary" @click="startBrowser">启动浏览器</button>
    </div>

    <template v-else>
      <BrowserNewTab v-if="isBlankTab" :busy="browserStore.busy" @open="openFromNewTab" />

      <div v-else-if="panelTab" class="browser-web">
        <div ref="surfaceHost" class="browser-surface-host" @contextmenu.prevent>
          <div v-if="!nativeReady" class="browser-surface-placeholder">
            <Icon name="globe" aria-hidden="true" />
            <p>{{ surfaceMessage }}</p>
            <div class="browser-placeholder-actions">
              <button v-if="browserStore.surface?.supported !== false && !browserStore.surfaceBusy" type="button" class="browser-secondary" @click="retrySurface">重试</button>
              <button type="button" class="browser-secondary" @click="openSystem">在系统浏览器打开</button>
            </div>
          </div>
        </div>
      </div>

      <div v-else class="browser-empty">
        <Icon name="globe" aria-hidden="true" />
        <p>{{ browserStore.pendingOpenCount || browserStore.busy ? '正在打开网页…' : '还没有打开网页' }}</p>
        <button v-if="!browserStore.pendingOpenCount" type="button" class="browser-primary" @click="newTab">新建网页</button>
      </div>
    </template>

    <footer v-if="hasPage" class="browser-status-bar" aria-label="网页状态与比例">
      <span class="browser-page-status" :class="`is-${pageStatus.tone}`" role="status" aria-live="polite">
        <span class="browser-status-dot" aria-hidden="true"></span>
        {{ pageStatus.label }}
      </span>
      <div class="browser-zoom-controls">
        <button type="button" class="browser-zoom-button" title="缩小 10%" aria-label="缩小网页" :disabled="!canAdjustZoom || zoomPercent === null || zoomPercent <= 25" @click="adjustZoom(-BROWSER_ZOOM.step)">−</button>
        <button type="button" class="browser-zoom-value" title="恢复 100%" aria-label="恢复网页比例为 100%" :disabled="!canAdjustZoom || zoomPercent === null || zoomPercent === 100" @click="resetZoom">{{ zoomPercent === null ? '—' : `${zoomPercent}%` }}</button>
        <button type="button" class="browser-zoom-button" title="放大 10%" aria-label="放大网页" :disabled="!canAdjustZoom || zoomPercent === null || zoomPercent >= 500" @click="adjustZoom(BROWSER_ZOOM.step)">+</button>
      </div>
    </footer>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Icon from './Icon.vue'
import BrowserNewTab from './BrowserNewTab.vue'
import { BROWSER_ZOOM, isBlankBrowserTab, useBrowserStore } from '@/stores/browser'
import { Browser, type BrowserSurfaceRectDTO } from '@/api'
import { isLoginAuthorizationURL } from '@/composables/chatWebLinks'

const props = defineProps<{ browserTabId?: string; maximized?: boolean }>()
const browserStore = useBrowserStore()
const address = ref('')
const surfaceHost = ref<HTMLElement | null>(null)
const moreMenu = ref<HTMLDetailsElement | null>(null)
const moreMenuOpen = ref(false)
const MORE_MENU_OCCLUDER = 'browser-panel:more-menu'
const panelTabId = computed(() => props.browserTabId ?? '')
const panelTab = computed(() => panelTabId.value ? browserStore.tabs.find((tab) => tab.id === panelTabId.value) ?? null : null)
const isBlankTab = computed(() => isBlankBrowserTab(panelTab.value))
const hasPage = computed(() => !!panelTab.value && !isBlankTab.value)
const zoomFactor = computed(() => {
  const factor = panelTab.value?.zoomFactor
  return factor !== undefined && Number.isFinite(factor) && factor >= BROWSER_ZOOM.min && factor <= BROWSER_ZOOM.max ? factor : null
})
const zoomPercent = computed(() => zoomFactor.value === null ? null : Math.round(zoomFactor.value * 100))
const canAdjustZoom = computed(() => hasPage.value && zoomFactor.value !== null && !browserStore.busy && !!browserStore.surface?.attached && browserStore.surface.supported !== false)
const nativeReady = computed(() => !!browserStore.surface?.attached && browserStore.surface.visible)
const displayError = computed(() => browserStore.surfaceError || browserStore.error)
const pageStatus = computed<{ label: string; tone: 'ready' | 'loading' | 'error' }>(() => {
  if (panelTab.value?.errorCode || browserStore.surfaceError) return { label: '页面显示异常', tone: 'error' }
  if (panelTab.value?.loading) return { label: '正在加载页面', tone: 'loading' }
  if (browserStore.surfaceBusy || !browserStore.surface?.attached || browserStore.surface.supported === false) {
    return { label: '正在准备网页', tone: 'loading' }
  }
  return { label: '网页已就绪', tone: 'ready' }
})
const surfaceMessage = computed(() => {
  if (browserStore.surfaceBusy) return '正在准备网页…'
  if (browserStore.surfaceError) return '网页暂时无法显示，可重试或在系统浏览器打开。'
  if (browserStore.surface?.supported === false) return '当前平台暂不支持内嵌网页，请在系统浏览器打开。'
  return '正在打开网页…'
})
let pollTimer: number | undefined
let resizeObserver: ResizeObserver | undefined
let surfaceFrame = 0
let lastSystemURL = ''
let mounted = false

watch(() => panelTab.value?.url, (url) => {
  const pageURL = url && url.toLowerCase() !== 'about:blank' ? url : ''
  address.value = pageURL
  if (pageURL && isLoginAuthorizationURL(pageURL) && pageURL !== lastSystemURL) {
    lastSystemURL = pageURL
    void Browser.OpenURL(pageURL)
  }
  if (mounted && browserStore.activeTabId === panelTabId.value) void syncSurface()
}, { immediate: true })

watch(moreMenuOpen, (open) => {
  browserStore.setSurfaceOccluded(MORE_MENU_OCCLUDER, open)
})

watch(() => browserStore.webViewRevision, async () => {
  await nextTick()
  if (browserStore.running) await syncSurface()
})

watch(() => browserStore.running, (running) => {
  if (!running) {
    browserStore.setSurfacePresented(false)
    browserStore.clearSurface()
  } else {
    void syncSurface()
  }
})

watch(() => props.maximized, async () => {
  await nextTick()
  if (mounted) await syncSurface()
})

watch(() => props.browserTabId, async (tabID) => {
  if (!tabID || browserStore.activeTabId === tabID) return
  const activated = await browserStore.activateTab(tabID)
  if (!activated) return
  await nextTick()
  await syncSurface()
})

function surfaceRect(): BrowserSurfaceRectDTO | null {
  const host = surfaceHost.value
  if (!host) return null
  const rect = host.getBoundingClientRect()
  const viewportWidth = document.documentElement.clientWidth || window.innerWidth
  const viewportHeight = document.documentElement.clientHeight || window.innerHeight
  if (rect.width <= 0 || rect.height <= 0 || viewportWidth <= 0 || viewportHeight <= 0) return null
  return {
    x: rect.left,
    y: rect.top,
    width: rect.width,
    height: rect.height,
    viewportWidth,
    viewportHeight,
  }
}

async function syncSurface(): Promise<boolean> {
  if (!panelTab.value || isBlankTab.value || browserStore.activeTabId !== panelTabId.value) {
    browserStore.setSurfacePresented(false)
    await browserStore.syncSurfaceVisibility()
    return false
  }
  browserStore.setSurfacePresented(true)
  const rect = surfaceRect()
  if (!rect) return false
  const attached = await browserStore.attachSurface(rect)
  await browserStore.syncSurfaceVisibility()
  return attached
}

function scheduleSurfaceSync(): void {
  if (surfaceFrame) cancelAnimationFrame(surfaceFrame)
  surfaceFrame = requestAnimationFrame(() => {
    surfaceFrame = 0
    // 几何变化必须排队结算；忙时直接丢弃会让最大化/还原后原生网页保持旧尺寸。
    void syncSurface()
  })
}

function onMoreToggle(event: Event): void {
  moreMenuOpen.value = (event.target as HTMLDetailsElement).open
}

function onDocumentPointerDown(event: PointerEvent): void {
  if (moreMenuOpen.value && !moreMenu.value?.contains(event.target as Node)) closeMore()
}

function closeMore(): void {
  moreMenu.value?.removeAttribute('open')
  moreMenuOpen.value = false
}

async function ensureTabReady(): Promise<boolean> {
  if (!await browserStore.ensureRunning()) return false
  if (props.browserTabId) {
    if (browserStore.activeTabId !== props.browserTabId && !await browserStore.activateTab(props.browserTabId)) return false
  } else if (!browserStore.pendingOpenCount && !await browserStore.newTab()) return false
  return true
}

async function startBrowser(): Promise<void> {
  if (!await ensureTabReady()) return
  await nextTick()
  await syncSurface()
}

async function retrySurface(): Promise<void> {
  await syncSurface()
}

async function submitAddress(): Promise<void> {
  const value = address.value.trim()
  if (!value || browserStore.busy) return
  if (isLoginAuthorizationURL(value)) {
    lastSystemURL = value
    await Browser.OpenURL(value)
    return
  }
  const tabID = panelTabId.value
  const ok = tabID
    ? await browserStore.navigate(tabID, value)
    : await browserStore.openURL(value)
  if (!ok) return
  await nextTick()
  await syncSurface()
}

async function openFromNewTab(rawURL: string): Promise<void> {
  const value = rawURL.trim()
  if (!value || browserStore.busy) return
  if (isLoginAuthorizationURL(value)) {
    lastSystemURL = value
    await Browser.OpenURL(value)
    return
  }
  const tabID = panelTabId.value
  const ok = tabID ? await browserStore.navigate(tabID, value) : await browserStore.openURL(value)
  if (!ok) return
  await nextTick()
  await syncSurface()
}

async function newTab(): Promise<void> {
  if (!await browserStore.newTab()) return
  await nextTick()
  await syncSurface()
}

async function reload(): Promise<void> {
  const tabID = panelTabId.value
  if (!tabID) return
  await browserStore.reload(tabID)
}

async function goBack(): Promise<void> {
  const tabID = panelTabId.value
  if (!tabID) return
  await browserStore.goBack(tabID)
}

async function adjustZoom(delta: number): Promise<void> {
  const tabID = panelTabId.value
  if (!tabID || !canAdjustZoom.value || zoomFactor.value === null) return
  const target = Math.round((zoomFactor.value + delta) * 100) / 100
  await browserStore.setZoomFactor(tabID, Math.min(BROWSER_ZOOM.max, Math.max(BROWSER_ZOOM.min, target)))
}

async function resetZoom(): Promise<void> {
  const tabID = panelTabId.value
  if (!tabID || !canAdjustZoom.value || zoomPercent.value === null || zoomPercent.value === 100) return
  await browserStore.setZoomFactor(tabID, BROWSER_ZOOM.default)
}

async function copyAddress(): Promise<void> {
  closeMore()
  if (!panelTab.value?.url) return
  try {
    await navigator.clipboard.writeText(panelTab.value.url)
  } catch {
    // 剪贴板不可用时保持当前页面，不额外弹出技术错误。
  }
}

async function openSystem(): Promise<void> {
  closeMore()
  if (!panelTab.value?.url) return
  lastSystemURL = panelTab.value.url
  await Browser.OpenURL(panelTab.value.url)
}

onMounted(async () => {
  mounted = true
  browserStore.startListening()
  if (!await ensureTabReady()) return
  await nextTick()
  await syncSurface()
  await browserStore.refresh()
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(scheduleSurfaceSync)
    if (surfaceHost.value) resizeObserver.observe(surfaceHost.value)
  }
  window.addEventListener('resize', scheduleSurfaceSync)
  document.addEventListener('pointerdown', onDocumentPointerDown)
  pollTimer = window.setInterval(() => {
    if (!browserStore.busy) void browserStore.refresh()
  }, 2500)
})

onBeforeUnmount(() => {
  mounted = false
  if (pollTimer !== undefined) window.clearInterval(pollTimer)
  resizeObserver?.disconnect()
  window.removeEventListener('resize', scheduleSurfaceSync)
  document.removeEventListener('pointerdown', onDocumentPointerDown)
  if (surfaceFrame) cancelAnimationFrame(surfaceFrame)
  browserStore.setSurfaceOccluded(MORE_MENU_OCCLUDER, false)
  browserStore.setSurfacePresented(false)
  browserStore.stopListening()
})
</script>

<style scoped>
.browser-panel { display: flex; flex-direction: column; height: 100%; min-width: 0; min-height: 0; background: var(--w-color-surface); color: var(--w-color-text); }
.browser-toolbar { position: relative; display: flex; align-items: center; gap: var(--w-space-1); min-height: 38px; padding: var(--w-space-1) var(--w-space-2); border-bottom: 1px solid var(--w-color-border); }
.browser-icon-button { display: grid; place-items: center; flex-shrink: 0; width: 28px; height: 28px; padding: 0; border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-text-2); font: inherit; cursor: pointer; list-style: none; }
.browser-icon-button::-webkit-details-marker { display: none; }
.browser-icon-button:hover:not(:disabled), .browser-more[open] > .browser-icon-button { background: var(--w-workspace-hover-bg); color: var(--w-color-text); }
.browser-icon-button:disabled { cursor: default; opacity: .4; }
.browser-address { flex: 1; min-width: 0; height: 30px; padding: 0 var(--w-space-2); border: 1px solid transparent; border-radius: var(--w-radius-sm); outline: none; background: var(--w-color-surface-2); color: var(--w-color-text); font: inherit; font-size: var(--w-font-size-sm); }
.browser-address:hover { border-color: var(--w-color-border); }
.browser-address:focus { border-color: var(--w-color-primary); }
.browser-more { position: relative; flex-shrink: 0; }
.browser-menu { position: absolute; top: calc(100% + 4px); right: 0; z-index: 20; display: flex; flex-direction: column; min-width: 168px; padding: 4px; border: 1px solid var(--w-color-border); border-radius: var(--w-radius-md); background: var(--w-color-surface); box-shadow: var(--w-shadow-pop); }
.browser-menu button { padding: 7px 10px; border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-text-2); font: inherit; font-size: var(--w-font-size-sm); text-align: left; cursor: pointer; }
.browser-menu button:hover:not(:disabled) { background: var(--w-workspace-active-bg); color: var(--w-color-selected-text); }
.browser-menu button:disabled { cursor: default; opacity: .4; }
.browser-loading-bar { position: absolute; right: 0; bottom: -1px; left: 0; height: 2px; overflow: hidden; background: transparent; }
.browser-loading-bar::after { content: ''; display: block; width: 35%; height: 100%; background: var(--w-color-primary); animation: browser-loading 1.1s ease-in-out infinite; }
@keyframes browser-loading { from { transform: translateX(-110%); } to { transform: translateX(390%); } }
.browser-error { margin: 0; padding: var(--w-space-2) var(--w-space-3); border-bottom: 1px solid var(--w-color-border); background: var(--w-color-danger-soft); color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
.browser-empty, .browser-surface-placeholder { display: flex; flex: 1; flex-direction: column; align-items: center; justify-content: center; gap: var(--w-space-2); min-height: 0; padding: var(--w-space-6); color: var(--w-color-text-3); text-align: center; }
.browser-empty > .w-icon, .browser-surface-placeholder > .w-icon { font-size: 28px; }
.browser-empty p, .browser-surface-placeholder p { margin: 0; font-size: var(--w-font-size-sm); }
.browser-primary, .browser-secondary { padding: 5px 10px; border-radius: var(--w-radius-sm); font-size: var(--w-font-size-sm); white-space: nowrap; cursor: pointer; }
.browser-primary { border: 1px solid var(--w-color-primary); background: var(--w-color-primary); color: var(--w-color-on-primary); }
.browser-secondary { border: 1px solid var(--w-color-border); background: var(--w-color-surface-2); color: var(--w-color-text-2); }
.browser-primary:disabled, .browser-secondary:disabled { cursor: default; opacity: .45; }
.browser-placeholder-actions { display: flex; align-items: center; gap: var(--w-space-2); }
.browser-web, .browser-surface-host { display: flex; flex: 1; min-width: 0; min-height: 0; }
.browser-surface-host { position: relative; overflow: hidden; background: var(--w-color-surface); }
.browser-surface-placeholder { position: absolute; inset: 0; background: var(--w-color-surface-2); }
.browser-status-bar { display: flex; align-items: center; justify-content: space-between; flex-shrink: 0; min-height: 34px; padding: 3px var(--w-space-2); border-top: 1px solid var(--w-color-border); background: var(--w-color-surface); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.browser-page-status { display: inline-flex; align-items: center; min-width: 0; gap: var(--w-space-1); }
.browser-status-dot { width: 6px; height: 6px; flex-shrink: 0; border-radius: 50%; background: var(--w-color-text-3); }
.browser-page-status.is-ready .browser-status-dot { background: var(--w-color-success); }
.browser-page-status.is-loading .browser-status-dot { background: var(--w-color-primary); animation: browser-status-pulse 1.1s ease-in-out infinite; }
.browser-page-status.is-error { color: var(--w-color-danger-text); }
.browser-page-status.is-error .browser-status-dot { background: var(--w-color-danger); }
@keyframes browser-status-pulse { 50% { opacity: .35; } }
.browser-zoom-controls { display: flex; align-items: center; gap: 2px; }
.browser-zoom-button, .browser-zoom-value { height: 26px; border: 0; border-radius: var(--w-radius-sm); background: transparent; color: var(--w-color-text-2); font: inherit; font-size: var(--w-font-size-sm); cursor: pointer; }
.browser-zoom-button { width: 28px; font-size: 16px; line-height: 1; }
.browser-zoom-value { min-width: 52px; padding: 0 4px; font-variant-numeric: tabular-nums; }
.browser-zoom-button:hover:not(:disabled), .browser-zoom-value:hover:not(:disabled) { background: var(--w-workspace-hover-bg); color: var(--w-color-text); }
.browser-zoom-button:disabled, .browser-zoom-value:disabled { cursor: default; opacity: .4; }
.browser-icon-button:focus-visible, .browser-menu button:focus-visible, .browser-primary:focus-visible, .browser-secondary:focus-visible, .browser-zoom-button:focus-visible, .browser-zoom-value:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
</style>
