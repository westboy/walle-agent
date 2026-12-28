// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import ComposerBusyDialog from './ComposerBusyDialog.vue'

let app: App | undefined

function mount(props: { show: boolean; title: string; description?: string }): void {
  app = createApp({ render: () => h(ComposerBusyDialog, props) })
  app.mount(document.createElement('div'))
}

afterEach(() => {
  app?.unmount()
  app = undefined
  document.body.innerHTML = ''
})

describe('ComposerBusyDialog', () => {
  it('显示时把模态对话框挂在 body 上，说明标题与描述', async () => {
    mount({ show: true, title: '正在准备…', description: '正在确认完全访问授权范围，请稍候。' })
    await nextTick()

    const dialog = document.body.querySelector('[data-composer-busy] [role="dialog"]')
    expect(dialog?.getAttribute('aria-modal')).toBe('true')
    expect(dialog?.getAttribute('aria-busy')).toBe('true')
    expect(dialog?.textContent).toContain('正在准备…')
    expect(dialog?.textContent).toContain('正在确认完全访问授权范围，请稍候。')
    expect(dialog?.querySelector('.loading-ring')).not.toBeNull()
  })

  it('隐藏时不渲染任何内容', async () => {
    mount({ show: false, title: '正在准备…' })
    await nextTick()

    expect(document.body.querySelector('[data-composer-busy]')).toBeNull()
  })
})
