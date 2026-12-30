// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useWorkspaceStore, DEFAULT_FILE_TREE_WIDTH, MIN_FILE_TREE_WIDTH, MIN_WORKSPACE_WIDTH } from './workspace'

vi.mock('./conversation', async () => {
  const { ref } = await import('vue')
  return { useConversationStore: () => ({ conversations: ref([]) }) }
})

describe('workspace pane state', () => {
  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
  })

  it('右侧工作区默认使用自动宽度，文件树使用固定默认值', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')

    expect(store.width).toBeNull()
    expect(store.state.fileTreeWidth).toBe(DEFAULT_FILE_TREE_WIDTH)
    expect(store.state.fileTreeCollapsed).toBe(true)
    expect(DEFAULT_FILE_TREE_WIDTH).toBe(260)
  })

  it('手动宽度按会话和根隔离，并在重启后恢复', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')
    store.setWidth(720)
    expect(store.width).toBe(720)

    store.syncConversation('other', '/workspace')
    expect(store.width).toBeNull()
    store.syncConversation('conversation-1', '/other-workspace')
    expect(store.width).toBeNull()
    store.syncConversation('conversation-1', '/workspace')
    expect(store.width).toBe(720)

    setActivePinia(createPinia())
    const restored = useWorkspaceStore()
    restored.syncConversation('conversation-1', '/workspace')
    expect(restored.width).toBe(720)
  })

  it('恢复默认会清除已保存的宽度偏好', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')
    store.setWidth(760)
    store.resetWidth()
    expect(store.width).toBeNull()

    setActivePinia(createPinia())
    const restored = useWorkspaceStore()
    restored.syncConversation('conversation-1', '/workspace')
    expect(restored.width).toBeNull()
  })

  it('忽略损坏或非法的本地宽度偏好', () => {
    localStorage.setItem('walle:workspace-widths', JSON.stringify({
      'conversation-1|/workspace|primary': 640,
      'conversation-2|/workspace|primary': 10,
      'conversation-3|/workspace|primary': '640',
    }))
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')
    expect(store.width).toBe(640)
    store.syncConversation('conversation-2', '/workspace')
    expect(store.width).toBeNull()
    store.syncConversation('conversation-3', '/workspace')
    expect(store.width).toBeNull()
  })

  it('宽度设置限制最小值并忽略非有限数值', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')
    store.setWidth(10)
    expect(store.width).toBe(MIN_WORKSPACE_WIDTH)
    store.setWidth(Number.NaN)
    store.setWidth(Number.POSITIVE_INFINITY)
    expect(store.width).toBe(MIN_WORKSPACE_WIDTH)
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

  it('文件树默认收起，手动展开后连续打开文件保持展开', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')
    expect(store.state.fileTreeCollapsed).toBe(true)

    store.setFileTreeCollapsed(false)
    store.openFile('docs/a.md')
    store.openFile('docs/b.md')
    expect(store.state.fileTreeCollapsed).toBe(false)

    store.syncConversation('other', '/workspace')
    expect(store.state.fileTreeCollapsed).toBe(true)
    store.syncConversation('conversation-1', '/workspace')
    expect(store.state.fileTreeCollapsed).toBe(false)

    store.syncConversation('conversation-1', '/other-workspace')
    expect(store.state.fileTreeCollapsed).toBe(true)
  })

  it('主动进入文件浏览时展开文件树', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')

    store.openFileBrowser()

    expect(store.state.fileTreeCollapsed).toBe(false)
    expect(store.activeTab).toMatchObject({ kind: 'file', path: '', preview: true })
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

  it('发送回执只清理原草稿及本次附件，不影响切换后的会话', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')
    store.setComposerDraft('相同的正文')
    store.addComposerPastedText('相同的长文本')
    const attachments = store.state.attachments
    attachments.push({ key: 1, name: 'sent.txt', size: 10, info: {
      id: 'sent', name: 'sent.txt', size: 10, width: 0, height: 0, mediaType: 'text/plain', delivery: 'inline',
    } })
    const sent = store.captureComposerDraft()
    attachments.push({ key: 2, name: 'staging.txt', size: 10 })

    store.syncConversation('other', '/workspace')
    store.setComposerDraft('相同的正文')
    store.addComposerPastedText('相同的长文本')
    store.consumeComposerDraft(sent, ['sent'])

    expect(store.state.composerDraft).toBe('相同的正文')
    expect(store.state.pastedTexts.map(item => item.text)).toEqual(['相同的长文本'])
    store.syncConversation('conversation-1', '/workspace')
    expect(store.state.composerDraft).toBe('')
    expect(store.state.pastedTexts).toEqual([])
    expect(store.state.attachments).toBe(attachments)
    expect(store.state.attachments.map(item => item.name)).toEqual(['staging.txt'])
  })

  it('释放会话重预览状态时保留草稿、附件和阅读位置', () => {
    const store = useWorkspaceStore()
    store.syncConversation('conversation-1', '/workspace')
    store.openFile('docs/a.md')
    store.setComposerDraft('未发送草稿')
    store.state.pastedTexts.push({ id: 1, text: '长文本' })
    store.setMessageScrollTop(123)

    store.releaseHeavyState('conversation-1')

    expect(store.tabs).toEqual([])
    expect(store.open).toBe(false)
    expect(store.state.composerDraft).toBe('未发送草稿')
    expect(store.state.pastedTexts).toEqual([{ id: 1, text: '长文本' }])
    expect(store.state.messageScrollTop).toBe(123)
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

describe('workspace browser tabs', () => {
  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
  })

  it('浏览器网页直接成为顶层工作区标签并替换临时占位', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.openBrowser()
    expect(store.activeTab).toMatchObject({ id: 'browser', kind: 'browser' })

    store.syncBrowserTabs([{ id: 'tab-1', title: '示例页面', url: 'https://example.com/' }], 'tab-1')

    expect(store.tabs).toHaveLength(1)
    expect(store.activeTab).toMatchObject({
      id: 'browser:tab-1', kind: 'browser', browserTabId: 'tab-1', title: '示例页面', url: 'https://example.com/',
    })
  })

  it('激活目标期间保留用户选中的工作区标签', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.syncBrowserTabs([
      { id: 'tab-1', title: '第一页', url: 'https://one.example/' },
      { id: 'tab-2', title: '第二页', url: 'https://two.example/' },
    ], 'tab-1')
    store.setActiveTab('browser:tab-2')

    store.syncBrowserTabs([
      { id: 'tab-1', title: '第一页', url: 'https://one.example/' },
      { id: 'tab-2', title: '第二页', url: 'https://two.example/' },
    ], 'tab-1', false, 'tab-2')

    expect(store.activeTab?.id).toBe('browser:tab-2')
  })

  it('多个网页保持独立顶层标签，关闭后同步移除', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.syncBrowserTabs([
      { id: 'tab-1', title: '第一页', url: 'https://one.example/' },
      { id: 'tab-2', title: '第二页', url: 'https://two.example/' },
    ], 'tab-1')

    expect(store.tabs.map((tab) => tab.id)).toEqual(['browser:tab-1', 'browser:tab-2'])
    store.syncBrowserTabs([{ id: 'tab-2', title: '第二页', url: 'https://two.example/' }], 'tab-2')
    expect(store.tabs.map((tab) => tab.id)).toEqual(['browser:tab-2'])
    expect(store.activeTab?.id).toBe('browser:tab-2')
  })

  it('新建网页占位不会因既有标签刷新而消失，只在新标签出现后替换', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.syncBrowserTabs([{ id: 'tab-1', title: '第一页', url: 'https://one.example/' }], 'tab-1')
    store.newBrowserTab()
    expect(store.tabs.map((tab) => tab.id)).toEqual(['browser:tab-1', 'browser'])

    store.syncBrowserTabs([{ id: 'tab-1', title: '第一页', url: 'https://one.example/' }], 'tab-1', true)
    expect(store.tabs.map((tab) => tab.id)).toEqual(['browser:tab-1', 'browser'])

    store.syncBrowserTabs([
      { id: 'tab-1', title: '第一页', url: 'https://one.example/' },
      { id: 'tab-2', title: '新页面', url: 'about:blank' },
    ], 'tab-2', false)
    expect(store.tabs.map((tab) => tab.id)).toEqual(['browser:tab-1', 'browser:tab-2'])
    expect(store.activeTab?.id).toBe('browser:tab-2')
  })
})

describe('workspace composer code selections', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('将带来源的选区追加到当前会话草稿并请求聚焦', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    store.setComposerDraft('请解释')

    expect(store.addCodeSelectionToComposer({
      source: 'src/main.ts', language: 'typescript', startLine: 2, endLine: 3, text: 'const answer = 42',
    })).toBe(true)
    expect(store.state.composerDraft).toContain('请解释\n\n来源：src/main.ts:2-3')
    expect(store.state.composerDraft).toContain('```typescript\nconst answer = 42\n```')
    expect(store.composerFocusRequest).toBe(1)
  })

  it('选区草稿按会话隔离且重复添加不产生副本', () => {
    const store = useWorkspaceStore()
    store.syncConversation('c', '/repo')
    const selection = { source: 'a.go', startLine: 1, endLine: 1, text: 'package main' }
    store.addCodeSelectionToComposer(selection)
    const draft = store.state.composerDraft

    expect(store.addCodeSelectionToComposer(selection)).toBe(false)
    expect(store.state.composerDraft).toBe(draft)
    expect(store.composerFocusRequest).toBe(1)

    store.syncConversation('other', '/repo')
    expect(store.state.composerDraft).toBe('')
    store.syncConversation('c', '/repo')
    expect(store.state.composerDraft).toBe(draft)
  })

  it('没有活跃会话或空选区时不修改草稿', () => {
    const store = useWorkspaceStore()
    expect(store.addCodeSelectionToComposer({ source: 'a.go', text: 'package main' })).toBe(false)
    store.syncConversation('c', '/repo')
    expect(store.addCodeSelectionToComposer({ source: 'a.go', text: '' })).toBe(false)
    expect(store.state.composerDraft).toBe('')
    expect(store.composerFocusRequest).toBe(0)
  })
})
