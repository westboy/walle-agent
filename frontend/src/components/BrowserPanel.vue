<template>
  <section class="browser-panel" aria-label="浏览器">
    <div class="browser-tabs" role="tablist" aria-label="浏览器标签页">
      <div class="browser-tab-strip">
        <div
          v-for="tab in browserStore.tabs"
          :key="tab.id"
          class="browser-tab-wrap"
          :class="{ active: tab.id === browserStore.activeTabId }"
        >
          <button
            type="button"
            role="tab"
            class="browser-tab"
            :aria-selected="tab.id === browserStore.activeTabId"
            :title="tab.url"
            @click="activateTab(tab.id)"
          >
            <Icon name="globe" aria-hidden="true" />
            <span>{{ tab.title || '未命名网页' }}</span>
          </button>
          <button type="button" class="browser-tab-close" :aria-label="`关闭标签页：${tab.title || tab.url}`" @click="closeTab(tab.id)">
            <Icon name="close" aria-hidden="true" />
          </button>
        </div>
      </div>
      <button type="button" class="browser-icon-button" title="新建标签页" aria-label="新建标签页" :disabled="browserStore.busy" @click="newTab">
        <Icon name="plus" aria-hidden="true" />
      </button>
    </div>

    <form class="browser-toolbar" @submit.prevent="submitAddress">
      <button type="button" class="browser-icon-button" title="返回" aria-label="返回上一个网页" :disabled="!browserStore.activeTab?.canGoBack || browserStore.busy" @click="goBack">
        <Icon name="chevron-left" aria-hidden="true" />
      </button>
      <button type="button" class="browser-icon-button" title="刷新" aria-label="刷新当前网页" :disabled="!browserStore.activeTab || browserStore.busy" @click="reload">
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
        placeholder="输入网址，例如 example.com"
        @keydown.esc="address = browserStore.activeTab?.url ?? ''"
      >
      <button type="submit" class="browser-go" :disabled="browserStore.busy || !address.trim()">打开</button>
    </form>

    <div class="browser-status" role="status" aria-live="polite">
      <span>{{ displayStatus }}</span>
      <span v-if="browserStore.activeTab?.loading" class="browser-loading">加载中…</span>
    </div>
    <p class="browser-readonly-note">侧边栏提供只读快照与正文；页面交互请在受管浏览器窗口完成。</p>

    <p v-if="browserStore.error" class="browser-error" role="alert">{{ browserStore.error }}</p>

    <div v-if="!browserStore.running && !browserStore.busy" class="browser-empty">
      <Icon name="globe" aria-hidden="true" />
      <p>受管浏览器尚未启动</p>
      <button type="button" class="browser-primary" @click="startBrowser">启动浏览器</button>
    </div>

    <div v-else-if="!browserStore.tabs.length && !browserStore.busy" class="browser-empty">
      <Icon name="globe" aria-hidden="true" />
      <p>还没有打开网页</p>
      <button type="button" class="browser-primary" @click="newTab">新建标签页</button>
    </div>

    <div v-else-if="browserStore.activeTab" class="browser-content">
      <div class="browser-view-tabs" role="tablist" aria-label="页面视图">
        <button type="button" :class="{ active: view === 'preview' }" @click="view = 'preview'">页面快照</button>
        <button type="button" :class="{ active: view === 'reader' }" @click="view = 'reader'">阅读正文</button>
        <button type="button" class="browser-reread" :disabled="pageLoading" @click="reread">重新读取</button>
      </div>

      <div v-if="view === 'preview'" class="browser-preview">
        <img v-if="browserStore.activePage?.screenshotDataUrl" :src="browserStore.activePage.screenshotDataUrl" alt="当前网页的可视区域快照">
        <div v-else class="browser-preview-empty">
          <Icon name="eye" aria-hidden="true" />
          <p>{{ pageLoading ? '正在生成页面快照…' : '暂无页面快照' }}</p>
          <button type="button" class="browser-secondary" :disabled="pageLoading" @click="reread">读取当前页面</button>
        </div>
      </div>

      <article v-else class="browser-reader">
        <header class="reader-header">
          <div>
            <h1>{{ browserStore.activePage?.title || browserStore.activeTab.title }}</h1>
            <p class="reader-url">{{ browserStore.activePage?.url || browserStore.activeTab.url }}</p>
          </div>
          <button type="button" class="browser-secondary" :disabled="!browserStore.activePage" @click="copyCitation">
            {{ copied ? '已复制' : '复制引用' }}
          </button>
        </header>
        <p v-if="browserStore.activePage?.truncated" class="reader-truncated">正文较长，当前展示前 60,000 个字符。</p>
        <pre v-if="browserStore.activePage" class="reader-text">{{ browserStore.activePage.text || '未提取到正文，可切换到页面快照查看。' }}</pre>
        <div v-else class="reader-empty">
          <p>{{ pageLoading ? '正在读取网页正文…' : '尚未读取正文' }}</p>
          <button type="button" class="browser-secondary" :disabled="pageLoading" @click="reread">读取当前页面</button>
        </div>
      </article>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Icon from './Icon.vue'
import { useBrowserStore } from '@/stores/browser'

const browserStore = useBrowserStore()
const address = ref('')
const view = ref<'preview' | 'reader'>('preview')
const copied = ref(false)
const pageLoading = computed(() => !!browserStore.activeTabId && browserStore.pageLoadingTabId === browserStore.activeTabId)
const displayStatus = computed(() => {
  if (browserStore.activeTab?.loading) return '正在加载网页…'
  return browserStore.status?.message || '浏览器未启动'
})
let pollTimer: number | undefined

watch(() => browserStore.activeTab?.url, (url) => {
  address.value = url ?? ''
}, { immediate: true })

watch(() => browserStore.activeTabId, (tabID) => {
  copied.value = false
  if (tabID) void browserStore.readPage(tabID)
}, { immediate: true })

async function startBrowser(): Promise<void> {
  await browserStore.ensureOpen()
  if (browserStore.activeTabId) await browserStore.readPage(browserStore.activeTabId, true)
}

async function submitAddress(): Promise<void> {
  const value = address.value.trim()
  if (!value || browserStore.busy) return
  const tabID = browserStore.activeTabId
  const ok = tabID
    ? await browserStore.navigate(tabID, value)
    : await browserStore.openURL(value)
  if (ok && browserStore.activeTabId) await browserStore.readPage(browserStore.activeTabId, true)
}

async function activateTab(tabID: string): Promise<void> {
  if (tabID === browserStore.activeTabId) return
  await browserStore.activateTab(tabID)
}

async function closeTab(tabID: string): Promise<void> {
  await browserStore.closeTab(tabID)
}

async function newTab(): Promise<void> {
  await browserStore.newTab()
}

async function reload(): Promise<void> {
  const tabID = browserStore.activeTabId
  if (!tabID) return
  const ok = await browserStore.reload(tabID)
  if (ok) await browserStore.readPage(tabID, true)
}

async function goBack(): Promise<void> {
  const tabID = browserStore.activeTabId
  if (!tabID) return
  const ok = await browserStore.goBack(tabID)
  if (ok) await browserStore.readPage(tabID, true)
}

async function reread(): Promise<void> {
  if (browserStore.activeTabId) await browserStore.readPage(browserStore.activeTabId, true)
}

async function copyCitation(): Promise<void> {
  const page = browserStore.activePage
  if (!page) return
  const citation = page.title ? `[${page.title}](${page.url})` : page.url
  try {
    await navigator.clipboard.writeText(citation)
    copied.value = true
  } catch {
    copied.value = false
  }
}

onMounted(async () => {
  browserStore.startListening()
  await browserStore.ensureOpen()
  await browserStore.refresh()
  if (browserStore.activeTabId) await browserStore.readPage(browserStore.activeTabId, true)
  pollTimer = window.setInterval(() => {
    if (!browserStore.busy) void browserStore.refresh()
  }, 2500)
})

onBeforeUnmount(() => {
  if (pollTimer !== undefined) window.clearInterval(pollTimer)
  browserStore.stopListening()
})
</script>

<style scoped>
.browser-panel { display: flex; flex-direction: column; height: 100%; min-width: 0; min-height: 0; background: var(--w-color-surface); color: var(--w-color-text); }
.browser-tabs { display: flex; align-items: center; gap: var(--w-space-1); min-height: 38px; padding: var(--w-space-1) var(--w-space-2); border-bottom: 1px solid var(--w-color-border); }
.browser-tab-strip { display: flex; flex: 1; min-width: 0; gap: 2px; overflow-x: auto; scrollbar-width: thin; }
.browser-tab-wrap { display: flex; align-items: center; flex-shrink: 0; max-width: 180px; border-radius: var(--w-radius-sm); color: var(--w-color-text-2); }
.browser-tab-wrap:hover { background: var(--w-workspace-hover-bg); }
.browser-tab-wrap.active { background: var(--w-workspace-active-bg); color: var(--w-color-selected-text); }
.browser-tab, .browser-tab-close, .browser-icon-button, .browser-go, .browser-primary, .browser-secondary, .browser-view-tabs button { border: 0; background: transparent; color: inherit; font: inherit; cursor: pointer; }
.browser-tab { display: flex; align-items: center; gap: var(--w-space-1); min-width: 0; padding: 6px 4px 6px 8px; font-size: var(--w-font-size-sm); }
.browser-tab span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.browser-tab-close, .browser-icon-button { display: grid; place-items: center; flex-shrink: 0; width: 26px; height: 26px; border-radius: var(--w-radius-sm); }
.browser-tab-close { opacity: .65; }
.browser-tab-close:hover, .browser-icon-button:hover:not(:disabled) { background: var(--w-workspace-hover-bg); opacity: 1; }
.browser-icon-button:disabled, .browser-go:disabled, .browser-primary:disabled, .browser-secondary:disabled, .browser-view-tabs button:disabled { cursor: default; opacity: .45; }
.browser-toolbar { display: flex; align-items: center; gap: var(--w-space-1); padding: var(--w-space-2); border-bottom: 1px solid var(--w-color-border); }
.browser-address { flex: 1; min-width: 0; height: 30px; padding: 0 var(--w-space-2); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-sm); outline: none; background: var(--w-color-surface-2); color: var(--w-color-text); font: inherit; font-size: var(--w-font-size-sm); }
.browser-address:focus { border-color: var(--w-color-primary); }
.browser-go, .browser-primary, .browser-secondary { padding: 5px 10px; border-radius: var(--w-radius-sm); font-size: var(--w-font-size-sm); white-space: nowrap; }
.browser-go, .browser-primary { background: var(--w-color-primary); color: var(--w-color-on-primary); }
.browser-secondary { border: 1px solid var(--w-color-border); background: var(--w-color-surface-2); color: var(--w-color-text-2); }
.browser-status { display: flex; justify-content: space-between; gap: var(--w-space-2); padding: 4px var(--w-space-3); border-bottom: 1px solid var(--w-color-border); color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.browser-loading { color: var(--w-color-info); }
.browser-readonly-note { margin: 0; padding: 4px var(--w-space-3); border-bottom: 1px solid var(--w-color-border); color: var(--w-color-text-3); font-size: var(--w-font-size-xs); line-height: 1.5; }
.browser-error { margin: 0; padding: var(--w-space-2) var(--w-space-3); border-bottom: 1px solid var(--w-color-border); background: var(--w-color-danger-soft); color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
.browser-empty, .browser-preview-empty, .reader-empty { display: flex; flex: 1; flex-direction: column; align-items: center; justify-content: center; gap: var(--w-space-2); min-height: 0; padding: var(--w-space-6); color: var(--w-color-text-3); text-align: center; }
.browser-empty > .w-icon, .browser-preview-empty > .w-icon { font-size: 28px; }
.browser-empty p, .browser-preview-empty p, .reader-empty p { margin: 0; font-size: var(--w-font-size-sm); }
.browser-content { display: flex; flex: 1; flex-direction: column; min-height: 0; }
.browser-view-tabs { display: flex; align-items: center; gap: var(--w-space-1); padding: var(--w-space-1) var(--w-space-2); border-bottom: 1px solid var(--w-color-border); }
.browser-view-tabs button { padding: 5px 8px; border-radius: var(--w-radius-sm); color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.browser-view-tabs button.active { background: var(--w-workspace-active-bg); color: var(--w-color-selected-text); }
.browser-view-tabs .browser-reread { margin-left: auto; }
.browser-preview { flex: 1; min-height: 0; overflow: auto; background: var(--w-color-surface-2); }
.browser-preview img { display: block; width: 100%; height: auto; }
.browser-reader { display: flex; flex: 1; flex-direction: column; min-height: 0; overflow: auto; padding: var(--w-space-4); }
.reader-header { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--w-space-3); padding-bottom: var(--w-space-3); border-bottom: 1px solid var(--w-color-border); }
.reader-header h1 { margin: 0 0 var(--w-space-1); color: var(--w-color-text); font-size: var(--w-font-size-lg); font-weight: 600; }
.reader-url { margin: 0; color: var(--w-color-text-3); font-size: var(--w-font-size-xs); overflow-wrap: anywhere; }
.reader-truncated { margin: var(--w-space-2) 0 0; color: var(--w-color-warning-text); font-size: var(--w-font-size-xs); }
.reader-text { flex: 1; margin: var(--w-space-3) 0 0; color: var(--w-color-text); font: inherit; font-size: var(--w-font-size-sm); line-height: 1.75; white-space: pre-wrap; overflow-wrap: anywhere; }
.browser-tab:focus-visible, .browser-tab-close:focus-visible, .browser-icon-button:focus-visible, .browser-go:focus-visible, .browser-primary:focus-visible, .browser-secondary:focus-visible, .browser-view-tabs button:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: -1px; }
</style>
