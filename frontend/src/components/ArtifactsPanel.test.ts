// @vitest-environment happy-dom
import { createApp, createSSRApp, h, nextTick } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { EditorView } from '@codemirror/view'
import ArtifactsPanel from './ArtifactsPanel.vue'

const state = vi.hoisted(() => ({
  detail: null as null | {
    artifact: { id: string; conversationId: string; runId: string; title: string; type: string; currentVersion: number; createdAt: string }
    versions: Array<{ version: number; content: string; createdAt: string; runId?: string }>
  },
  version: 1,
  content: 'content',
  addCodeSelection: vi.fn(),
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
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => ({ openRun: vi.fn(), addCodeSelectionToComposer: state.addCodeSelection }) }))

let app: ReturnType<typeof createApp> | null = null
let host: HTMLDivElement | null = null

afterEach(() => {
  app?.unmount()
  app = null
  host?.remove()
  host = null
})

function detail(runId?: string) {
  return {
    artifact: { id: 'a', conversationId: 'c', runId: 'r1', title: '报告', type: 'markdown', currentVersion: 1, createdAt: '' },
    versions: [{ version: 1, content: 'content', createdAt: '', runId }],
  }
}

async function render() {
  const app = createSSRApp({ render: () => h(ArtifactsPanel, { modelValue: true, conversationId: 'c', embedded: true }) })
  app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
  for (const name of ['NSelect', 'NRadioGroup', 'NRadioButton', 'NDivider', 'NTag', 'NInput']) {
    app.component(name, (_, { slots }) => h('span', slots.default?.()))
  }
  return renderToString(app)
}

describe('产物版本来源', () => {
  beforeEach(() => { state.detail = detail('run-1'); state.version = 1; state.content = 'content'; state.addCodeSelection.mockClear() })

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

  it('产物代码右键将主选区、版本与语言加入会话草稿', async () => {
    state.content = 'const answer = 42'
    state.detail = {
      artifact: { ...detail().artifact, title: 'main.ts', type: 'code' },
      versions: [{ version: 1, content: state.content, createdAt: '', runId: 'r1' }],
    }
    host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(ArtifactsPanel, { modelValue: true, conversationId: 'c', embedded: true, artifactId: 'a' }) })
    app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
    for (const name of ['NSelect', 'NRadioGroup', 'NRadioButton', 'NDivider', 'NTag', 'NInput']) {
      app.component(name, (_, { slots }) => h('span', slots.default?.()))
    }
    app.mount(host)
    await vi.waitFor(() => expect(host?.querySelector('.cm-editor')).not.toBeNull())
    const content = host?.querySelector('.cm-content') as HTMLElement
    const view = EditorView.findFromDOM(content)
    if (!view) throw new Error('CodeMirror view 未注册')
    view.dispatch({ selection: { anchor: 6, head: 12 } })
    content.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }))
    await nextTick()
    const add = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="menu"] button'))
      .find(item => item.textContent?.includes('添加到对话'))
    add?.click()
    await nextTick()

    expect(state.addCodeSelection).toHaveBeenCalledExactlyOnceWith({
      text: 'answer', startLine: 1, endLine: 1, source: 'main.ts · v1', language: 'typescript',
    })
  })
})
