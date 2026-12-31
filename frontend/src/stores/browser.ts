import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import {
  BrowserService,
  Events,
  type BrowserSnapshotDTO,
  type BrowserStatusDTO,
  type BrowserSurfaceDTO,
  type BrowserSurfaceRectDTO,
  type BrowserTabDTO,
} from '@/api'
import { cleanUserFacingError } from '@/composables/taskPresentation'

export type BrowserTab = BrowserTabDTO

export const BROWSER_ZOOM = {
  default: 1,
  min: 0.25,
  max: 5,
  step: 0.1,
} as const

export function isBlankBrowserTab(tab: Pick<BrowserTab, 'url'> | null | undefined): boolean {
  return !!tab && tab.url.trim().toLowerCase() === 'about:blank'
}

const CONTROL_CHARACTERS = /[\u0000-\u001f\u007f]/

function normalizeManagedPageURL(rawURL: string): string | null {
  const value = rawURL.trim()
  if (!value || CONTROL_CHARACTERS.test(value)) return null
  try {
    const url = new URL(value)
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return null
    if (url.username || url.password) return null
    return url.href
  } catch {
    return null
  }
}

function comparablePageURL(rawURL: string): string | null {
  const normalized = normalizeManagedPageURL(rawURL)
  if (!normalized) return null
  const url = new URL(normalized)
  url.hash = ''
  return url.href
}

export const useBrowserStore = defineStore('browser', () => {
  const status = ref<BrowserStatusDTO | null>(null)
  const tabs = ref<BrowserTab[]>([])
  const activeTabId = ref('')
  const revision = ref(0)
  const busy = ref(false)
  const surface = ref<BrowserSurfaceDTO | null>(null)
  const surfaceBusy = ref(false)
  const surfaceError = ref('')
  const surfacePresented = ref(false)
  const surfaceOccluders = ref<Record<string, number>>({})
  const surfaceCanBeVisible = computed(() => surfacePresented.value && Object.keys(surfaceOccluders.value).length === 0)
  const error = ref('')
  const pendingOpenCount = ref(0)
  const webViewRevision = ref(0)
  const activatingTabId = ref('')
  const activeTab = computed(() => tabs.value.find((tab) => tab.id === activeTabId.value) ?? null)
  const running = computed(() => status.value?.state === 'running')
  let mutation = 0
  let mutationQueue: Promise<void> = Promise.resolve()
  let pendingMutations = 0
  let activationSequence = 0
  let surfaceQueue: Promise<void> = Promise.resolve()
  let pendingSurfaceOperations = 0
  let surfaceGeneration = 0
  let unsubscribe: (() => void) | null = null

  function applySnapshot(snapshot: BrowserSnapshotDTO): void {
    if (!snapshot || snapshot.revision < revision.value) return
    status.value = snapshot.status
    tabs.value = snapshot.tabs ?? []
    const nextActiveTabId = snapshot.activeTabId ?? ''
    if (!activatingTabId.value || nextActiveTabId === activatingTabId.value) activeTabId.value = nextActiveTabId
    revision.value = snapshot.revision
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

  function mutate(action: () => Promise<BrowserSnapshotDTO>, fallback: string): Promise<boolean> {
    mutation += 1
    pendingMutations += 1
    busy.value = true
    const run = mutationQueue.then(async () => {
      error.value = ''
      try {
        const snapshot = await action()
        applySnapshot(snapshot)
        return true
      } catch (cause: unknown) {
        error.value = cleanUserFacingError(cause, fallback)
        return false
      } finally {
        pendingMutations -= 1
        if (!pendingMutations) busy.value = false
      }
    })
    mutationQueue = run.then(() => undefined, () => undefined)
    return run
  }

  async function ensureRunningSnapshot(): Promise<BrowserSnapshotDTO> {
    let snapshot = await BrowserService.GetWorkspace()
    if (snapshot.status.state !== 'running') {
      await BrowserService.Start()
      snapshot = await BrowserService.GetWorkspace()
    }
    applySnapshot(snapshot)
    if (snapshot.status.state !== 'running') throw new Error('受管浏览器未就绪')
    return snapshot
  }

  async function ensureRunning(): Promise<boolean> {
    return mutate(ensureRunningSnapshot, '受管浏览器启动失败，请检查本机浏览器安装后重试。')
  }

  async function ensureOpen(): Promise<boolean> {
    if (!await ensureRunning()) return false
    if (tabs.value.length) return true
    return openURL('about:blank')
  }

  function openURL(rawURL: string): Promise<boolean> {
    return mutate(() => BrowserService.OpenTab(rawURL), '打开网页失败，请检查地址后重试。')
  }

  function openOrReuseURL(rawURL: string): Promise<boolean> {
    const normalized = normalizeManagedPageURL(rawURL)
    if (!normalized) {
      error.value = '网页地址无效，请检查后重试。'
      return Promise.resolve(false)
    }
    const comparable = comparablePageURL(normalized)
    pendingOpenCount.value += 1
    webViewRevision.value += 1
    return mutate(async () => {
      const snapshot = await ensureRunningSnapshot()
      const matching = snapshot.tabs.find((tab) => comparablePageURL(tab.url) === comparable)
      if (matching) {
        if (matching.url !== normalized) return BrowserService.Navigate(matching.id, normalized)
        if (snapshot.activeTabId === matching.id) return snapshot
        return BrowserService.ActivateTab(matching.id)
      }
      const active = snapshot.tabs.find((tab) => tab.id === snapshot.activeTabId)
      if (active?.url === 'about:blank') return BrowserService.Navigate(active.id, normalized)
      return BrowserService.OpenTab(normalized)
    }, '打开网页失败，请检查地址后重试。').finally(() => {
      pendingOpenCount.value = Math.max(0, pendingOpenCount.value - 1)
    })
  }

  function newTab(): Promise<boolean> {
    return openURL('about:blank')
  }

  function activateTab(tabID: string): Promise<boolean> {
    const sequence = ++activationSequence
    activatingTabId.value = tabID
    return mutate(() => BrowserService.ActivateTab(tabID), '切换浏览器标签页失败，请稍后重试。').finally(() => {
      if (activationSequence === sequence) activatingTabId.value = ''
    })
  }

  function closeTab(tabID: string): Promise<boolean> {
    return mutate(() => BrowserService.CloseTab(tabID), '关闭浏览器标签页失败，请稍后重试。')
  }

  function navigate(tabID: string, rawURL: string): Promise<boolean> {
    return mutate(() => BrowserService.Navigate(tabID, rawURL), '打开网页失败，请检查地址后重试。')
  }

  function reload(tabID: string): Promise<boolean> {
    return mutate(() => BrowserService.Reload(tabID), '刷新网页失败，请稍后重试。')
  }

  function goBack(tabID: string): Promise<boolean> {
    return mutate(() => BrowserService.GoBack(tabID), '返回上一个网页失败，请稍后重试。')
  }

  async function setZoomFactor(tabID: string, zoomFactor: number): Promise<boolean> {
    const applied = await mutate(() => BrowserService.SetZoomFactor(tabID, zoomFactor), '调整网页比例失败，请稍后重试。')
    if (!applied) await refresh()
    return applied
  }

  function enqueueSurface<T>(action: () => Promise<T>): Promise<T> {
    pendingSurfaceOperations += 1
    surfaceBusy.value = true
    const run = surfaceQueue.then(action, action)
    surfaceQueue = run.then(() => undefined, () => undefined)
    return run.finally(() => {
      pendingSurfaceOperations -= 1
      if (!pendingSurfaceOperations) surfaceBusy.value = false
    })
  }

  async function applySurfaceVisibility(visible: boolean, generation: number): Promise<void> {
    if (generation !== surfaceGeneration) return
    surfaceError.value = ''
    try {
      surface.value = await BrowserService.SetSurfaceVisible(visible)
    } catch (cause: unknown) {
      if (generation === surfaceGeneration) surfaceError.value = cleanUserFacingError(cause, '切换侧边栏网页显示失败，请稍后重试。')
    }
  }

  async function attachSurface(rect: BrowserSurfaceRectDTO): Promise<boolean> {
    const generation = surfaceGeneration
    return enqueueSurface(async () => {
      if (generation !== surfaceGeneration) return false
      surfaceError.value = ''
      try {
        surface.value = await BrowserService.AttachSurface(rect)
        if (generation !== surfaceGeneration) return false
        if (surface.value.attached && surface.value.visible !== surfaceCanBeVisible.value) {
          await applySurfaceVisibility(surfaceCanBeVisible.value, generation)
        }
        return surface.value.supported
      } catch (cause: unknown) {
        if (generation !== surfaceGeneration) return false
        surface.value = null
        surfaceError.value = cleanUserFacingError(cause, '无法在侧边栏显示网页，请在系统浏览器打开或重试。')
        return false
      }
    })
  }

  function setSurfaceVisible(visible: boolean): Promise<void> {
    const generation = surfaceGeneration
    return enqueueSurface(() => applySurfaceVisibility(visible, generation))
  }

  async function syncSurfaceVisibility(): Promise<void> {
    const current = surface.value
    if (!current?.attached) return
    const visible = surfaceCanBeVisible.value
    if (current.visible === visible && pendingSurfaceOperations === 0) return
    await setSurfaceVisible(visible)
  }

  function setSurfacePresented(presented: boolean): void {
    if (surfacePresented.value === presented) return
    surfacePresented.value = presented
    void syncSurfaceVisibility()
  }

  function setSurfaceOccluded(occluder: string, occluded: boolean): void {
    const key = occluder.trim()
    if (!key) return
    const count = surfaceOccluders.value[key] ?? 0
    const next = occluded ? count + 1 : Math.max(0, count - 1)
    if (next === count) return
    if (next > 0) surfaceOccluders.value[key] = next
    else delete surfaceOccluders.value[key]
    void syncSurfaceVisibility()
  }

  function clearSurface(): void {
    surfaceGeneration += 1
    surface.value = null
    surfaceError.value = ''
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
    status, tabs, activeTabId, revision, busy, error,
    surface, surfaceBusy, surfaceError, surfacePresented, surfaceOccluders, surfaceCanBeVisible,
    pendingOpenCount, webViewRevision, activatingTabId,
    activeTab, running,
    applySnapshot, refresh, ensureRunning, ensureOpen, openURL, openOrReuseURL, newTab, activateTab, closeTab,
    navigate, reload, goBack, setZoomFactor, attachSurface, setSurfaceVisible, syncSurfaceVisibility,
    setSurfacePresented, setSurfaceOccluded, clearSurface,
    startListening, stopListening,
  }
})
