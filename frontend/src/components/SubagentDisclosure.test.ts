// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import type { SubagentState } from '@/stores/conversation'
import SubagentDisclosure from './SubagentDisclosure.vue'

vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({ openSubagentDetail: vi.fn() }),
}))

describe('SubagentDisclosure 子任务状态与摘要展示', () => {
  let app: App | undefined
  let host: HTMLDivElement

  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    host.remove()
  })

  async function mountDisclosure(subagent: SubagentState): Promise<HTMLElement> {
    app = createApp({ render: () => h(SubagentDisclosure, { subagent, conversationId: 'parent' }) })
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    app.mount(host)
    await nextTick()
    return host
  }

  it('失败子任务显示「未完成」与 failed 状态类，展开摘要剥离旧 worktree 与模型指令', async () => {
    const el = await mountDisclosure({
      childRunId: 'child-1', childConversationId: 'child-conv', brief: '检查依赖',
      status: 'failed',
      summary: '【Worktree（agent/x）】ID: wt-999\ndiff --git a b\n+code\n\n已完成一半检查\n\n[子任务未正常完成：上下文超限；以上为该子任务已产生的文本与执行记录，请核对后继续，不要盲目原样重放]',
    })
    const badge = el.querySelector('.subagent-state')
    expect(badge?.textContent).toBe('未完成')
    expect(badge?.classList.contains('failed')).toBe(true)
    expect(badge?.classList.contains('done')).toBe(false)

    el.querySelector<HTMLButtonElement>('.subagent-trigger')?.click()
    await nextTick()

    const summary = el.querySelector('.subagent-content p')?.textContent ?? ''
    expect(summary).toContain('已完成一半检查')
    expect(summary).toContain('子任务未完成：上下文超限')
    expect(summary).not.toContain('wt-999')
    expect(summary).not.toContain('diff --git')
    expect(summary).not.toContain('不要盲目原样重放')
    expect(summary).not.toContain('[子任务')
  })

  it('结果未知显示中性警示态，不按运行中展示', async () => {
    const el = await mountDisclosure({
      childRunId: 'child-unknown', childConversationId: 'child-conv-unknown', brief: '结果未知任务',
      status: 'unknown', summary: '运行已结束，但未收到该子任务的结果。',
    })
    const badge = el.querySelector('.subagent-state')
    expect(badge?.textContent).toBe('结果未知')
    expect(badge?.classList.contains('unknown')).toBe(true)
    expect(badge?.classList.contains('running')).toBe(false)
  })

  it('成功子任务保持已完成标识与原有摘要', async () => {
    const el = await mountDisclosure({
      childRunId: 'child-2', childConversationId: 'child-conv-2', brief: '读取文档',
      status: 'done', summary: '已读完并总结要点。',
    })
    expect(el.querySelector('.subagent-state')?.textContent).toBe('已完成')
    el.querySelector<HTMLButtonElement>('.subagent-trigger')?.click()
    await nextTick()
    expect(el.querySelector('.subagent-content p')?.textContent).toBe('已读完并总结要点。')
  })
})
