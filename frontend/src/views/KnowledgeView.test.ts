import { createPinia, setActivePinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import { useRagStore, type RagDocument } from '@/stores/rag'
import KnowledgeView from './KnowledgeView.vue'
import knowledgeSource from './KnowledgeView.vue?raw'

vi.mock('@/api', () => ({
  Dialogs: { OpenFile: vi.fn() },
  RAGService: {},
  Events: { On: vi.fn() },
}))

vi.mock('@/stores/config', () => ({
  useConfigStore: () => ({
    availableEmbeddingModels: (currentRef = '') => currentRef === 'provider::embedding'
      ? [{ ref: 'provider::embedding', label: '测试嵌入模型' }]
      : currentRef === 'provider::legacy'
        ? [{ ref: 'provider::legacy', label: '旧版嵌入模型' }]
        : [],
    load: vi.fn(),
  }),
}))

vi.mock('naive-ui', () => ({
  useMessage: () => ({ info: vi.fn(), success: vi.fn(), error: vi.fn() }),
}))

const readyDocument = {
  id: 'doc-1',
  name: 'guide.md',
  mime: '.md',
  status: 'ready',
  chunkCount: 3,
  embeddingModel: 'provider::embedding',
  error: '',
  errorCode: '',
  errorAction: '',
  sizeBytes: 1024,
  sourceState: 'available',
  createdAt: '2026-12-17 10:00',
  updatedAt: '2026-12-17 10:00',
}

async function renderKnowledge(documents: unknown[] = [], model = 'provider::embedding') {
  const pinia = createPinia()
  setActivePinia(pinia)
  const ragStore = useRagStore(pinia)
  ragStore.documents = documents as RagDocument[]
  ragStore.currentEmbeddingModel = model
  ragStore.loading = false

  const app = createSSRApp({ render: () => h(KnowledgeView) })
  app.use(pinia)
  app.component('n-button', (_, { attrs, slots }) => h('button', { disabled: attrs.disabled }, slots.default?.()))
  app.component('n-dropdown', (_, { slots }) => h('div', slots.default?.()))
  app.component('n-modal', (_, { attrs, slots }) => attrs.show ? h('section', slots.default?.()) : null)
  app.component('n-select', () => null)
  app.component('n-tag', (_, { slots }) => h('span', slots.default?.()))
  app.component('n-input', () => null)
  app.component('n-progress', () => null)
  return renderToString(app)
}

function buttonLabels(html: string): string[] {
  return [...html.matchAll(/<button[^>]*>([\s\S]*?)<\/button>/g)]
    .map((match) => match[1].replace(/<[^>]+>/g, '').trim())
}

describe('知识库导入入口', () => {
  it('区块沿用设置页统一的 24px 间距，避免卡片贴在一起', () => {
    expect(knowledgeSource).toContain('.knowledge-view { gap: var(--w-space-6); }')
    expect(knowledgeSource).not.toContain('--w-space-5')
  })

  it('空状态只展示一个主导入操作，路径导入隐藏在溢出菜单', async () => {
    const html = await renderKnowledge()
    expect(buttonLabels(html).filter((label) => label.includes('导入'))).toEqual(['导入文档'])
    expect(html).not.toContain('导入第一篇文档')
    expect(html).not.toContain('按路径导入')
  })

  it('未配置模型时主操作引导选择嵌入模型，不展示导入按钮', async () => {
    const html = await renderKnowledge([], '')
    expect(buttonLabels(html)).toContain('选择嵌入模型')
    expect(buttonLabels(html).some((label) => label.includes('导入'))).toBe(false)
    expect(html).toContain('暂无嵌入模型')
  })

  it('旧版未分类的当前嵌入引用继续兼容，不阻断导入', async () => {
    const html = await renderKnowledge([], 'provider::legacy')
    expect(buttonLabels(html)).toContain('导入文档')
    expect(html).toContain('已配置')
  })

  it('当前引用是对话模型时按未配置处理，不能继续导入', async () => {
    const html = await renderKnowledge([], 'provider::chat')
    expect(buttonLabels(html)).toContain('选择嵌入模型')
    expect(buttonLabels(html).some((label) => label.includes('导入'))).toBe(false)
    expect(html).toContain('待配置')
  })

  it('已有文档时保留同一个页头导入入口，不重复展示空状态', async () => {
    const html = await renderKnowledge([readyDocument])
    expect(buttonLabels(html).filter((label) => label === '导入文档')).toHaveLength(1)
    expect(html).not.toContain('把你的资料交给 walle')
    expect(html).not.toContain('导入第一篇文档')
  })
})
