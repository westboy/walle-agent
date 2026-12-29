import { createPinia, setActivePinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import { defaultCompanionDesktopObservation, useCompanionStore } from '@/stores/companion'
import CompanionView from './CompanionView.vue'

vi.mock('@/api', () => ({ CompanionService: {}, Events: {} }))

async function renderCompanion() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const companion = useCompanionStore()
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
})
