<template>
  <section class="browser-panel" aria-label="浏览器">
    <form class="browser-toolbar" :class="{ 'is-loading': panelTab?.loading }" @submit.prevent="submitAddress">
      <button type="button" class="browser-icon-button" title="返回" aria-label="返回上一个网页" :disabled="!panelTab?.canGoBack || browserStore.busy" @click="goBack">
        <Icon name="chevron-left" aria-hidden="true" />
      </button>
      <button type="button" class="browser-icon-button" title="刷新" aria-label="刷新当前网页" :disabled="!panelTab || browserStore.busy" @click="reload">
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
      <details ref="moreMenu" class="browser-more">
        <summary class="browser-icon-button" title="更多浏览器操作" aria-label="更多浏览器操作">
          <Icon name="dots" aria-hidden="true" />
        </summary>
        <div class="browser-menu" role="menu">
          <button type="button" role="menuitem" :class="{ active: view === 'web' }" @click="chooseView('web')">网页</button>
          <button type="button" role="menuitem" :class="{ active: view === 'preview' }" @click="chooseView('preview')">页面快照</button>
          <button type="button" role="menuitem" :class="{ active: view === 'reader' }" @click="chooseView('reader')">阅读正文</button>
          <span class="browser-menu-divider" aria-hidden="true"></span>
          <button type="button" role="menuitem" :disabled="!panelTab || pageLoading" @click="reread">重新读取</button>
          <button type="button" role="menuitem" :disabled="!panelTab?.url" @click="copyAddress">复制网页地址</button>
          <button type="button" role="menuitem" :disabled="!panelTab?.url" @click="openSystem">在系统浏览器打开</button>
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
      <div v-if="view === 'web' && panelTab" class="browser-web">
        <div ref="surfaceHost" class="browser-surface-host" @contextmenu.prevent>
          <div v-if="!nativeReady" class="browser-surface-placeholder">
            <Icon name="globe" aria-hidden="true" />
            <p>{{ surfaceMessage }}</p>
            <div class="browser-placeholder-actions">
              <button v-if="browserStore.surface?.supported && !browserStore.surfaceBusy" type="button" class="browser-secondary" @click="retrySurface">重试</button>
              <button type="button" class="browser-secondary" @click="chooseView('preview')">查看快照</button>
            </div>
          </div>
        </div>
      </div>

      <div v-else-if="!panelTab" class="browser-empty">
        <Icon name="globe" aria-hidden="true" />
        <p>{{ browserStore.pendingOpenCount || browserStore.busy ? '正在打开网页…' : '还没有打开网页' }}</p>
        <button v-if="!browserStore.pendingOpenCount" type="button" class="browser-primary" @click="newTab">新建网页</button>
      </div>

      <div v-else-if="view === 'preview'" class="browser-preview">
        <button type="button" class="browser-return-web" @click="chooseView('web')">
          <Icon name="chevron-left" aria-hidden="true" />
          返回网页
        </button>
        <img v-if="panelPage?.screenshotDataUrl" :src="panelPage.screenshotDataUrl" alt="当前网页的可视区域快照">
        <div v-else class="browser-preview-empty">
          <Icon name="eye" aria-hidden="true" />
          <p>{{ pageLoading ? '正在生成页面快照…' : '暂无页面快照' }}</p>
          <button type="button" class="browser-secondary" :disabled="pageLoading" @click="reread">读取当前页面</button>
        </div>
      </div>

      <article v-else class="browser-reader">
        <header class="reader-header">
          <div>
            <h1>{{ panelPage?.title || panelTab.title }}</h1>
            <p class="reader-url">{{ panelPage?.url || panelTab.url }}</p>
          </div>
          <div class="reader-actions">
            <button type="button" class="browser-secondary" @click="chooseView('web')">返回网页</button>
            <button type="button" class="browser-secondary" :disabled="!panelPage" @click="copyCitation">
              {{ copied ? '已复制' : '复制引用' }}
            </button>
          </div>
        </header>
        <p v-if="panelPage?.truncated" class="reader-truncated">正文较长，当前展示前 60,000 个字符。</p>
        <pre v-if="panelPage" class="reader-text">{{ panelPage.text || '未提取到正文，可切换到页面快照查看。' }}</pre>
        <div v-else class="reader-empty">
          <p>{{ pageLoading ? '正在读取网页正文…' : '尚未读取正文' }}</p>
          <button type="button" class="browser-secondary" :disabled="pageLoading" @click="reread">读取当前页面</button>
        </div>
      </article>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Icon from './Icon.vue'
import { useBrowserStore } from '@/stores/browser'
import { Browser, type BrowserSurfaceRectDTO } from '@/api'
import { isLoginAuthorizationURL } from '@/composables/chatWebLinks'

const props = defineProps<{ browserTabId?: string }>()
const browserStore = useBrowserStore()
const address = ref('')
const view = ref<'web' | 'preview' | 'reader'>(browserStore.surface?.supported === false ? 'preview' : 'web')
const copied = ref(false)
const surfaceHost = ref<HTMLElement | null>(null)
const moreMenu = ref<HTMLDetailsElement | null>(null)
const panelTabId = computed(() => props.browserTabId ?? '')
const panelTab = computed(() => panelTabId.value ? browserStore.tabs.find((tab) => tab.id === panelTabId.value) ?? null : null)
const panelPage = computed(() => panelTabId.value ? browserStore.pages?.[panelTabId.value] ?? null : null)
const pageLoading = computed(() => !!panelTabId.value && browserStore.pageLoadingTabId === panelTabId.value)
const nativeReady = computed(() => !!browserStore.surface?.attached && browserStore.surface.visible)
const displayError = computed(() => browserStore.surfaceError || browserStore.error)
const surfaceMessage = computed(() => {
  if (browserStore.surfaceBusy) return '正在准备网页…'
  if (browserStore.surfaceError) return '网页暂时无法显示，可重试或查看快照。'
  return '正在打开网页…'
})
let pollTimer: number | undefined
let resizeObserver: ResizeObserver | undefined
let surfaceFrame = 0
let lastSystemURL = ''

watch(() => panelTab.value?.url, (url) => {
  address.value = url ?? ''
  if (url && isLoginAuthorizationURL(url) && url !== lastSystemURL) {
    lastSystemURL = url
    void Browser.OpenURL(url)
  }
}, { immediate: true })

watch(panelTabId, (tabID) => {
  copied.value = false
  if (tabID && view.value !== 'web') void browserStore.readPage(tabID)
})

watch(() => browserStore.webViewRevision, async () => {
  view.value = 'web'
  await nextTick()
  if (browserStore.running) await syncSurface()
})

watch(view, async (next) => {
  if (next !== 'web') await browserStore.setSurfaceVisible(false)
})

watch(() => browserStore.running, (running) => {
  if (!running) browserStore.clearSurface()
  else if (view.value === 'web' && browserStore.pendingOpenCount) void syncSurface()
})

watch(() => props.browserTabId, async (tabID) => {
  if (!tabID || browserStore.activeTabId === tabID) return
  const activated = await browserStore.activateTab(tabID)
  if (!activated) return
  if (view.value === 'web') {
    await nextTick()
    await syncSurface()
  }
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
  if (view.value !== 'web' || !panelTab.value) return false
  const rect = surfaceRect()
  if (!rect) return false
  return browserStore.attachSurface(rect)
}

function scheduleSurfaceSync(): void {
  if (surfaceFrame) cancelAnimationFrame(surfaceFrame)
  surfaceFrame = requestAnimationFrame(() => {
    surfaceFrame = 0
    if (!browserStore.surfaceBusy) void syncSurface()
  })
}

function closeMore(): void {
  moreMenu.value?.removeAttribute('open')
}

async function chooseView(next: 'web' | 'preview' | 'reader'): Promise<void> {
  closeMore()
  view.value = next
  if (next === 'web') {
    await nextTick()
    const attached = await syncSurface()
    if (!attached && browserStore.surface?.supported === false) view.value = 'preview'
    return
  }
  if (next === 'reader' && panelTabId.value) await browserStore.readPage(panelTabId.value, true)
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
  view.value = 'web'
  await nextTick()
  const attached = await syncSurface()
  if (!attached && browserStore.surface?.supported === false) view.value = 'preview'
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
  if (ok && panelTabId.value && view.value !== 'web') await browserStore.readPage(panelTabId.value, true)
}

async function newTab(): Promise<void> {
  if (!await browserStore.newTab()) return
  view.value = 'web'
  await nextTick()
  await syncSurface()
}

async function reload(): Promise<void> {
  const tabID = panelTabId.value
  if (!tabID) return
  const ok = await browserStore.reload(tabID)
  if (ok && view.value !== 'web') await browserStore.readPage(tabID, true)
}

async function goBack(): Promise<void> {
  const tabID = panelTabId.value
  if (!tabID) return
  const ok = await browserStore.goBack(tabID)
  if (ok && view.value !== 'web') await browserStore.readPage(tabID, true)
}

async function reread(): Promise<void> {
  closeMore()
  if (panelTabId.value) await browserStore.readPage(panelTabId.value, true)
}

async function copyCitation(): Promise<void> {
  const page = panelPage.value
  if (!page) return
  const citation = page.title ? `[${page.title}](${page.url})` : page.url
  try {
    await navigator.clipboard.writeText(citation)
    copied.value = true
  } catch {
    copied.value = false
  }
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
  browserStore.startListening()
  if (!await ensureTabReady()) return
  view.value = browserStore.surface?.supported === false ? 'preview' : 'web'
  await nextTick()
  if (view.value === 'web') {
    const attached = await syncSurface()
    if (!attached && browserStore.surface?.supported === false) view.value = 'preview'
  }
  if (panelTabId.value && view.value !== 'web') await browserStore.readPage(panelTabId.value, true)
  await browserStore.refresh()
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(scheduleSurfaceSync)
    if (surfaceHost.value) resizeObserver.observe(surfaceHost.value)
  }
  window.addEventListener('resize', scheduleSurfaceSync)
  pollTimer = window.setInterval(() => {
    if (!browserStore.busy) void browserStore.refresh()
  }, 2500)
})

onBeforeUnmount(() => {
  if (pollTimer !== undefined) window.clearInterval(pollTimer)
  resizeObserver?.disconnect()
  window.removeEventListener('resize', scheduleSurfaceSync)
  if (surfaceFrame) cancelAnimationFrame(surfaceFrame)
  browserStore.stopListening()
  void browserStore.setSurfaceVisible(false)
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
.browser-menu button:hover:not(:disabled), .browser-menu button.active { background: var(--w-workspace-active-bg); color: var(--w-color-selected-text); }
.browser-menu button:disabled { cursor: default; opacity: .4; }
.browser-menu-divider { height: 1px; margin: 4px; background: var(--w-color-border); }
.browser-loading-bar { position: absolute; right: 0; bottom: -1px; left: 0; height: 2px; overflow: hidden; background: transparent; }
.browser-loading-bar::after { content: ''; display: block; width: 35%; height: 100%; background: var(--w-color-primary); animation: browser-loading 1.1s ease-in-out infinite; }
@keyframes browser-loading { from { transform: translateX(-110%); } to { transform: translateX(390%); } }
.browser-error { margin: 0; padding: var(--w-space-2) var(--w-space-3); border-bottom: 1px solid var(--w-color-border); background: var(--w-color-danger-soft); color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
.browser-empty, .browser-preview-empty, .reader-empty, .browser-surface-placeholder { display: flex; flex: 1; flex-direction: column; align-items: center; justify-content: center; gap: var(--w-space-2); min-height: 0; padding: var(--w-space-6); color: var(--w-color-text-3); text-align: center; }
.browser-empty > .w-icon, .browser-preview-empty > .w-icon, .browser-surface-placeholder > .w-icon { font-size: 28px; }
.browser-empty p, .browser-preview-empty p, .reader-empty p, .browser-surface-placeholder p { margin: 0; font-size: var(--w-font-size-sm); }
.browser-primary, .browser-secondary { padding: 5px 10px; border-radius: var(--w-radius-sm); font-size: var(--w-font-size-sm); white-space: nowrap; cursor: pointer; }
.browser-primary { border: 1px solid var(--w-color-primary); background: var(--w-color-primary); color: var(--w-color-on-primary); }
.browser-secondary { border: 1px solid var(--w-color-border); background: var(--w-color-surface-2); color: var(--w-color-text-2); }
.browser-primary:disabled, .browser-secondary:disabled { cursor: default; opacity: .45; }
.browser-placeholder-actions, .reader-actions { display: flex; align-items: center; gap: var(--w-space-2); }
.browser-web, .browser-surface-host { display: flex; flex: 1; min-width: 0; min-height: 0; }
.browser-surface-host { position: relative; overflow: hidden; background: var(--w-color-surface); }
.browser-surface-placeholder { position: absolute; inset: 0; background: var(--w-color-surface-2); }
.browser-preview { position: relative; flex: 1; min-height: 0; overflow: auto; background: var(--w-color-surface-2); }
.browser-preview img { display: block; width: 100%; height: auto; }
.browser-return-web { position: sticky; top: var(--w-space-2); left: var(--w-space-2); z-index: 2; display: inline-flex; align-items: center; gap: 2px; margin: var(--w-space-2); padding: 5px 8px; border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); background: var(--w-color-surface); color: var(--w-color-text-2); font: inherit; font-size: var(--w-font-size-sm); cursor: pointer; }
.browser-preview-empty { min-height: calc(100% - 48px); }
.browser-reader { display: flex; flex: 1; flex-direction: column; min-height: 0; overflow: auto; padding: var(--w-space-4); }
.reader-header { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--w-space-3); padding-bottom: var(--w-space-3); border-bottom: 1px solid var(--w-color-border); }
.reader-header h1 { margin: 0 0 var(--w-space-1); color: var(--w-color-text); font-size: var(--w-font-size-lg); font-weight: 600; }
.reader-url { margin: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); overflow-wrap: anywhere; }
.reader-actions { flex-shrink: 0; }
.reader-truncated { margin: var(--w-space-2) 0 0; color: var(--w-color-warning-text); font-size: var(--w-font-size-xs); }
.reader-text { flex: 1; margin: var(--w-space-3) 0 0; color: var(--w-color-text); font: inherit; font-size: var(--w-font-size-sm); line-height: 1.75; white-space: pre-wrap; overflow-wrap: anywhere; }
.browser-icon-button:focus-visible, .browser-menu button:focus-visible, .browser-primary:focus-visible, .browser-secondary:focus-visible, .browser-return-web:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
</style>
