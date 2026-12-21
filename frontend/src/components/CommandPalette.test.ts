import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import CommandPalette from './CommandPalette.vue'

const state = vi.hoisted(() => ({
  results: [] as unknown[],
  loading: false,
  truncated: false,
  stopReason: '',
  error: '',
  conversationResults: [] as unknown[],
  conversationLoading: false,
  conversationTruncated: false,
  conversationError: '',
}))

vi.mock('@/composables/useCommandPalette', async () => {
  const { ref } = await import('vue')
  return { useCommandPalette: () => ({ visible: ref(true), close: vi.fn() }) }
})
vi.mock('@/composables/useFileSearch', async () => {
  const { ref } = await import('vue')
  return {
    useFileSearch: () => ({
      results: ref(state.results), loading: ref(state.loading), truncated: ref(state.truncated),
      stopReason: ref(state.stopReason), error: ref(state.error),
    }),
  }
})
vi.mock('@/composables/useConversationSearch', async () => {
  const { ref } = await import('vue')
  return {
    useConversationSearch: () => ({
      results: ref(state.conversationResults), loading: ref(state.conversationLoading),
      truncated: ref(state.conversationTruncated), error: ref(state.conversationError),
    }),
  }
})
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({ upsertConversation: vi.fn(), selectConversation: vi.fn() }),
}))
vi.mock('@/composables/useFilePreview', () => ({ useFilePreview: () => ({ request: vi.fn() }) }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn().mockResolvedValue(undefined) }) }))
vi.mock('./Icon.vue', () => ({ default: () => null }))

async function render() {
  const app = createSSRApp({ render: () => h(CommandPalette, { actions: [] }) })
  app.component('NModal', (_, { slots }) => h('div', slots.default?.()))
  return renderToString(app)
}

describe('命令面板文件搜索状态', () => {
  beforeEach(() => Object.assign(state, {
    results: [], loading: false, truncated: false, stopReason: '', error: '',
    conversationResults: [], conversationLoading: false, conversationTruncated: false, conversationError: '',
  }))

  it('结果上限与访问上限使用不同提示，且不显示空结果', async () => {
    state.truncated = true
    state.stopReason = 'result_limit'
    let html = await render()
    expect(html).toContain('结果较多，仅显示前 50 个文件。请缩小搜索范围。')
    expect(html).not.toContain('没有匹配的结果')

    state.stopReason = 'visit_limit'
    html = await render()
    expect(html).toContain('搜索已达到访问上限，结果可能不完整。请缩小搜索范围。')
    expect(html).not.toContain('没有匹配的结果')
  })

  it('搜索失败只显示错误与重试引导', async () => {
    state.error = '未能搜索工作区文件，请重试。'
    const html = await render()
    expect(html).toContain('role="alert"')
    expect(html).toContain(state.error)
    expect(html).not.toContain('没有匹配的结果')
  })

  it('没有搜索状态且没有命令时才显示空结果', async () => {
    expect(await render()).toContain('没有匹配的结果')
  })

  it('展示服务端返回的未加载对话搜索结果', async () => {
    state.conversationResults = [{ id: 'remote', title: '未加载的历史对话' }]
    const html = await render()
    expect(html).toContain('未加载的历史对话')
    expect(html).toContain('>对话</span>')
  })

  it('对话搜索加载、错误和上限状态不会显示空结果', async () => {
    state.conversationLoading = true
    let html = await render()
    expect(html).toContain('正在搜索对话…')
    expect(html).not.toContain('没有匹配的结果')

    state.conversationLoading = false
    state.conversationError = '未能搜索对话，请重试。'
    html = await render()
    expect(html).toContain('role="alert"')
    expect(html).toContain(state.conversationError)

    state.conversationError = ''
    state.conversationTruncated = true
    html = await render()
    expect(html).toContain('仅显示前 50 个对话')
    expect(html).not.toContain('没有匹配的结果')
  })
})
