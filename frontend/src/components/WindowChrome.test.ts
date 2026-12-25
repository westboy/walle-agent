import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import WindowChrome from './WindowChrome.vue'

const runtime = vi.hoisted(() => ({ isMac: false }))

vi.mock('naive-ui', () => ({ useMessage: () => ({ error: vi.fn() }) }))
vi.mock('./WalleLogo.vue', () => ({ default: () => null }))
vi.mock('../api', () => ({
  Application: { Quit: vi.fn() },
  Browser: { OpenURL: vi.fn() },
  Dialogs: { Info: vi.fn() },
  Events: { On: vi.fn(() => () => {}) },
  System: { IsMac: () => runtime.isMac },
  Window: {
    Close: vi.fn(),
    IsMaximised: vi.fn(async () => false),
    Minimise: vi.fn(),
    ToggleMaximise: vi.fn(),
  },
}))

async function renderWindowChrome() {
  const app = createSSRApp(WindowChrome, {
    canCreateConversation: true,
    pendingApprovalCount: 0,
    menuActions: {
      'new-conversation': vi.fn(),
      'add-project': vi.fn(),
      search: vi.fn(),
      chat: vi.fn(),
      tasks: vi.fn(),
      settings: vi.fn(),
      'pending-approvals': vi.fn(),
      quit: vi.fn(),
    },
  })
  app.component('RouterLink', {
    props: ['to'],
    setup: (_, { slots }) => () => h('a', slots.default?.()),
  })
  app.component('NDropdown', (_props, { attrs, slots }) => {
    const options = (attrs.options ?? []) as Array<{ key?: string; label?: string }>
    return h('div', [
      slots.default?.(),
      h('ul', options.map((item) => h('li', { key: item.key }, item.label))),
    ])
  })
  return renderToString(app)
}

beforeEach(() => {
  runtime.isMac = false
})

describe('窗口工具栏与托盘入口', () => {
  it('Windows/Linux 明确显示关闭到托盘，并提供显式退出入口', async () => {
    const html = await renderWindowChrome()

    expect(html).toContain('title="关闭到托盘"')
    expect(html).toContain('aria-label="关闭到托盘"')
    expect(html).toContain('退出 walle')
  })

  it('macOS 保留原生窗口按钮，同时仍提供显式退出入口', async () => {
    runtime.isMac = true
    const html = await renderWindowChrome()

    expect(html).not.toContain('window-controls')
    expect(html).toContain('退出 walle')
  })
})
