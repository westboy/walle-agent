import { createPinia, setActivePinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import NaiveUI, { NMessageProvider } from 'naive-ui'
import { describe, expect, it, vi } from 'vitest'
import { defaultCompanionDesktopObservation, useCompanionStore } from '@/stores/companion'
import SettingsCompanion from './SettingsCompanion.vue'

vi.mock('@/api', () => ({ Events: {} }))

describe('桌面伙伴前台观察设置', () => {
  it('明确只读边界、本次运行授权与不支持平台降级', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const companion = useCompanionStore()
    companion.applyDesktopObservation({
      ...defaultCompanionDesktopObservation(),
      state: 'unsupported',
      message: '当前平台暂不支持前台状态观察。',
    })
    const app = createSSRApp({
      render: () => h(NMessageProvider, null, { default: () => h(SettingsCompanion) }),
    })
    app.use(pinia)
    app.use(NaiveUI)
    app.component('n-switch', () => null)
    app.component('n-radio-group', () => null)
    app.component('n-radio-button', () => null)
    app.component('n-input', () => null)
    app.component('n-button', () => null)

    const html = await renderToString(app)
    expect(html).toContain('前台状态观察')
    expect(html).toContain('不读取窗口标题、内容、截图、剪贴板')
    expect(html).toContain('授权仅本次运行有效')
    expect(html).toContain('当前平台暂不支持前台状态观察。')
  })
})
