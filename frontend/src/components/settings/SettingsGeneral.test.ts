// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import SettingsGeneral from './SettingsGeneral.vue'

const state = vi.hoisted(() => ({
  store: {
    loaded: true,
    executionCollapseMode: 'collapsed',
    chatFontSize: 'standard',
    aiTitle: false,
    setAITitle: vi.fn(),
    setChatFontSize: vi.fn(),
    setExecutionCollapseMode: vi.fn(),
  },
  error: vi.fn(),
}))

vi.mock('@/composables/useTheme', () => ({
  useTheme: () => ({ mode: 'system' }),
}))
vi.mock('@/stores/config', () => ({
  useConfigStore: () => state.store,
}))
vi.mock('naive-ui', () => ({
  useMessage: () => ({ error: state.error }),
}))

let app: App | undefined
let host: HTMLDivElement

function mountSettings(): HTMLDivElement {
  app = createApp({ render: () => h(SettingsGeneral) })
  app.component('Icon', () => h('span'))
  app.component('NRadioGroup', {
    props: ['value', 'disabled'],
    setup(_, { slots }) {
      return () => h('div', slots.default?.())
    },
  })
  app.component('NRadioButton', {
    props: ['value'],
    setup(_, { slots }) {
      return () => h('span', slots.default?.())
    },
  })
  app.component('NSwitch', {
    props: { value: Boolean, loading: Boolean },
    emits: ['update:value'],
    setup(props, { emit, attrs }) {
      return () => h('button', {
        ...attrs,
        type: 'button',
        role: 'switch',
        'aria-checked': props.value ? 'true' : 'false',
        onClick: () => emit('update:value', !props.value),
      })
    },
  })
  app.mount(host)
  return host
}

describe('通用设置对话显示预览', () => {
  beforeEach(() => {
    state.store.aiTitle = false
    state.store.setAITitle.mockResolvedValue(undefined)
    host = document.createElement('div')
    document.body.append(host)
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    host.remove()
    vi.clearAllMocks()
  })

  it('长回答标题保留在预览卡内，AI 标题设置独立展示', async () => {
    const root = mountSettings()
    await nextTick()

    const preview = root.querySelector('.font-sample')
    expect(preview?.querySelector('.font-sample-label')?.textContent).toBe('对话显示预览')
    expect(preview?.querySelector('h1')?.textContent).toBe('长回答的标题')
    expect(preview?.querySelector('#ai-title-label')).toBeNull()
    expect(root.querySelector('.font-sample-setting')).toBeNull()

    const setting = root.querySelector('.font-sample + .list-row')
    expect(setting).not.toBeNull()
    expect(setting?.querySelector('#ai-title-label')?.textContent).toBe('AI 生成对话标题')
    expect(setting?.querySelector('#ai-title-info')?.textContent).toContain('首次回复后自动生成标题')
    const toggle = setting?.querySelector('[role="switch"]')
    expect(toggle?.getAttribute('aria-labelledby')).toBe('ai-title-label')
    expect(toggle?.getAttribute('aria-describedby')).toBe('ai-title-info')
  })

  it('独立的标题开关仍保存原偏好', async () => {
    const root = mountSettings()
    await nextTick()

    const toggle = root.querySelector<HTMLButtonElement>('.font-sample + .list-row [role="switch"]')
    expect(toggle).not.toBeNull()
    toggle?.click()
    await Promise.resolve()
    await nextTick()
    expect(state.store.setAITitle).toHaveBeenCalledWith(true)
  })
})
