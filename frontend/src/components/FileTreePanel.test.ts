import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import FileTreePanel from './FileTreePanel.vue'
import type { FileTreeRow } from '@/stores/file'
import type { FileAssetDTO } from '@/api'

const state = vi.hoisted(() => ({
  currentFile: { path: '', content: '', totalSize: 20, truncated: false },
  currentAsset: null as FileAssetDTO | null,
  directories: { '': [] }, directoryListings: {}, visibleRows: [] as FileTreeRow[], scopeKey: 'c:project',
  roots: [{ id: 'primary', kind: 'primary', displayName: '主工作区', path: '/repo', source: 'primary', status: 'active' }],
  activeRootId: 'primary', rootsLoading: false, isAdditionalRoot: false, rootError: '',
  selectRoot: vi.fn(), revokeRoot: vi.fn(), addRoot: vi.fn(),
}))
vi.mock('@/api', () => ({ Browser: {} }))
vi.mock('naive-ui', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    useMessage: () => ({}),
    NDropdown: defineComponent({
      setup(_, { slots }) {
        return () => h('div', slots.default?.())
      },
    }),
  }
})
vi.mock('@/stores/file', () => ({ useFileStore: () => state }))
vi.mock('@/stores/project', () => ({ useProjectStore: () => ({}) }))
vi.mock('@/stores/conversation', () => ({ useConversationStore: () => ({ activeId: 'c', conversations: [] }) }))
vi.mock('@/composables/useMarkdown', () => ({
  renderMarkdown: vi.fn(() => '<h1>示例文档</h1>'),
}))

async function render(path: string, content: string | null, truncated = false, asset: FileAssetDTO | null = null) {
  state.currentAsset = asset
  state.currentFile = content === null
    ? null as unknown as typeof state.currentFile
    : { path, content, truncated, totalSize: 20 }
  const app = createSSRApp({ render: () => h(FileTreePanel, { show: true, embedded: true }) })
  app.component('NButton', (_, { slots }) => h('span', slots.default?.()))
  return renderToString(app)
}

describe('工作区文件预览', () => {
  it('根选择与添加操作保留在文件树工具栏同一行', async () => {
    const html = await render('', '')
    const toolbar = html.match(/<header class="pane-toolbar"[\s\S]*?<\/header>/)?.[0] ?? ''
    expect(toolbar).toContain('root-selector')
    expect(toolbar).toContain('aria-label="目录操作"')
    expect(toolbar).not.toContain('class="refresh-label"')
  })

  it('在同一工具栏保留完整路径、大小与可键盘操作的互斥显示方式', async () => {
    const path = 'docs/a-very-long-workspace-document-name.markdown'
    const html = await render(path, '# 示例文档')
    expect(html).toContain(`title="${path} · 20 B"`)
    expect(html).toContain('role="radiogroup"')
    expect(html).toMatch(/<input[^>]+value="preview"[^>]*checked/)
    expect(html).toMatch(/<input[^>]+value="source"[^>]*aria-label="源码"/)
    expect(html.match(/type="radio"/g)).toHaveLength(2)
  })

  it('Markdown 走文档渲染器，保留源码与分页入口', async () => {
    const { renderMarkdown } = await import('@/composables/useMarkdown')
    const html = await render('docs/README.v2.md', '# 示例文档', true)
    expect(renderMarkdown).toHaveBeenCalledWith('# 示例文档', 'file')
    expect(html).toContain('<h1>示例文档</h1>')
    expect(html).toContain('源码')
    expect(html).toContain('加载更多')
    expect(html).not.toContain('code-preview')
  })

  it('已知源码按语言高亮，未知文件仍只保留转义源码', async () => {
    const highlighted = await render('src/main.ts', 'const answer = 42')
    expect(highlighted).toContain('hljs-keyword')
    expect(highlighted).not.toContain('Markdown 预览')
    expect(highlighted).not.toContain('role="radiogroup"')

    const escaped = await render('notes.txt', '<script>untrusted</script>')
    expect(escaped).toContain('&lt;script&gt;untrusted&lt;/script&gt;')
    expect(escaped).not.toContain('<script>untrusted</script>')
    expect(await render('empty.md', '')).toContain('空文件')
  })

  it('超长源码关闭语法高亮并显示说明', async () => {
    const html = await render('src/large.ts', 'x'.repeat(16 * 1024 + 1))
    expect(html).toContain('文件较大，已关闭语法高亮')
    expect(html).not.toContain('hljs-keyword')
  })

  it('未选择文件时显示简洁的预览引导', async () => {
    const html = await render('', null)
    expect(html).toContain('选择文件以预览内容')
    expect(html).toContain('支持 Markdown、代码、CSS、图片与 SVG')
  })

  it('CSS 文件复用源码高亮且不执行样式', async () => {
    const html = await render('styles/theme.css', '.button { color: red; }')
    expect(html).toContain('hljs-selector-class')
    expect(html).toContain('code-preview')
    expect(html).not.toContain('role="radiogroup"')
  })

  it('图片文件走资源预览并保留缩放操作', async () => {
    const html = await render('', null, false, {
      path: 'assets/logo.png', contentType: 'image/png', data: 'cG5n', totalSize: 3, width: 1, height: 1,
    })
    expect(html).toContain('data:image/png;base64,cG5n')
    expect(html).toContain('aria-label="图片缩放"')
    expect(html).toContain('aria-label="缩小图片"')
    expect(html).toContain('aria-label="放大图片"')
    expect(html).toContain('原始大小')
    expect(html).not.toContain('code-preview')
  })

  it('SVG 默认只准备消毒预览，不把原始脚本注入页面', async () => {
    const source = '<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>'
    const html = await render('', null, false, {
      path: 'assets/vector.svg', contentType: 'image/svg+xml', data: btoa(source), totalSize: source.length,
    })
    expect(html).toContain('aria-label="SVG 显示方式"')
    expect(html).toContain('正在准备安全预览')
    expect(html).not.toContain('<script>alert(1)</script>')
  })

  it('符号链接显示标识但不默认打开确认框', async () => {
    state.visibleRows = [{ entry: { name: '_hlc', path: '_hlc', isDir: false, isSymlink: true, size: 0, modifiedAt: '' }, depth: 0 }]
    const html = await render('', '')
    expect(html).toContain('_hlc')
    expect(html).toContain('链接')
    expect(html).not.toContain('role="dialog"')
    state.visibleRows = []
  })
})
