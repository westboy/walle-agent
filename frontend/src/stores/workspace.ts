import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { useConversationStore } from './conversation'

export type WorkspaceTab =
  | { id: string; kind: 'file'; path: string }
  | { id: string; kind: 'artifact'; artifactId: string; version?: number }
  | { id: string; kind: 'run'; runId: string }
  | { id: string; kind: 'diff'; path?: string; category?: string }

export interface WorkspaceViewState {
  rootKey: string
  width: number
  open: boolean
  mobilePane: 'chat' | 'workspace'
  tabs: WorkspaceTab[]
  activeTabId: string | null
  composerDraft: string
  messageScrollTop: number
}

type WithoutId<T> = T extends unknown ? Omit<T, 'id'> : never
type WorkspaceTabInput = WithoutId<WorkspaceTab>

export const MIN_WORKSPACE_WIDTH = 320
const DEFAULT_WIDTH = 460

function normalizePath(path: string): string {
  return path.replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
}

function tabId(tab: WorkspaceTabInput): string {
  switch (tab.kind) {
    case 'file': return `file:${normalizePath(tab.path)}`
    case 'artifact': return `artifact:${tab.artifactId}:${tab.version ?? 'current'}`
    case 'run': return `run:${tab.runId}`
    case 'diff': return `diff:${tab.category ?? 'all'}:${normalizePath(tab.path ?? '')}`
  }
}

export const useWorkspaceStore = defineStore('workspace', () => {
  const conversationStore = useConversationStore()
  const states = ref<Record<string, WorkspaceViewState>>({})
  const activeConversationId = ref<string | null>(null)
  const activeRootKey = ref('unbound')

  const activeConversation = computed(() =>
    conversationStore.conversations.find((entry) => entry.id === activeConversationId.value),
  )
  const stateKey = computed(() => `${activeConversationId.value ?? 'none'}|${activeRootKey.value}`)
  const state = computed<WorkspaceViewState>(() => {
    const key = stateKey.value
    if (!states.value[key]) {
      states.value[key] = {
        rootKey: activeRootKey.value, width: DEFAULT_WIDTH, open: false, mobilePane: 'chat',
        tabs: [], activeTabId: null, composerDraft: '', messageScrollTop: 0,
      }
    }
    return states.value[key]
  })
  const open = computed(() => state.value.open)
  const width = computed(() => state.value.width)
  const tabs = computed(() => state.value.tabs)
  const activeTab = computed(() => tabs.value.find((tab) => tab.id === state.value.activeTabId) ?? null)
  const mobilePane = computed(() => state.value.mobilePane)

  function syncConversation(conversationId: string | null, rootKey: string): void {
    activeConversationId.value = conversationId
    activeRootKey.value = rootKey || 'unbound'
    void state.value
  }

  function setOpen(value: boolean): void {
    state.value.open = value
    if (value && tabs.value.length === 0) addTab({ kind: 'file', path: '' })
    if (value) state.value.mobilePane = 'workspace'
  }

  function toggle(): void { setOpen(!open.value) }

  function setWidth(value: number): void {
    if (Number.isFinite(value)) state.value.width = Math.max(MIN_WORKSPACE_WIDTH, Math.round(value))
  }

  function setMobilePane(value: 'chat' | 'workspace'): void {
    state.value.mobilePane = value
    if (value === 'workspace') state.value.open = true
  }

  function addTab(tab: WorkspaceTabInput | WorkspaceTab): WorkspaceTab {
    const id = 'id' in tab ? tab.id : tabId(tab)
    const existing = tabs.value.find((entry) => entry.id === id)
    if (existing) {
      state.value.activeTabId = existing.id
      return existing
    }
    const created = { ...tab, id } as WorkspaceTab
    tabs.value.push(created)
    state.value.activeTabId = created.id
    return created
  }

  function openFile(path: string): void {
    setOpen(true)
    addTab({ kind: 'file', path: normalizePath(path) })
  }

  function openArtifact(artifactId: string, version?: number): void {
    setOpen(true)
    addTab({ kind: 'artifact', artifactId, version })
  }

  function openRun(runId: string): void {
    if (!runId) return
    setOpen(true)
    addTab({ kind: 'run', runId })
  }

  function openDiff(path = '', category = 'all'): void {
    setOpen(true)
    addTab({ kind: 'diff', path: normalizePath(path), category })
  }

  function setActiveTab(id: string): void {
    if (tabs.value.some((tab) => tab.id === id)) state.value.activeTabId = id
  }

  function closeTab(id: string): void {
    const index = tabs.value.findIndex((tab) => tab.id === id)
    if (index < 0) return
    tabs.value.splice(index, 1)
    if (state.value.activeTabId === id) {
      state.value.activeTabId = tabs.value[Math.min(index, tabs.value.length - 1)]?.id ?? null
    }
  }

  function setComposerDraft(value: string): void { state.value.composerDraft = value }
  function clearComposerDraft(key: string, expected: string): boolean {
    const draftState = states.value[key]
    if (!draftState || draftState.composerDraft !== expected) return false
    draftState.composerDraft = ''
    return true
  }
  function setMessageScrollTop(value: number): void { state.value.messageScrollTop = Math.max(0, value) }

  return {
    states, activeConversationId, activeRootKey, activeConversation, stateKey, state,
    open, width, tabs, activeTab, mobilePane,
    syncConversation, setOpen, toggle, setWidth, setMobilePane, addTab,
    openFile, openArtifact, openRun, openDiff, setActiveTab, closeTab,
    setComposerDraft, clearComposerDraft, setMessageScrollTop,
  }
})
