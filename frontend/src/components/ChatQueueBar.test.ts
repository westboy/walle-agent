// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import barSource from './ChatQueueBar.vue?raw'
import viewSource from '@/views/ChatView.vue?raw'
import { createApp, h, nextTick, type App } from 'vue'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import { useChatQueueStore } from '@/stores/chatQueue'
import ChatQueueBar from './ChatQueueBar.vue'

const api = vi.hoisted(() => ({
  GetChatQueue: vi.fn(),
  GetChatQueueItem: vi.fn(),
  MoveChatQueueItem: vi.fn(),
  DeleteChatQueueItem: vi.fn(),
  SetChatQueuePaused: vi.fn(),
  UpdateChatQueueItem: vi.fn(),
  ClearChatQueue: vi.fn(),
}))

vi.mock('@/api', () => ({
  ChatService: {
    GetChatQueue: api.GetChatQueue,
    GetChatQueueItem: api.GetChatQueueItem,
    MoveChatQueueItem: api.MoveChatQueueItem,
    DeleteChatQueueItem: api.DeleteChatQueueItem,
    SetChatQueuePaused: api.SetChatQueuePaused,
    UpdateChatQueueItem: api.UpdateChatQueueItem,
    ClearChatQueue: api.ClearChatQueue,
  },
}))

let app: App | null = null
let pinia: Pinia

function makeItem(id: string, extra: Record<string, unknown> = {}) {
  return {
    id, delivery: 'auto', state: 'queued', position: 1, revision: 2, contentPreview: `内容 ${id}`,
    attachmentCount: 0, allowedActions: ['up', 'down', 'top', 'edit', 'delete'], createdAt: 1, ...extra,
  }
}

async function flush() {
  for (let i = 0; i < 5; i++) { await Promise.resolve(); await nextTick() }
}

async function mountBar(conversationId: string | null = 'c1') {
  pinia = createPinia()
  setActivePinia(pinia)
  const host = document.createElement('div')
  document.body.appendChild(host)
  app = createApp({ render: () => h(ChatQueueBar, { conversationId }) })
  app.use(pinia)
  app.mount(host)
  await flush()
  return host
}

describe('ChatQueueBar', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    vi.clearAllMocks()
    api.GetChatQueue.mockResolvedValue({ conversationId: 'c1', revision: 4, paused: false, items: [makeItem('a'), makeItem('b', { delivery: 'steer' })] })
  })
  afterEach(() => { app?.unmount(); app = null })

  it('无等待项且未暂停时不显示', async () => {
    api.GetChatQueue.mockResolvedValue({ conversationId: 'c1', revision: 1, paused: false, items: [] })
    const host = await mountBar()
    expect(host.querySelector('.chat-queue-bar')).toBeNull()
  })

  it('无等待项即使处于暂停也不弹出空队列框', async () => {
    api.GetChatQueue.mockResolvedValue({ conversationId: 'c1', revision: 3, paused: true, pauseReason: 'run_failed', items: [] })
    const host = await mountBar()
    expect(host.querySelector('.chat-queue-bar')).toBeNull()
    expect(host.textContent).not.toContain('待执行 0 条')
  })

  it('执行失败且有剩余等待项时写明暂停后续条数', async () => {
    api.GetChatQueue.mockResolvedValue({
      conversationId: 'c1', revision: 4, paused: true, pauseReason: 'run_failed',
      items: [makeItem('a'), makeItem('b')],
    })
    const host = await mountBar()
    expect(host.querySelector('.chat-queue-bar')).not.toBeNull()
    expect(host.textContent).toContain('待执行 2 条')
    expect(host.textContent).toContain('上一条执行失败，已暂停后续 2 条')
  })

  it('显示插话标签与操作按钮，点击置顶调用 MoveChatQueueItem', async () => {
    api.MoveChatQueueItem.mockResolvedValue({ ok: true, snapshot: { conversationId: 'c1', revision: 5, paused: false, items: [makeItem('b', { delivery: 'steer' }), makeItem('a')] } })
    const host = await mountBar()
    expect(host.textContent).toContain('插话')
    expect(host.textContent).toContain('内容 a')
    const firstRow = host.querySelector('[data-queue-item="a"]')!
    firstRow.querySelector<HTMLButtonElement>('[data-item-action="top"]')!.click()
    await flush()
    expect(api.MoveChatQueueItem).toHaveBeenCalledWith(expect.objectContaining({ conversationId: 'c1', itemId: 'a', direction: 'top', expectedQueueRevision: 4 }))
  })

  it('暂停态显示原因与继续按钮，恢复调用 SetChatQueuePaused', async () => {
    api.GetChatQueue.mockResolvedValue({ conversationId: 'c1', revision: 6, paused: true, pauseReason: 'restart', items: [makeItem('a')] })
    api.SetChatQueuePaused.mockResolvedValue({ ok: true, snapshot: { conversationId: 'c1', revision: 7, paused: false, items: [makeItem('a')] } })
    const host = await mountBar()
    expect(host.textContent).toContain('应用已重启')
    host.querySelector<HTMLButtonElement>('[data-queue-action="resume"]')!.click()
    await flush()
    expect(api.SetChatQueuePaused).toHaveBeenCalledWith(expect.objectContaining({ conversationId: 'c1', paused: false }))
    expect(host.textContent).toContain('自动继续中')
  })

  it('编辑时按需读取完整正文并保存原有附件归属', async () => {
    api.GetChatQueueItem.mockResolvedValue({
      item: makeItem('a'), content: '完整正文内容',
      attachments: [{ id: 'att-1', name: 'a.txt', mediaType: 'text/plain', size: 3, source: 'new' }],
    })
    api.UpdateChatQueueItem.mockResolvedValue({ ok: true, snapshot: { conversationId: 'c1', revision: 9, paused: false, items: [makeItem('a')] } })
    const host = await mountBar()
    host.querySelector<HTMLButtonElement>('[data-item-action="edit"]')!.click()
    await flush()
    const textarea = host.querySelector<HTMLTextAreaElement>('.queue-edit-input')!
    expect(textarea.value).toBe('完整正文内容')
    textarea.value = '修改后的内容'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    host.querySelector<HTMLButtonElement>('[data-edit-action="save"]')!.click()
    await flush()
    expect(api.UpdateChatQueueItem).toHaveBeenCalledWith(expect.objectContaining({
      itemId: 'a', content: '修改后的内容', attachmentIds: ['att-1'],
    }))
  })

  it('编辑冻结详情修订并保留原执行参数，列表刷新后不使用新修订覆盖', async () => {
    api.GetChatQueueItem.mockResolvedValue({
      item: makeItem('a', { reasoningEffort: 'high', approvalMode: 'strict' }),
      content: '完整正文内容', queueRevision: 4,
      attachments: [{ id: 'att-1', name: 'a.txt', mediaType: 'text/plain', size: 3, source: 'new' }],
    })
    api.UpdateChatQueueItem.mockResolvedValue({ ok: true, snapshot: { conversationId: 'c1', revision: 10, paused: false, items: [makeItem('a', { revision: 3 })] } })
    const host = await mountBar()
    host.querySelector<HTMLButtonElement>('[data-item-action="edit"]')!.click()
    await flush()
    api.GetChatQueue.mockResolvedValue({ conversationId: 'c1', revision: 9, paused: false, items: [makeItem('a', { revision: 8 })] })
    await useChatQueueStore().refresh('c1')
    await nextTick()
    const textarea = host.querySelector<HTMLTextAreaElement>('.queue-edit-input')!
    textarea.value = '修改后的内容'
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    host.querySelector<HTMLButtonElement>('[data-edit-action="save"]')!.click()
    await flush()
    expect(api.UpdateChatQueueItem).toHaveBeenCalledWith(expect.objectContaining({
      conversationId: 'c1', itemId: 'a', expectedQueueRevision: 4, expectedItemRevision: 2,
      reasoningEffort: 'high', reasoningEffortSet: false, approvalMode: 'strict', approvalModeSet: false,
      attachmentIds: ['att-1'],
    }))
  })

  it('交接中项不展示编辑删除操作，只读呈现状态', async () => {
    api.GetChatQueue.mockResolvedValue({
      conversationId: 'c1', revision: 3, paused: false,
      items: [makeItem('locked', { state: 'interrupting', allowedActions: [] })],
    })
    const host = await mountBar()
    expect(host.textContent).toContain('正在调整当前运行')
    expect(host.querySelector('[data-item-action="edit"]')).toBeNull()
    expect(host.querySelector('[data-item-action="delete"]')).toBeNull()
  })

  it('单条队列只展示编辑删除，点击删除和暂停均正常触发后端', async () => {
    api.GetChatQueue.mockResolvedValue({
      conversationId: 'c1', revision: 4, paused: false,
      items: [makeItem('only', { allowedActions: ['edit', 'delete'] })],
    })
    api.DeleteChatQueueItem.mockResolvedValue({
      ok: true,
      snapshot: { conversationId: 'c1', revision: 5, paused: false, items: [] },
    })
    api.SetChatQueuePaused.mockResolvedValue({
      ok: true,
      snapshot: { conversationId: 'c1', revision: 6, paused: true, pauseReason: 'manual', items: [makeItem('only', { allowedActions: ['edit', 'delete'] })] },
    })
    const host = await mountBar()
    expect(host.querySelector('[data-item-action="up"]')).toBeNull()
    expect(host.querySelector('[data-item-action="down"]')).toBeNull()
    expect(host.querySelector('[data-item-action="top"]')).toBeNull()

    const pauseBtn = host.querySelector<HTMLButtonElement>('[data-queue-action="pause"]')!
    expect(pauseBtn.disabled).toBe(false)
    pauseBtn.click()
    await flush()
    expect(api.SetChatQueuePaused).toHaveBeenCalledWith(expect.objectContaining({ conversationId: 'c1', paused: true }))

    const deleteBtn = host.querySelector<HTMLButtonElement>('[data-item-action="delete"]')!
    expect(deleteBtn.disabled).toBe(false)
    deleteBtn.click()
    await flush()
    expect(api.DeleteChatQueueItem).toHaveBeenCalledWith(expect.objectContaining({ conversationId: 'c1', itemId: 'only' }))
  })
})

describe('ChatQueueBar 鼠标可点击性契约', () => {
  it('浮动输入区开启 pointer-events:none 时，队列卡片自身和 dock 白名单均开启点击', () => {
    expect(viewSource).toContain('pointer-events: none')
    expect(viewSource).toMatch(/\.composer-dock\s+:deep\(\.chat-queue-bar\)[^{]*\{\s*pointer-events:\s*auto/)
    const barStyle = barSource.split('<style scoped>')[1] ?? ''
    expect(barStyle).toMatch(/\.chat-queue-bar\s*\{[^}]*pointer-events:\s*auto/)
  })
})
