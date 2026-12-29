// @vitest-environment happy-dom
import { createPinia, setActivePinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import { defaultCompanionDesktopObservation, useCompanionStore } from '@/stores/companion'
import CompanionView from './CompanionView.vue'

vi.mock('@/api', () => ({ CompanionService: {}, Events: {} }))

async function renderCompanion(withBubble = false) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const companion = useCompanionStore()
  if (withBubble) {
    companion.bubble = {
      kind: 'status:done',
      key: 'done:test',
      text: '任务已结束',
      tone: 'success',
      persistent: false,
      shownAt: 0,
    }
  }
  companion.applyDesktopObservation({
    ...defaultCompanionDesktopObservation(),
    supported: true,
    authorized: true,
    observing: true,
    otherAppActive: true,
    state: 'observing',
    message: '正在观察：其他应用在前台。',
  })
  const app = createSSRApp({ render: () => h(CompanionView) })
  app.use(pinia)
  return renderToString(app)
}

describe('伙伴前台观察状态', () => {
  it('只展示固定的其他应用前台状态，不展示窗口内容', async () => {
    const html = await renderCompanion()
    expect(html).toContain('正在观察：其他应用在前台。')
    expect(html).toContain('is-other-active')
    expect(html).not.toContain('窗口标题')
    expect(html).not.toContain('截图')
  })

  it('消息与状态提示锚定在机器人上方，不挤占机器人布局', async () => {
    const html = await renderCompanion(true)
    document.body.innerHTML = html
    const overlay = document.querySelector('.companion-overlay')
    const stage = document.querySelector('.companion-stage')

    expect(overlay).not.toBeNull()
    expect(stage).not.toBeNull()
    expect(stage!.contains(overlay)).toBe(true)
    expect(overlay!.querySelector('.companion-bubble')?.textContent).toContain('任务已结束')
    expect(overlay!.querySelector('.companion-desktop-state')).not.toBeNull()
  })
})
