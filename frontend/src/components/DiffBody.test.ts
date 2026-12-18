import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import DiffBody from './DiffBody.vue'
import diffBodySource from './DiffBody.vue?raw'

vi.mock('@/stores/gitdiff', async () => {
  const { ref } = await import('vue')
  return {
    useDiffPage: () => ({
      diff: ref({ content: '@@ -1 +1 @@\n-old\n+new', truncated: false }),
      loading: ref(false),
      error: ref(''),
      readPage: vi.fn(),
      reset: vi.fn(),
    }),
  }
})
vi.mock('@/composables/useMarkdown', () => ({ highlightDiffLine: (source: string) => source }))

async function render(wrap: boolean): Promise<string> {
  const app = createSSRApp({
    render: () => h(DiffBody, {
      conversationId: 'c',
      file: { path: 'src/a.ts', category: 'unstaged', status: 'M' },
      wrap,
    }),
  })
  return renderToString(app)
}

describe('差异内容换行', () => {
  it('只在开启换行时添加软换行样式类', async () => {
    expect(await render(false)).toContain('class="code"')
    expect(await render(true)).toContain('class="wrap code"')
  })

  it('软换行保留行号列并允许长单词断行', () => {
    expect(diffBodySource).toContain('grid-template-columns: 5ch 5ch 3ch minmax(0, 1fr)')
    expect(diffBodySource).toContain('white-space: pre-wrap')
    expect(diffBodySource).toContain('overflow-wrap: anywhere')
  })
})
