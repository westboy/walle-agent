// @vitest-environment happy-dom
import { createApp, createSSRApp, defineComponent, h, nextTick, type App } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SubagentDetailDialog from './SubagentDetailDialog.vue'

const state = vi.hoisted(() => ({
  detail: {
    parentConversationId: 'parent',
    subagent: {
      childRunId: 'child-run', childConversationId: 'child', brief: '核对子任务执行', status: 'done',
    } as { childRunId: string; childConversationId: string; brief: string; status: string; summary?: string },
  },
  listMessages: vi.fn().mockResolvedValue([]),
  close: vi.fn(),
}))

vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    get subagentDetail() { return state.detail },
    closeSubagentDetail: state.close,
  }),
}))
vi.mock('@/api', () => ({
  ChatService: { ListMessages: (...args: unknown[]) => state.listMessages(...args) },
}))
vi.mock('@/composables/useMarkdown', () => ({ renderMarkdown: (text: string) => text }))
vi.mock('./MarkdownContent.vue', () => ({ default: { props: ['source'], setup: (p: { source: string }) => () => h('div', p.source) } }))
vi.mock('./ExecutionTimeline.vue', () => ({ default: () => h('section', '执行时间线') }))

let mounted: App | undefined
let host: HTMLDivElement | undefined

async function mountDialog(): Promise<HTMLElement> {
  host = document.createElement('div')
  document.body.append(host)
  mounted = createApp(SubagentDetailDialog)
  mounted.component('NModal', defineComponent({ setup(_, { slots }) { return () => h('section', slots.default?.()) } }))
  mounted.component('NButton', (_, { slots }) => h('button', slots.default?.()))
  mounted.mount(host)
  for (let i = 0; i < 5; i++) {
    await Promise.resolve()
    await nextTick()
  }
  return host
}

describe('子任务执行详情', () => {
  beforeEach(() => {
    state.detail = {
      parentConversationId: 'parent',
      subagent: { childRunId: 'child-run', childConversationId: 'child', brief: '核对子任务执行', status: 'done' },
    }
    state.listMessages.mockReset().mockResolvedValue([])
  })

  afterEach(() => {
    mounted?.unmount()
    mounted = undefined
    host?.remove()
    host = undefined
    vi.useRealTimers()
  })

  it('在父会话弹窗中展示子任务身份与执行过程', async () => {
    const app = createSSRApp(SubagentDetailDialog)
    const modal = defineComponent({ setup(_, { slots }) { return () => h('section', slots.default?.()) } })
    app.component('NModal', modal)
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    const html = await renderToString(app)
    expect(html).toContain('核对子任务执行')
    expect(html).toContain('child-run')
    expect(html).toContain('执行过程')
    expect(html).toContain('执行时间线')
  })

  it('运行中在状态文字旁显示加载指示，完成后移除', async () => {
    state.detail.subagent.status = 'running'
    const runningEl = await mountDialog()

    const runningBadge = runningEl.querySelector('.detail-status')
    expect(runningBadge?.textContent).toBe('运行中')
    expect(runningBadge?.querySelector('.loading-ring')).not.toBeNull()

    mounted?.unmount()
    host?.remove()
    state.detail.subagent.status = 'done'
    const doneEl = await mountDialog()
    const doneBadge = doneEl.querySelector('.detail-status')
    expect(doneBadge?.textContent).toBe('已完成')
    expect(doneBadge?.querySelector('.loading-ring')).toBeNull()
  })

  it('结果未知时停止轮询，即使旧消息仍显示 streaming', async () => {
    vi.useFakeTimers()
    state.detail.subagent.status = 'unknown'
    state.listMessages.mockResolvedValue([{
      id: 'child-message', role: 'assistant', runId: 'child-run', status: 'streaming', createdAt: '', parts: [],
    }])
    const el = await mountDialog()

    const badge = el.querySelector('.detail-status')
    expect(badge?.textContent).toBe('结果未知')
    expect(badge?.querySelector('.loading-ring')).toBeNull()
    expect(state.listMessages).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(3_000)
    expect(state.listMessages).toHaveBeenCalledOnce()
  })

  it('加载失败正文显示固定中文，原始错误只放在收起的「技术详情」内并保留重试', async () => {
    state.listMessages.mockRejectedValue(new Error('SQLITE_CANTOPEN secret path stack trace'))
    const el = await mountDialog()

    const alert = el.querySelector('[role="alert"]')
    expect(alert).not.toBeNull()
    expect(alert?.textContent).toContain('子任务执行记录加载失败，请重试。')
    expect(alert?.textContent).toContain('重试')
    expect(alert?.querySelector('details')).not.toBeNull()
    expect(alert?.querySelector('details')?.hasAttribute('open')).toBe(false)
    expect(alert?.querySelector('summary')?.textContent).toBe('技术详情')
    expect(alert?.querySelector('details p')?.textContent).toBe('SQLITE_CANTOPEN secret path stack trace')
    const directText = [...(alert?.childNodes ?? [])].filter((n) => n.nodeType === Node.TEXT_NODE).map((n) => n.textContent).join('')
    expect(directText).not.toContain('SQLITE_CANTOPEN')
  })

  it('子任务失败时右上角状态显示「未完成」且非 done 绿色类，空技术细节不渲染 details', async () => {
    state.detail.subagent.status = 'failed'
    state.listMessages.mockRejectedValue(new Error(''))
    const el = await mountDialog()

    const badge = el.querySelector('.detail-status')
    expect(badge?.textContent).toBe('未完成')
    expect(badge?.classList.contains('done')).toBe(false)
    expect(badge?.classList.contains('failed')).toBe(true)
    expect(el.querySelector('.detail-error details')).toBeNull()
    expect(el.querySelector('.detail-error')?.textContent).toContain('子任务执行记录加载失败，请重试。')
  })
})
