import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ApprovalModal from './ApprovalModal.vue'

const state = vi.hoisted(() => ({
  current: null as null | Record<string, unknown>,
  conversations: [{ id: 'c1', title: '来源对话', projectId: '' }],
  resolveApproval: vi.fn(),
  deferApproval: vi.fn(),
  openTaskSource: vi.fn(),
  sourceClicks: [] as Array<() => Promise<void> | void>,
}))

vi.mock('naive-ui', () => ({ useMessage: () => ({ error: vi.fn() }) }))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    get currentApproval() { return state.current },
    conversations: state.conversations,
    deferredApprovalId: '',
    resolveApproval: state.resolveApproval,
    deferApproval: state.deferApproval,
  }),
}))
vi.mock('@/stores/project', () => ({ useProjectStore: () => ({ projects: [] }) }))
vi.mock('@/composables/useTaskSource', () => ({ useTaskSource: () => ({ openTaskSource: state.openTaskSource }) }))

function request(overrides: Record<string, unknown> = {}) {
  return {
    toolCallId: 'call-1', conversationId: 'c1', runId: 'run-1', toolName: 'file_write',
    toolIdentity: 'builtin:file_write', workspace: '/workspace', input: {}, risk: 'high',
    ...overrides,
  }
}

async function render() {
  const app = createSSRApp({ render: () => h(ApprovalModal) })
  app.component('NModal', (_, { slots }) => h('div', [slots.header?.(), slots.default?.(), slots.footer?.()]))
  app.component('NTag', (_, { slots }) => h('span', slots.default?.()))
  app.component('NButton', (_, { attrs, slots }) => {
    const content = slots.default?.()
    if (content?.some(node => String(node.children).trim() === '查看来源') && typeof attrs.onClick === 'function') {
      state.sourceClicks.push(attrs.onClick as () => void | Promise<void>)
    }
    return h('button', { disabled: attrs.disabled || undefined }, content)
  })
  return renderToString(app)
}

function buttonAttrs(html: string, label: string): string {
  const marker = '>' + label + '</button>'
  const index = html.indexOf(marker)
  if (index < 0) throw new Error('missing button ' + label)
  const start = html.lastIndexOf('<button', index)
  return html.slice(start, index)
}

describe('工具审批来源与操作', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    state.current = request()
    state.sourceClicks.length = 0
    state.conversations = [{ id: 'c1', title: '来源对话', projectId: '' }]
  })

  it('完整来源显示未分组、范围说明和可用授权操作', async () => {
    const html = await render()
    expect(html).toContain('未分组')
    expect(html).toContain('查看来源')
    expect(html).toContain('仅适用于当前请求所属对话中的这个工具')
    expect(buttonAttrs(html, '允许一次')).not.toContain('disabled')
    expect(buttonAttrs(html, '本对话总是允许')).not.toContain('disabled')
    expect(buttonAttrs(html, '拒绝')).not.toContain('disabled')
  })



  it('没有来源对话时不展示查看入口，也不承诺可定位', async () => {
    state.current = request({ conversationId: '' })
    const html = await render()
    expect(html).toContain('来源对话 ID 缺失')
    expect(html).toContain('已暂停允许操作，仍可拒绝。')
    expect(html).not.toContain('查看来源')
    expect(html).not.toContain('仍可查看来源')
  })

  it('查看来源只定位对话和 Run，不提交或延迟审批', async () => {
    state.openTaskSource.mockResolvedValue(true)
    await render()
    expect(state.sourceClicks).toHaveLength(1)
    await state.sourceClicks[0]()
    expect(state.openTaskSource).toHaveBeenCalledWith('c1', 'run-1')
    expect(state.resolveApproval).not.toHaveBeenCalled()
    expect(state.deferApproval).not.toHaveBeenCalled()
  })

  it('来源缺字段时分别说明原因，只禁用允许操作', async () => {
    state.current = request({ runId: '', toolIdentity: '' })
    const html = await render()
    expect(html).toContain('来源 Run ID 缺失')
    expect(html).toContain('工具身份缺失')
    expect(html).toContain('查看来源')
    expect(buttonAttrs(html, '允许一次')).toContain('disabled')
    expect(buttonAttrs(html, '本对话总是允许')).toContain('disabled')
    expect(buttonAttrs(html, '拒绝')).not.toContain('disabled')
  })
})


describe('审批授权范围与内部标识', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    state.current = request()
    state.sourceClicks.length = 0
    state.conversations = [{ id: 'c1', title: '来源对话', projectId: '' }]
  })

  it('Run 级记忆使用真实文案且不展示 Run ID', async () => {
    state.current = request({ rememberScope: 'run' })
    const html = await render()
    expect(html).toContain('本轮内总是允许')
    expect(html).not.toContain('>Run<')
    expect(html).not.toContain('run-1')
  })
})
