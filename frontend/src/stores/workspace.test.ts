import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useWorkspaceStore } from './workspace'

vi.mock('./conversation', async () => {
  const { ref } = await import('vue')
  return { useConversationStore: () => ({ conversations: ref([]) }) }
})

describe('workspace pane state', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('returns narrow windows to chat when the workspace closes', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')

    store.setOpen(true)
    expect(store.open).toBe(true)
    expect(store.mobilePane).toBe('workspace')
    expect(store.tabs).toHaveLength(1)

    store.setOpen(false)
    expect(store.open).toBe(false)
    expect(store.mobilePane).toBe('chat')
  })

  it('keeps the root tab when the workspace is reopened', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')

    store.toggle()
    store.toggle()
    store.toggle()

    expect(store.open).toBe(true)
    expect(store.mobilePane).toBe('workspace')
    expect(store.tabs).toHaveLength(1)
  })
})
