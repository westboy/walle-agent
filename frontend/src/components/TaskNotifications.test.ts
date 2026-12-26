// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, reactive, type App } from 'vue'
import TaskNotifications from './TaskNotifications.vue'

const state = vi.hoisted(() => ({
  notifications: [] as Array<{ id: number; title: string; body: string; taskId?: string; conversationId?: string; runId?: string }>,
  warning: vi.fn((_options: { title?: string; content?: string; duration?: number }) => ({ destroy: vi.fn() })),
  success: vi.fn((_options: { title?: string; content?: string; duration?: number }) => ({ destroy: vi.fn() })),
  info: vi.fn((_options: { title?: string; content?: string; duration?: number }) => ({ destroy: vi.fn() })),
  messageError: vi.fn(),
  openTaskSource: vi.fn(),
}))

vi.mock('naive-ui', () => ({
  NButton: { name: 'NButton', setup: (_, { slots }) => () => slots.default?.() },
  useNotification: () => ({ warning: state.warning, success: state.success, info: state.info }),
  useMessage: () => ({ error: state.messageError }),
}))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({ get notifications() { return state.notifications } }),
}))
vi.mock('@/composables/useTaskSource', () => ({
  useTaskSource: () => ({ openTaskSource: state.openTaskSource }),
}))

describe('任务通知样式与标题匹配', () => {
  let app: App | undefined
  let host: HTMLDivElement

  beforeEach(() => {
    state.warning.mockClear()
    state.success.mockClear()
    state.info.mockClear()
    state.notifications = reactive([])
    host = document.createElement('div')
    document.body.append(host)
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    host.remove()
  })

  it('失败标题用 warning、完成用 success、取消与未知用 info，消费后清空队列', () => {
    state.notifications.push(
      { id: 1, title: '任务执行失败', body: '失败详情', conversationId: 'c1' },
      { id: 2, title: '任务完成', body: '完成详情', taskId: 't1' },
      { id: 3, title: '任务已取消', body: '取消详情' },
    )
    app = createApp(TaskNotifications)
    app.mount(host)

    expect(state.warning).toHaveBeenCalledTimes(1)
    expect(state.warning.mock.calls[0][0]).toMatchObject({ title: '任务执行失败', content: '失败详情', duration: 8000 })
    expect(state.success).toHaveBeenCalledTimes(1)
    expect(state.success.mock.calls[0][0]).toMatchObject({ title: '任务完成' })
    expect(state.info).toHaveBeenCalledTimes(1)
    expect(state.info.mock.calls[0][0]).toMatchObject({ title: '任务已取消' })
    expect(state.notifications).toHaveLength(0)
  })
})
