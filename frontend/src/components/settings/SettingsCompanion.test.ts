import { createPinia, setActivePinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import NaiveUI, { NMessageProvider } from 'naive-ui'
import { describe, expect, it, vi } from 'vitest'
import { defaultCompanionDesktopObservation, useCompanionStore } from '@/stores/companion'
import SettingsCompanion from './SettingsCompanion.vue'

vi.mock('@/api', () => ({ Events: {} }))

describe('桌面伙伴前台观察设置', () => {
  it('保留简短隐私边界与不支持平台原因', async () => {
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
    expect(html).toContain('仅本次运行授权；不读取屏幕内容，不发送键鼠操作。')
    expect(html).toContain('当前平台暂不支持前台状态观察。')
  })

  it('不重复展示未授权状态和功能汇总', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    useCompanionStore()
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
    expect(html).toContain('仅本次运行授权；不读取屏幕内容，不发送键鼠操作。')
    expect(html).not.toContain('未授权')
    expect(html).not.toContain('支持任务状态')
  })
})
