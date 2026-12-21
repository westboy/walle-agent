import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { ChatService, ProjectService, type ConversationPageDTO, type ConversationSummaryDTO } from '@/api'
import { useConversationStore } from './conversation'
import { CONVERSATION_PAGE_SIZE, sidebarConversationItems } from './conversationNavigation'

vi.mock('@/api', () => ({
  ChatService: {
    ListConversationPage: vi.fn(),
    GetConversation: vi.fn(),
    ListMessages: vi.fn(),
    GetConversationTitle: vi.fn(),
  },
  ProjectService: { ListProjects: vi.fn() },
  CompareService: {},
  ConfigService: {},
  Dialogs: {},
  Events: { On: vi.fn() },
  SkillService: {},
}))

function row(id: string, projectId = '', day = 1): ConversationSummaryDTO {
  return {
    id, title: id, projectId, modelRef: 'p::m', workspacePath: '', workspaceMode: 'unbound',
    effectiveWorkspace: '', presetId: 'standard', pinned: false,
    updatedAt: new Date(Date.UTC(2026, 11, day)).toISOString(),
  } as ConversationSummaryDTO
}

function page(items: ConversationSummaryDTO[], hasMore = false, nextCursor = ''): ConversationPageDTO {
  return { items, hasMore, nextCursor } as ConversationPageDTO
}

describe('conversation sidebar pagination', () => {
  let pinia: Pinia

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    vi.clearAllMocks()
    vi.mocked(ChatService.ListMessages).mockResolvedValue([])
    vi.mocked(ChatService.GetConversationTitle).mockResolvedValue('新对话')
    vi.mocked(ProjectService.ListProjects).mockResolvedValue([])
  })

  afterEach(() => disposePinia(pinia))

  it('启动只读取独立对话首页，折叠项目不查询会话', async () => {
    const dialogues = Array.from({ length: 25 }, (_, index) => row(`d-${index}`, '', index + 1))
    const projectRows = Array.from({ length: 25 }, (_, index) => row(`p-${index}`, 'project', index + 1))
    vi.mocked(ProjectService.ListProjects).mockResolvedValue([{ id: 'project', name: '项目', closed: false } as never])
    vi.mocked(ChatService.ListConversationPage).mockImplementation((async (request) => {
      if (request.scope === 'dialogues') return page(dialogues.slice(0, 10), true, 'next-dialogues')
      if (request.scope === 'recent_visible') return page([dialogues[24]])
      if (request.scope === 'project') return page(projectRows.slice(0, 10), true, 'next-project')
      return page([])
    }) as unknown as typeof ChatService.ListConversationPage)
    vi.mocked(ChatService.GetConversation).mockImplementation((async (id) => ({ ...(dialogues.find((item) => item.id === id) ?? row(id)) } as never)) as unknown as typeof ChatService.GetConversation)

    const store = useConversationStore()
    await store.loadConversations()

    expect(store.conversations.filter((item) => !item.projectId)).toHaveLength(11)
    expect(store.conversationGroups.dialogues).toMatchObject({ loaded: true, hasMore: true, cursor: 'next-dialogues' })
    expect(vi.mocked(ChatService.ListConversationPage).mock.calls.some(([request]) => request.scope === 'project')).toBe(false)

    await store.ensureConversationGroupLoaded('project:project')
    expect(store.conversations.filter((item) => item.projectId === 'project')).toHaveLength(10)
    expect(vi.mocked(ChatService.ListConversationPage).mock.calls.some(([request]) => request.scope === 'project')).toBe(true)
  })

  it('加载更多使用游标追加并去重，成功后清除没有更多状态', async () => {
    const first = Array.from({ length: 10 }, (_, index) => row(`d-${index}`, '', 20 - index))
    const second = Array.from({ length: 10 }, (_, index) => row(`d-${index + 10}`, '', 10 - index))
    vi.mocked(ChatService.ListConversationPage).mockImplementation((async (request) => {
      if (request.scope === 'dialogues' && !request.cursor) return page(first, true, 'cursor-2')
      if (request.scope === 'dialogues') return page([...second, first[0]], false)
      if (request.scope === 'recent_visible') return page([first[0]])
      return page([])
    }) as unknown as typeof ChatService.ListConversationPage)
    vi.mocked(ChatService.GetConversation).mockResolvedValue({ ...first[0] } as never)
    const store = useConversationStore()
    await store.loadConversations()

    await store.loadMoreConversationGroup('dialogues')

    expect(store.conversations).toHaveLength(20)
    expect(new Set(store.conversations.map((item) => item.id)).size).toBe(20)
    expect(store.conversationGroups.dialogues).toMatchObject({ loaded: true, hasMore: false, cursor: '' })
    expect(ChatService.ListConversationPage).toHaveBeenCalledWith(expect.objectContaining({ scope: 'dialogues', cursor: 'cursor-2', limit: CONVERSATION_PAGE_SIZE }))
  })

  it('首页失败后可以重试，并保留错误状态', async () => {
    vi.mocked(ChatService.ListConversationPage)
      .mockRejectedValueOnce(new Error('读取失败'))
      .mockResolvedValueOnce(page([row('d')]))
    const store = useConversationStore()

    await store.ensureConversationGroupLoaded('dialogues')
    expect(store.conversationGroups.dialogues).toMatchObject({ loaded: false, loading: false, error: '读取失败' })

    await store.ensureConversationGroupLoaded('dialogues')
    expect(store.conversationGroups.dialogues).toMatchObject({ loaded: true, loading: false, error: '', hasMore: false })
    expect(store.conversations.map((item) => item.id)).toEqual(['d'])
  })

  it('当前选中会话不在首页时仍由侧栏保留', () => {
    const rows = Array.from({ length: 12 }, (_, index) => row(`d-${index}`, '', 20 - index))
    const visible = sidebarConversationItems(rows, 'd-11')
    expect(visible).toHaveLength(11)
    expect(visible.some((item) => item.id === 'd-11')).toBe(true)
    expect(sidebarConversationItems(rows, 'd-11', rows.length)).toHaveLength(12)
  })

  it('显式打开未加载会话时按 ID 读取完整详情并加入导航缓存', async () => {
    const remote = row('remote')
    vi.mocked(ChatService.GetConversation).mockResolvedValue({ ...remote, systemPrompt: '完整详情' } as never)
    const store = useConversationStore()

    await store.selectConversation('remote')

    expect(ChatService.GetConversation).toHaveBeenCalledWith('remote')
    expect(store.conversations.some((item) => item.id === 'remote')).toBe(true)
    expect(store.activeConversation).toMatchObject({ id: 'remote', systemPrompt: '完整详情' })
  })
})
