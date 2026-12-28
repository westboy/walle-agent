// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import ComposerNotices, { type ComposerNoticeItem } from './ComposerNotices.vue'

let app: App | undefined
let host: HTMLDivElement

async function mount(items: ComposerNoticeItem[]) {
  const dismiss = vi.fn()
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({
    render: () => h(ComposerNotices, { items, onDismiss: dismiss }),
  })
  app.mount(host)
  await nextTick()
  return dismiss
}

afterEach(() => {
  app?.unmount()
  app = undefined
  host?.remove()
})

describe('ComposerNotices', () => {
  it('用语义角色与色调区分错误和信息提示', async () => {
    await mount([
      { id: 'task-error', tone: 'error', title: '操作未完成', description: '请稍后重试。' },
      { id: 'plan-hint', tone: 'info', title: '补充计划 · 实施请从计划卡确认' },
    ])

    expect(host.querySelector('.composer-notices')?.getAttribute('role')).toBe('region')

    const error = host.querySelector('[data-notice-id="task-error"]')
    expect(error?.getAttribute('role')).toBe('alert')
    expect(error?.classList.contains('is-error')).toBe(true)
    expect(error?.textContent).toContain('操作未完成')
    expect(error?.textContent).toContain('请稍后重试。')

    const info = host.querySelector('[data-notice-id="plan-hint"]')
    expect(info?.getAttribute('role')).toBe('status')
    expect(info?.classList.contains('is-info')).toBe(true)
    expect(info?.textContent).toContain('补充计划 · 实施请从计划卡确认')
  })

  it('关闭按钮携带可访问名称并发出对应提示 ID', async () => {
    const dismiss = await mount([
      { id: 'task-error', tone: 'error', title: '操作未完成', description: '请稍后重试。' },
    ])

    const button = host.querySelector<HTMLButtonElement>('button')
    expect(button?.getAttribute('aria-label')).toBe('关闭提示：操作未完成')
    button!.click()
    await nextTick()

    expect(dismiss).toHaveBeenCalledExactlyOnceWith('task-error')
  })
})
