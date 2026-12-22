import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ArtifactsPanel from './ArtifactsPanel.vue'

const state = vi.hoisted(() => ({
  detail: null as null | {
    artifact: { id: string; conversationId: string; runId: string; title: string; type: string; currentVersion: number; createdAt: string }
    versions: Array<{ version: number; content: string; createdAt: string; runId?: string }>
  },
  version: 1,
  content: 'content',
}))

vi.mock('@/composables/useArtifactBrowser', async () => {
  const { ref, computed } = await import('vue')
  return {
    useArtifactBrowser: () => ({
      list: ref([]), loading: ref(false), saving: ref(false), currentId: ref('a'),
      detail: ref(state.detail), viewingVersion: ref(state.version), mode: ref('preview'), editContent: ref(''),
      versionOptions: ref([]), viewingContent: computed(() => state.content), reload: vi.fn(), select: vi.fn(),
      save: vi.fn(), remove: vi.fn(),
    }),
  }
})
vi.mock('naive-ui', () => ({ useMessage: () => ({ success: vi.fn(), error: vi.fn() }) }))
vi.mock('@/composables/useMarkdown', () => ({ renderMarkdown: (text: string) => text }))
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => ({ openRun: vi.fn() }) }))

function detail(runId?: string) {
  return {
    artifact: { id: 'a', conversationId: 'c', runId: 'r1', title: '报告', type: 'markdown', currentVersion: 1, createdAt: '' },
    versions: [{ version: 1, content: 'content', createdAt: '', runId }],
  }
}

async function render() {
  const app = createSSRApp({ render: () => h(ArtifactsPanel, { modelValue: true, conversationId: 'c', embedded: true }) })
  app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
  for (const name of ['NSelect', 'NRadioGroup', 'NRadioButton', 'NDivider', 'NTag']) {
    app.component(name, (_, { slots }) => h('span', slots.default?.()))
  }
  return renderToString(app)
}

describe('产物版本来源', () => {
  beforeEach(() => { state.detail = detail('run-1'); state.version = 1; state.content = 'content' })

  it('只在当前版本有持久 Run 证据时显示执行详情入口', async () => {
    expect(await render()).toContain('查看执行详情')
    state.detail = detail()
    expect(await render()).not.toContain('查看执行详情')
  })

  it('代码产物使用编辑器回退并转义源码', async () => {
    state.content = '<script>alert(1)</script>'
    state.detail = {
      artifact: { ...detail().artifact, title: 'main.ts', type: 'code' },
      versions: [{ version: 1, content: '<script>alert(1)</script>', createdAt: '' }],
    }
    const html = await render()
    expect(html).toContain('code-editor')
    expect(html).toContain('&lt;script&gt;alert(1)&lt;/script&gt;')
    expect(html).not.toContain('<script>alert(1)</script>')
  })

  it('切换到无来源的历史版本后隐藏执行详情入口', async () => {
    state.detail = {
      artifact: detail().artifact,
      versions: [detail('run-1').versions[0], { version: 2, content: 'manual', createdAt: '' }],
    }
    state.version = 2
    expect(await render()).not.toContain('查看执行详情')
  })
})
