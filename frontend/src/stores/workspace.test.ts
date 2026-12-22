import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useWorkspaceStore, DEFAULT_WORKSPACE_WIDTH, DEFAULT_FILE_TREE_WIDTH, MIN_FILE_TREE_WIDTH } from './workspace'

vi.mock('./conversation', async () => {
  const { ref } = await import('vue')
  return { useConversationStore: () => ({ conversations: ref([]) }) }
})

describe('workspace pane state', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('右侧工作区与文件树使用更宽的默认值', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')

    expect(store.width).toBe(DEFAULT_WORKSPACE_WIDTH)
    expect(store.state.fileTreeWidth).toBe(DEFAULT_FILE_TREE_WIDTH)
    expect(DEFAULT_WORKSPACE_WIDTH).toBe(560)
    expect(DEFAULT_FILE_TREE_WIDTH).toBe(260)
  })

  it('文件树宽度按会话和根隔离，并限制最小宽度', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')
    store.setFileTreeWidth(300)
    expect(store.state.fileTreeWidth).toBe(300)

    store.syncConversation('other', '/workspace')
    expect(store.state.fileTreeWidth).toBe(DEFAULT_FILE_TREE_WIDTH)
    store.syncConversation('conversation-1', '/workspace')
    expect(store.state.fileTreeWidth).toBe(300)

    store.syncConversation('conversation-1', '/other-workspace')
    expect(store.state.fileTreeWidth).toBe(DEFAULT_FILE_TREE_WIDTH)
    store.syncConversation('conversation-1', '/workspace')
    store.setFileTreeWidth(10)
    expect(store.state.fileTreeWidth).toBe(MIN_FILE_TREE_WIDTH)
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

  it('文件默认复用一个预览标签', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.openFile('docs/a.md')
    store.openFile('docs/b.md')

    expect(store.tabs).toHaveLength(1)
    expect(store.activeTab).toMatchObject({ id: 'file:preview', kind: 'file', path: 'docs/b.md', preview: true })
  })

  it('固定预览后保留独立文件并优先复用同路径固定标签', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.openFile('docs/a.md')
    expect(store.pinTab).toBeTypeOf('function')
    store.pinTab('file:preview')

    expect(store.activeTab).toMatchObject({ id: 'file:docs/a.md', path: 'docs/a.md', preview: false })
    store.openFile('docs/b.md')
    expect(store.tabs).toHaveLength(2)
    expect(store.activeTab).toMatchObject({ id: 'file:preview', path: 'docs/b.md', preview: true })

    store.openFile('docs/a.md')
    expect(store.tabs).toHaveLength(2)
    expect(store.activeTab?.id).toBe('file:docs/a.md')
    expect(store.tabs.find(tab => tab.id === 'file:preview')).toMatchObject({ path: 'docs/b.md' })
  })

  it('当前工作区变更和上下文保持单例', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.openDiff('docs/a.md')
    store.openDiff('docs/b.md')
    store.openContext()
    store.openContext()

    expect(store.tabs).toHaveLength(2)
    expect(store.tabs.filter(tab => tab.kind === 'diff' && !tab.runId)).toHaveLength(1)
    expect(store.tabs.find(tab => tab.kind === 'diff' && !tab.runId)).toMatchObject({ path: 'docs/b.md' })
    expect(store.tabs.filter(tab => tab.kind === 'context')).toHaveLength(1)
    expect(store.activeTab?.kind).toBe('context')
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

  it('换行偏好随审阅标签按会话和根隔离', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/a')
    store.openRunDiff('r1')
    store.toggleDiffWrap('diff:run:r1')
    expect(store.activeTab).toMatchObject({ kind: 'diff', wrap: true })

    store.openRunDiff('r2')
    expect(store.activeTab).toMatchObject({ kind: 'diff' })
    expect(store.activeTab).not.toHaveProperty('wrap')

    store.syncConversation('c', '/b')
    store.syncConversation('c', '/a')
    store.openRunDiff('r1')
    expect(store.activeTab).toMatchObject({ kind: 'diff', wrap: true })

    store.syncConversation('other', '/a')
    store.openRunDiff('r1')
    expect(store.activeTab).not.toHaveProperty('wrap')
  })
})
