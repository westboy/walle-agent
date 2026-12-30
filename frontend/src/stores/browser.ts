import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import {
  BrowserService,
  Events,
  type BrowserPageDTO,
  type BrowserSnapshotDTO,
  type BrowserStatusDTO,
  type BrowserTabDTO,
} from '@/api'
import { cleanUserFacingError } from '@/composables/taskPresentation'

export type BrowserTab = BrowserTabDTO
export type BrowserPage = BrowserPageDTO

export const useBrowserStore = defineStore('browser', () => {
  const status = ref<BrowserStatusDTO | null>(null)
  const tabs = ref<BrowserTab[]>([])
  const activeTabId = ref('')
  const revision = ref(0)
  const pages = ref<Record<string, BrowserPage>>({})
  const busy = ref(false)
  const pageLoadingTabId = ref('')
  const error = ref('')
  const activeTab = computed(() => tabs.value.find((tab) => tab.id === activeTabId.value) ?? null)
  const activePage = computed(() => activeTabId.value ? pages.value[activeTabId.value] ?? null : null)
  const running = computed(() => status.value?.state === 'running')
  let mutation = 0
  let unsubscribe: (() => void) | null = null

  function applySnapshot(snapshot: BrowserSnapshotDTO): void {
    if (!snapshot || snapshot.revision < revision.value) return
    status.value = snapshot.status
    tabs.value = snapshot.tabs ?? []
    activeTabId.value = snapshot.activeTabId ?? ''
    revision.value = snapshot.revision
    const alive = new Set(tabs.value.map((tab) => tab.id))
    for (const id of Object.keys(pages.value)) {
      if (!alive.has(id)) delete pages.value[id]
    }
  }

  async function refresh(silent = true): Promise<void> {
    const currentMutation = mutation
    try {
      const snapshot = await BrowserService.GetWorkspace()
      if (currentMutation === mutation) applySnapshot(snapshot)
    } catch (cause: unknown) {
      if (!silent && currentMutation === mutation) {
        error.value = cleanUserFacingError(cause, '读取浏览器状态失败，请稍后重试。')
      }
    }
  }

  async function mutate(action: () => Promise<BrowserSnapshotDTO>, fallback: string): Promise<boolean> {
    if (busy.value) return false
    mutation += 1
    busy.value = true
    error.value = ''
    try {
      const snapshot = await action()
      applySnapshot(snapshot)
      return true
    } catch (cause: unknown) {
      error.value = cleanUserFacingError(cause, fallback)
      return false
    } finally {
      busy.value = false
    }
  }

  async function ensureOpen(): Promise<boolean> {
    if (busy.value) return false
    mutation += 1
    busy.value = true
    error.value = ''
    try {
      let snapshot = await BrowserService.GetWorkspace()
      if (snapshot.status.state !== 'running') {
        await BrowserService.Start()
        snapshot = await BrowserService.GetWorkspace()
      }
      if (!snapshot.tabs?.length) snapshot = await BrowserService.OpenTab('about:blank')
      applySnapshot(snapshot)
      return true
    } catch (cause: unknown) {
      error.value = cleanUserFacingError(cause, '受管浏览器启动失败，请检查本机浏览器安装后重试。')
      return false
    } finally {
      busy.value = false
    }
  }

  function openURL(rawURL: string): Promise<boolean> {
    return mutate(() => BrowserService.OpenTab(rawURL), '打开网页失败，请检查地址后重试。')
  }

  function newTab(): Promise<boolean> {
    return openURL('about:blank')
  }

  function activateTab(tabID: string): Promise<boolean> {
    return mutate(() => BrowserService.ActivateTab(tabID), '切换浏览器标签页失败，请稍后重试。')
  }

  function closeTab(tabID: string): Promise<boolean> {
    return mutate(() => BrowserService.CloseTab(tabID), '关闭浏览器标签页失败，请稍后重试。')
  }

  function navigate(tabID: string, rawURL: string): Promise<boolean> {
    delete pages.value[tabID]
    return mutate(() => BrowserService.Navigate(tabID, rawURL), '打开网页失败，请检查地址后重试。')
  }

  function reload(tabID: string): Promise<boolean> {
    delete pages.value[tabID]
    return mutate(() => BrowserService.Reload(tabID), '刷新网页失败，请稍后重试。')
  }

  function goBack(tabID: string): Promise<boolean> {
    delete pages.value[tabID]
    return mutate(() => BrowserService.GoBack(tabID), '返回上一个网页失败，请稍后重试。')
  }

  async function readPage(tabID: string, force = false): Promise<BrowserPage | null> {
    if (!tabID || pageLoadingTabId.value === tabID) return pages.value[tabID] ?? null
    if (!force && pages.value[tabID]) return pages.value[tabID]
    pageLoadingTabId.value = tabID
    error.value = ''
    try {
      const page = await BrowserService.ReadPage(tabID)
      if (tabs.value.some((tab) => tab.id === tabID)) pages.value[tabID] = page
      return page
    } catch (cause: unknown) {
      error.value = cleanUserFacingError(cause, '读取网页正文失败，请稍后重试。')
      return null
    } finally {
      if (pageLoadingTabId.value === tabID) pageLoadingTabId.value = ''
    }
  }

  function startListening(): void {
    if (unsubscribe) return
    unsubscribe = Events.On('browser:changed', (event: unknown) => {
      const payload = event as { data?: BrowserSnapshotDTO } | null | undefined
      const snapshot = payload?.data ?? event as BrowserSnapshotDTO
      applySnapshot(snapshot)
    })
  }

  function stopListening(): void {
    unsubscribe?.()
    unsubscribe = null
  }

  return {
    status, tabs, activeTabId, revision, pages, busy, pageLoadingTabId, error,
    activeTab, activePage, running,
    applySnapshot, refresh, ensureOpen, openURL, newTab, activateTab, closeTab,
    navigate, reload, goBack, readPage, startListening, stopListening,
  }
})
