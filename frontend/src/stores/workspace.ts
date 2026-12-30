import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type { GoalEvidenceDTO } from '@/api'
import type { DraftAttachment, PastedText } from '@/composables/attachments'
import { MIN_WORKSPACE_WIDTH, normalizeWorkspaceWidthPreference } from '../composables/workspacePaneLayout'
import { appendComposerCodeSelection, type ComposerCodeSelection } from '../composables/composerCodeSelection'
import { useConversationStore } from './conversation'
import { registerMemoryDiagnostics } from '../composables/memoryDiagnostics'

export { DEFAULT_WORKSPACE_WIDTH, MIN_WORKSPACE_WIDTH } from '../composables/workspacePaneLayout'

export type WorkspaceTab =
  | { id: string; kind: 'file'; path: string; preview?: boolean }
  | { id: string; kind: 'artifact'; artifactId: string; version?: number; title?: string; type?: string }
  | { id: string; kind: 'run'; runId: string }
  | { id: string; kind: 'evidence'; evidence: GoalEvidenceDTO }
  | DiffTab
  | { id: string; kind: 'context' }
  | { id: string; kind: 'browser'; browserTabId?: string; title?: string; url?: string }

export type DiffTab = {
  id: string; kind: 'diff'; runId?: string; path?: string; category?: string
  scope?: 'snapshot' | 'related' | 'all'; expanded?: string[]; scrollTop?: number; navigation?: number; wrap?: boolean
}

export type ContextSection = 'context' | 'session'
export type ContextHistoryRole = '' | 'user' | 'assistant' | 'tool'

interface ContextViewState {
  section: ContextSection
  navigation: number
  navigationApplied: number
  scrollTop: number
  historyRole: ContextHistoryRole
  historyPage: number
}

export interface WorkspaceViewState {
  rootKey: string
  width: number | null
  fileTreeWidth: number
  fileTreeCollapsed: boolean
  maximized: boolean
  open: boolean
  mobilePane: 'chat' | 'workspace'
  tabs: WorkspaceTab[]
  activeTabId: string | null
  composerDraft: string
  attachments: DraftAttachment[]
  pastedTexts: PastedText[]
  messageScrollTop: number | null
}

type ComposerDraftSnapshot = {
  source: WorkspaceViewState
  text: string
  pastedTextIds: number[]
}

type WithoutId<T> = T extends unknown ? Omit<T, 'id'> : never
type WorkspaceTabInput = WithoutId<WorkspaceTab>
type FileTab = Extract<WorkspaceTab, { kind: 'file' }>

export const MIN_FILE_TREE_WIDTH = 180
export const DEFAULT_FILE_TREE_WIDTH = 260

const WORKSPACE_WIDTH_STORAGE_KEY = 'walle:workspace-widths'

function readWorkspaceWidthPreferences(): Record<string, number> {
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(WORKSPACE_WIDTH_STORAGE_KEY) ?? '{}')
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    const preferences: Record<string, number> = {}
    for (const [key, value] of Object.entries(parsed)) {
      const width = normalizeWorkspaceWidthPreference(value)
      if (width !== null) preferences[key] = width
    }
    return preferences
  } catch {
    // 本地偏好损坏或存储不可用时，回退到随窗口计算的自动宽度。
    return {}
  }
}

function writeWorkspaceWidthPreferences(preferences: Record<string, number>): void {
  try {
    localStorage.setItem(WORKSPACE_WIDTH_STORAGE_KEY, JSON.stringify(preferences))
  } catch {
    // 保存失败只影响下次启动恢复，当前窗口的拖拽与键盘调整仍然有效。
  }
}

function normalizePath(path: string): string {
  return path.replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
}

function tabId(tab: WorkspaceTabInput): string {
  switch (tab.kind) {
    case 'file': return tab.preview ? 'file:preview' : `file:${normalizePath(tab.path)}`
    case 'artifact': return `artifact:${tab.artifactId}:${tab.version ?? 'current'}`
    case 'run': return `run:${tab.runId}`
    case 'evidence': return `evidence:${tab.evidence.id}`
    case 'diff': return tab.runId ? `diff:run:${tab.runId}` : 'diff:current'
    case 'context': return 'context'
    case 'browser': return tab.browserTabId ? `browser:${tab.browserTabId}` : 'browser'
  }
}

export const useWorkspaceStore = defineStore('workspace', () => {
  const conversationStore = useConversationStore()
  const states = ref<Record<string, WorkspaceViewState>>({})
  const widthPreferences = ref<Record<string, number>>(readWorkspaceWidthPreferences())
  const activeConversationId = ref<string | null>(null)
  const activeRootKey = ref('unbound')
  const selectedRootId = ref('primary')
  const composerFocusRequest = ref(0)
  const contextStates = ref<Record<string, ContextViewState>>({})
  const latestRoot = new Map<string, string>()
  const latestSelectedRoot = new Map<string, string>()
  let nextPastedTextId = 0

  const activeConversation = computed(() => conversationStore.activeConversation)
  const reviewTurns = computed(() => {
    const messages = conversationStore.messages?.[activeConversationId.value ?? ''] ?? []
    let turn = 0
    return messages.flatMap(message => {
      if (message.role === 'user') turn++
      if (message.role !== 'assistant' || !message.runId) return []
      if (!turn) turn = 1
      return [{ id: message.runId, messageId: message.id, turn }]
    })
  })
  const stateKey = computed(() => `${activeConversationId.value ?? 'none'}|${activeRootKey.value}|${selectedRootId.value}`)
  const state = computed<WorkspaceViewState>(() => {
    const key = stateKey.value
    if (!states.value[key]) {
      states.value[key] = {
        rootKey: activeRootKey.value, width: widthPreferences.value[key] ?? null, fileTreeWidth: DEFAULT_FILE_TREE_WIDTH,
        fileTreeCollapsed: true, maximized: false, open: false, mobilePane: 'chat',
        tabs: [], activeTabId: null, composerDraft: '', attachments: [], pastedTexts: [], messageScrollTop: null,
      }
    }
    return states.value[key]
  })
  const open = computed(() => state.value.open)
  const width = computed(() => state.value.width)
  const tabs = computed(() => state.value.tabs)
  const activeTab = computed(() => tabs.value.find((tab) => tab.id === state.value.activeTabId) ?? null)
  const mobilePane = computed(() => state.value.mobilePane)
  const contextView = computed(() => {
    const key = activeConversationId.value ?? ''
    if (!contextStates.value[key]) {
      contextStates.value[key] = { section: 'context', navigation: 0, navigationApplied: 0, scrollTop: 0, historyRole: '', historyPage: 0 }
    }
    return contextStates.value[key]
  })

  function syncConversation(conversationId: string | null, rootKey: string): void {
    const previousRoot = conversationId ? latestRoot.get(conversationId) : undefined
    const previousSelected = conversationId ? latestSelectedRoot.get(conversationId) ?? 'primary' : 'primary'
    const previous = previousRoot ? states.value[conversationId + '|' + previousRoot + '|' + previousSelected] : undefined
    activeConversationId.value = conversationId
    activeRootKey.value = rootKey || 'unbound'
    selectedRootId.value = 'primary'
    const next = state.value
    if (conversationId) {
      latestRoot.set(conversationId, activeRootKey.value)
      latestSelectedRoot.set(conversationId, selectedRootId.value)
    }
    if (previous && previous !== next) {
      const context = previous.tabs.find((tab) => tab.kind === 'context')
      if (context && !next.tabs.some((tab) => tab.kind === 'context')) next.tabs.push(context)
      if (context && previous.activeTabId === context.id) {
        next.activeTabId = context.id
        next.open = previous.open
        next.mobilePane = previous.mobilePane
      }
    }
  }

  function setSelectedRoot(rootID: string): void {
    selectedRootId.value = rootID || 'primary'
    if (activeConversationId.value) latestSelectedRoot.set(activeConversationId.value, selectedRootId.value)
  }

  function removeRootState(conversationId: string, rootKey: string, rootID: string): void {
    const key = `${conversationId}|${rootKey}|${rootID}`
    delete states.value[key]
    if (widthPreferences.value[key]) {
      delete widthPreferences.value[key]
      writeWorkspaceWidthPreferences(widthPreferences.value)
    }
    if (activeConversationId.value === conversationId && selectedRootId.value === rootID) selectedRootId.value = 'primary'
  }

  function setOpen(value: boolean): void {
    state.value.open = value
    if (value) {
      if (tabs.value.length === 0) addTab({ kind: 'file', path: '', preview: true })
      state.value.mobilePane = 'workspace'
    } else {
      state.value.maximized = false
      state.value.mobilePane = 'chat'
    }
  }

  function toggle(): void { setOpen(!open.value) }

  function setWidth(value: number): void {
    if (!Number.isFinite(value)) return
    const width = Math.max(MIN_WORKSPACE_WIDTH, Math.round(value))
    state.value.width = width
    widthPreferences.value[stateKey.value] = width
    writeWorkspaceWidthPreferences(widthPreferences.value)
  }

  function resetWidth(): void {
    state.value.width = null
    delete widthPreferences.value[stateKey.value]
    writeWorkspaceWidthPreferences(widthPreferences.value)
  }

  function setFileTreeWidth(value: number): void {
    if (Number.isFinite(value)) state.value.fileTreeWidth = Math.max(MIN_FILE_TREE_WIDTH, Math.round(value))
  }

  function setFileTreeCollapsed(value: boolean): void {
    state.value.fileTreeCollapsed = value
  }

  function setMobilePane(value: 'chat' | 'workspace'): void {
    state.value.mobilePane = value
    if (value === 'workspace') state.value.open = true
  }

  function addTab(tab: WorkspaceTabInput | WorkspaceTab): WorkspaceTab {
    const id = 'id' in tab ? tab.id : tabId(tab)
    const existing = tabs.value.find((entry) => entry.id === id)
    if (existing) {
      if (existing.kind === 'artifact' && tab.kind === 'artifact') {
        existing.title = tab.title ?? existing.title
        existing.type = tab.type ?? existing.type
      }
      state.value.activeTabId = existing.id
      return existing
    }
    const created = { ...tab, id } as WorkspaceTab
    tabs.value.push(created)
    state.value.activeTabId = created.id
    return created
  }

  function openFile(path: string): void {
    const normalized = normalizePath(path)
    const pinned = tabs.value.find((tab): tab is FileTab => tab.kind === 'file' && !tab.preview && tab.path === normalized)
    const preview = tabs.value.find((tab): tab is FileTab => tab.kind === 'file' && tab.preview === true)
    if (pinned) state.value.activeTabId = pinned.id
    else if (preview) {
      preview.path = normalized
      state.value.activeTabId = preview.id
    } else addTab({ kind: 'file', path: normalized, preview: true })
    setOpen(true)
  }

  function pinTab(id: string): void {
    const tab = tabs.value.find(entry => entry.id === id)
    if (tab?.kind !== 'file' || !tab.preview || !tab.path) return
    tab.preview = false
    tab.id = tabId({ kind: 'file', path: tab.path })
    state.value.activeTabId = tab.id
  }

  function openPrimaryFile(path: string): void {
    setSelectedRoot('primary')
    openFile(path)
  }

  function openFileBrowser(): void {
    state.value.fileTreeCollapsed = false
    openFile('')
  }

  function openArtifact(artifactId: string, version?: number, title?: string, type?: string): void {
    addTab({ kind: 'artifact', artifactId, version, title, type })
    setOpen(true)
  }

  function openRun(runId: string): void {
    if (!runId) return
    addTab({ kind: 'run', runId })
    setOpen(true)
  }

  function openEvidence(evidence: GoalEvidenceDTO): void {
    addTab({ kind: 'evidence', evidence })
    setOpen(true)
  }

  function openDiff(path = '', category = 'all'): void {
    setSelectedRoot('primary')
    const tab = addTab({ kind: 'diff', path: normalizePath(path), category }) as DiffTab
    Object.assign(tab, { path: normalizePath(path), category })
    setOpen(true)
  }

  function openRunDiff(runId: string, path = ''): void {
    if (!runId || !activeConversationId.value) return
    setSelectedRoot('primary')
    const tab = addTab({ kind: 'diff', runId, scope: 'snapshot' }) as DiffTab
    if (path || tab.scope !== 'snapshot') {
      if (tab.scope !== 'snapshot') tab.expanded = undefined
      Object.assign(tab, { path, scope: 'snapshot', category: 'snapshot', scrollTop: 0 })
      tab.navigation = (tab.navigation ?? 0) + 1
    }
    setOpen(true)
  }

  function openContext(section: ContextSection = 'context'): void {
    if (!activeConversationId.value) return
    contextView.value.section = section
    contextView.value.navigation++
    setMobilePane('workspace')
    addTab({ kind: 'context' })
  }

  function openBrowser(): void {
    const active = tabs.value.find((tab) => tab.id === state.value.activeTabId)
    const existing = active?.kind === 'browser' && active.browserTabId
      ? active
      : tabs.value.find((tab): tab is Extract<WorkspaceTab, { kind: 'browser' }> => tab.kind === 'browser' && !!tab.browserTabId)
    if (existing) {
      state.value.activeTabId = existing.id
      setOpen(true)
      return
    }
    addTab({ kind: 'browser' })
    setOpen(true)
  }

  function newBrowserTab(): void {
    const placeholder = tabs.value.find((tab): tab is Extract<WorkspaceTab, { kind: 'browser' }> => tab.kind === 'browser' && !tab.browserTabId)
    if (placeholder) state.value.activeTabId = placeholder.id
    else addTab({ kind: 'browser' })
    setOpen(true)
  }

  /** 将受管浏览器标签投影为当前会话的顶层工作区标签，避免出现第二层标签栏。 */
  function syncBrowserTabs(
    browserTabs: Array<{ id: string; title?: string; url?: string }>,
    activeTabId: string,
    pendingOpen = false,
    activatingTabId = '',
  ): void {
    const nextIds = new Set(browserTabs.map((tab) => tab.id))
    const current = tabs.value.find((tab) => tab.id === state.value.activeTabId)
    const currentBrowserId = current?.kind === 'browser' ? current.browserTabId : undefined
    const currentPlaceholder = current?.kind === 'browser' && !current.browserTabId
    const view = state.value

    view.tabs = view.tabs.filter((tab) => tab.kind !== 'browser' || !tab.browserTabId || nextIds.has(tab.browserTabId))
    if (!pendingOpen && activeTabId) {
      const placeholderIndex = view.tabs.findIndex((tab) => tab.kind === 'browser' && !tab.browserTabId)
      if (placeholderIndex >= 0) view.tabs.splice(placeholderIndex, 1)
    }
    for (const browserTab of browserTabs) {
      const id = `browser:${browserTab.id}`
      let tab = view.tabs.find((entry): entry is Extract<WorkspaceTab, { kind: 'browser' }> => entry.kind === 'browser' && entry.browserTabId === browserTab.id)
      if (!tab) {
        tab = { id, kind: 'browser', browserTabId: browserTab.id }
        view.tabs.push(tab)
      }
      tab.title = browserTab.title
      tab.url = browserTab.url
    }
    const currentExists = !currentBrowserId || nextIds.has(currentBrowserId)
    const shouldFollowActive = pendingOpen
      ? !currentPlaceholder
      : !current || current.kind !== 'browser' || currentPlaceholder || !currentExists
    const preserveActivationSelection = !!activatingTabId && current?.kind === 'browser' && currentExists
    if (!preserveActivationSelection && activeTabId && shouldFollowActive) view.activeTabId = `browser:${activeTabId}`
    if (view.activeTabId && !view.tabs.some((tab) => tab.id === view.activeTabId)) {
      const index = Math.max(0, view.tabs.findIndex((tab) => tab.kind === 'browser'))
      view.activeTabId = view.tabs[Math.min(index, view.tabs.length - 1)]?.id ?? null
    }
    if (!view.tabs.length) {
      view.activeTabId = null
      view.open = false
      view.maximized = false
      view.mobilePane = 'chat'
    }
  }

  function setActiveTab(id: string): void {
    if (tabs.value.some((tab) => tab.id === id)) state.value.activeTabId = id
  }

  function toggleDiffWrap(id: string): void {
    const tab = tabs.value.find((entry) => entry.id === id)
    if (tab?.kind === 'diff') tab.wrap = !(tab.wrap ?? false)
  }

  function closeTab(id: string): void {
    const index = tabs.value.findIndex((tab) => tab.id === id)
    if (index < 0) return
    tabs.value.splice(index, 1)
    if (!tabs.value.length) setOpen(false)
    if (state.value.activeTabId === id) {
      state.value.activeTabId = tabs.value[Math.min(index, tabs.value.length - 1)]?.id ?? null
    }
  }

  function setComposerDraft(value: string): void { state.value.composerDraft = value }
  function addComposerPastedText(text: string): void {
    state.value.pastedTexts.push({ id: ++nextPastedTextId, text })
  }
  function captureComposerDraft(): ComposerDraftSnapshot {
    const source = state.value
    return { source, text: source.composerDraft, pastedTextIds: source.pastedTexts.map(item => item.id) }
  }
  function consumeComposerDraft({ source, text, pastedTextIds }: ComposerDraftSnapshot, attachmentIds: string[] = []): void {
    // 发送回执可能晚于输入框重挂载或会话切换，只清理原草稿中本次发送的内容。
    if (source.composerDraft === text) source.composerDraft = ''
    if (pastedTextIds.length) {
      const sent = new Set(pastedTextIds)
      source.pastedTexts = source.pastedTexts.filter(item => !sent.has(item.id))
    }
    if (!attachmentIds.length) return
    // 附件暂存可能仍引用原列表，不能替换列表。
    for (let index = source.attachments.length - 1; index >= 0; index--) {
      const id = source.attachments[index].info?.id
      if (id && attachmentIds.includes(id)) source.attachments.splice(index, 1)
    }
  }
  function addCodeSelectionToComposer(selection: ComposerCodeSelection): boolean {
    if (!activeConversationId.value) return false
    const next = appendComposerCodeSelection(state.value.composerDraft, selection)
    if (next === state.value.composerDraft) return false
    state.value.composerDraft = next
    composerFocusRequest.value += 1
    return true
  }
  function clearComposerDraft(key: string, expected: string): boolean {
    const draftState = states.value[key]
    if (!draftState || draftState.composerDraft !== expected) return false
    draftState.composerDraft = ''
    return true
  }
  function setMessageScrollTop(value: number): void { state.value.messageScrollTop = Math.max(0, value) }

  /** 仅释放预览与标签等重状态；草稿、附件、粘贴文本和阅读位置必须原样保留。 */
  function releaseHeavyState(conversationId: string): void {
    const prefix = `${conversationId}|`
    for (const [key, view] of Object.entries(states.value)) {
      if (!key.startsWith(prefix)) continue
      view.tabs = []
      view.activeTabId = null
      view.open = false
      view.maximized = false
      view.mobilePane = 'chat'
      view.fileTreeCollapsed = true
    }
    delete contextStates.value[conversationId]
  }

  registerMemoryDiagnostics('workspace', () => ({
    states: Object.keys(states.value).length,
    tabs: Object.values(states.value).reduce((total, state) => total + state.tabs.length, 0),
    contextStates: Object.keys(contextStates.value).length,
    drafts: Object.values(states.value).filter(state => state.composerDraft.length > 0).length,
    attachments: Object.values(states.value).reduce((total, state) => total + state.attachments.length, 0),
  }))

  return {
    states, activeConversationId, activeRootKey, selectedRootId, composerFocusRequest, activeConversation, stateKey, state, contextView,
    open, width, tabs, activeTab, mobilePane, reviewTurns,
    syncConversation, setSelectedRoot, removeRootState, setOpen, toggle, setWidth, resetWidth, setFileTreeWidth, setFileTreeCollapsed, setMobilePane, addTab,
    openFile, openPrimaryFile, openFileBrowser, pinTab, openArtifact, openRun, openEvidence, openDiff, openRunDiff, openContext, openBrowser, newBrowserTab, syncBrowserTabs, setActiveTab, closeTab,
    toggleDiffWrap, setComposerDraft, addComposerPastedText, captureComposerDraft, consumeComposerDraft,
    addCodeSelectionToComposer, clearComposerDraft, setMessageScrollTop, releaseHeavyState,
  }
})
