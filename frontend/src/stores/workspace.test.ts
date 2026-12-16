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

  it('按会话隔离并恢复长文本粘贴草稿', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')
    expect(store.state.pastedTexts).toEqual([])

    store.state.pastedTexts.push({ id: 1, text: '长文本' })
    store.syncConversation('other', '/workspace')
    expect(store.state.pastedTexts).toEqual([])
    store.syncConversation('conversation-1', '/workspace')
    expect(store.state.pastedTexts).toEqual([{ id: 1, text: '长文本' }])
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
  it('主根文件入口从附加根切回主根', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.setSelectedRoot('additional')
    store.openPrimaryFile('main.go')
    expect(store.selectedRootId).toBe('primary')
    expect(store.activeTab).toMatchObject({ kind: 'file', path: 'main.go' })
  })

  it('撤销附加根时删除对应标签状态', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.setSelectedRoot('additional')
    store.openFile('a.txt')
    expect(store.tabs).toHaveLength(1)
    store.removeRootState('c', '/repo', 'additional')
    store.setSelectedRoot('primary')
    store.setSelectedRoot('additional')
    expect(store.tabs).toHaveLength(0)
  })

  it('每轮复用审阅标签，按会话和根隔离展开状态与滚动位置', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/a')
    store.openRunDiff('r1', 'a.ts')
    store.openRunDiff('r1', 'b.ts')
    expect(store.tabs).toHaveLength(1)
    expect(store.activeTab).toMatchObject({ kind: 'diff', path: 'b.ts', scope: 'snapshot' })
    Object.assign(store.activeTab!, { expanded: ['snapshot:a.ts', 'snapshot:b.ts'], scrollTop: 175 })
    store.openRunDiff('r2')
    expect(store.tabs).toHaveLength(2)
    store.syncConversation('c', '/b')
    expect(store.tabs).toHaveLength(0)
    store.syncConversation('other', '/a')
    expect(store.tabs).toHaveLength(0)
    store.syncConversation('c', '/a')
    store.openRunDiff('r1')
    expect(store.activeTab).toMatchObject({ path: 'b.ts', expanded: ['snapshot:a.ts', 'snapshot:b.ts'], scrollTop: 175 })
    store.state.maximized = true
    store.setOpen(false)
    expect(store.state.maximized).toBe(false)
  })
})
