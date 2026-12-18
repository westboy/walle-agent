import { createSSRApp, defineComponent, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { DiffTab } from '@/stores/workspace'
import WorkspaceDiffPanel from './WorkspaceDiffPanel.vue'

const state = vi.hoisted(() => ({
  tab: {
    id: 'diff:current', kind: 'diff', scope: 'all', path: 'src/a.ts', category: 'unstaged',
    expanded: ['unstaged:src/a.ts'], wrap: undefined,
  } as DiffTab,
  snapshots: [] as Array<Record<string, unknown>>,
  snapshot: {
    available: true,
    changes: [{ path: 'src/a.ts', category: 'unstaged', status: 'M', added: 2, removed: 1 }],
  },
  loading: false,
  error: '',
  load: vi.fn(),
  reset: vi.fn(),
  toggleDiffWrap: vi.fn(),
}))

vi.mock('naive-ui', () => ({ useMessage: () => ({ error: vi.fn() }) }))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    conversations: [{ id: 'c', workspaceError: '' }],
    recheckWorkspace: vi.fn(),
  }),
}))
vi.mock('@/stores/gitdiff', () => ({
  useGitDiffStore: () => ({
    get snapshot() { return state.snapshot },
    get loading() { return state.loading },
    get error() { return state.error },
    load: state.load,
    reset: state.reset,
  }),
}))
vi.mock('@/stores/messageOutputs', () => ({
  useMessageOutputsStore: () => ({ entries: {}, requestUndo: vi.fn() }),
}))
vi.mock('@/stores/workspace', () => ({
  useWorkspaceStore: () => ({
    activeConversationId: 'c',
    stateKey: 'c|/repo|primary',
    reviewTurns: [],
    openRunDiff: vi.fn(),
    openPrimaryFile: vi.fn(),
    toggleDiffWrap: state.toggleDiffWrap,
  }),
}))
vi.mock('@/composables/messageOutputs', () => ({
  documentPresentation: () => ({ icon: 'file-code' }),
  isReviewFile: () => true,
  undoLabel: () => '',
  undoBlocker: () => '',
}))
vi.mock('@/composables/reviewDiff', () => ({
  relatedChanges: (changes: unknown[]) => changes,
  snapshotFiles: () => state.snapshots,
}))
vi.mock('./DiffBody.vue', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    default: defineComponent({
      props: { wrap: Boolean },
      setup(props) {
        return () => h('div', { class: 'diff-body', 'data-wrap': String(props.wrap) })
      },
    }),
  }
})

async function render(): Promise<string> {
  const app = createSSRApp({ render: () => h(WorkspaceDiffPanel, { tab: state.tab }) })
  app.component('NButton', defineComponent({ setup(_, { slots }) { return () => h('span', slots.default?.()) } }))
  return renderToString(app)
}

describe('工作区差异换行', () => {
  beforeEach(() => {
    state.tab = {
      id: 'diff:current', kind: 'diff', scope: 'all', path: 'src/a.ts', category: 'unstaged',
      expanded: ['unstaged:src/a.ts'], wrap: undefined,
    }
    state.snapshots = []
    state.toggleDiffWrap.mockClear()
  })

  it('默认保持横向滚动，并提供可键盘操作的换行开关', async () => {
    const html = await render()

    expect(html).toContain('aria-label="自动换行"')
    expect(html).toContain('aria-pressed="false"')
    expect(html).toContain('title="开启自动换行"')
    expect(html).toContain('data-wrap="false"')
  })

  it('开启后把状态传给差异内容并更新按钮文案', async () => {
    state.tab.wrap = true
    const html = await render()

    expect(html).toContain('aria-pressed="true"')
    expect(html).toContain('title="关闭自动换行"')
    expect(html).toContain('data-wrap="true"')
  })

  it('历史快照也使用同一个换行开关', async () => {
    Object.assign(state.tab, {
      id: 'diff:run:r1', runId: 'r1', scope: 'snapshot', category: 'snapshot',
      path: 'src/a.ts', expanded: ['snapshot:src/a.ts'], wrap: true,
    })
    state.snapshots = [{ path: 'src/a.ts', category: 'snapshot', status: 'M', added: 2, removed: 1 }]
    const html = await render()

    expect(html).toContain('aria-label="自动换行"')
    expect(html).toContain('aria-pressed="true"')
    expect(html).toContain('data-wrap="true"')
  })
})
