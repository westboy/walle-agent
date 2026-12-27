// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import SettingsTrajectory from './SettingsTrajectory.vue'

const state = vi.hoisted(() => ({
  level: 'debug',
  busy: false,
  error: '',
  load: vi.fn(),
  change: vi.fn(),
  openLogDirectory: vi.fn(async () => undefined),
  messageError: vi.fn(),
}))

vi.mock('@/api', () => ({
  TrajectoryService: { OpenLogDirectory: state.openLogDirectory },
}))
vi.mock('@/composables/useSessionLogLevel', () => ({
  useSessionLogLevel: () => state,
}))
vi.mock('naive-ui', () => ({
  useMessage: () => ({ error: state.messageError }),
}))

let app: App | undefined
let host: HTMLDivElement

function mountSettings(): HTMLDivElement {
  app = createApp({ render: () => h(SettingsTrajectory) })
  app.component('NButton', {
    props: ['loading'],
    setup(_, { slots, attrs }) {
      return () => h('button', { ...attrs, type: 'button' }, slots.default?.())
    },
  })
  app.component('NSelect', {
    props: ['value', 'loading', 'disabled'],
    setup() {
      return () => h('div', { role: 'combobox' })
    },
  })
  app.mount(host)
  return host
}

describe('日志与诊断设置', () => {
  beforeEach(() => {
    state.level = 'debug'
    state.busy = false
    state.error = ''
    state.openLogDirectory.mockResolvedValue(undefined)
    host = document.createElement('div')
    document.body.append(host)
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    host.remove()
    vi.clearAllMocks()
  })

  it('不再展示运行轨迹开关', async () => {
    const root = mountSettings()
    await nextTick()

    expect(root.textContent).not.toContain('运行轨迹记录')
    expect(root.querySelector('[role="switch"]')).toBeNull()
    expect(root.textContent).toContain('应用日志级别')
    expect(root.textContent).toContain('日志文件')
    expect(state.load).toHaveBeenCalledOnce()
  })

  it('仍可打开本机日志目录', async () => {
    const root = mountSettings()
    await nextTick()

    root.querySelector('button')?.click()
    await Promise.resolve()
    await nextTick()
    expect(state.openLogDirectory).toHaveBeenCalledOnce()
  })
})
