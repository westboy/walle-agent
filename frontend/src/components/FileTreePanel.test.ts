// @vitest-environment happy-dom
import { createApp, createSSRApp, defineComponent, h, nextTick } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import FileTreePanel from './FileTreePanel.vue'
import fileTreePanelSource from './FileTreePanel.vue?raw'
import type { FileTreeRow } from '@/stores/file'
import type { FileAssetDTO } from '@/api'
import { renderMarkdown } from '@/composables/useMarkdown'
import { clearMarkdownRenderCache } from '@/composables/markdownRenderCache'
import { EditorView } from '@codemirror/view'

const state = vi.hoisted(() => ({
  currentFile: { path: '', content: '', totalSize: 20, truncated: false },
  currentAsset: null as FileAssetDTO | null,
  fileError: '', loading: false,
  directories: { '': [] }, directoryListings: {}, visibleRows: [] as FileTreeRow[], scopeKey: 'c:project',
  roots: [{ id: 'primary', kind: 'primary', displayName: '主工作区', path: '/repo', source: 'primary', status: 'active' }],
  activeRootId: 'primary', rootsLoading: false, isAdditionalRoot: false, rootError: '',
  selectRoot: vi.fn(), revokeRoot: vi.fn(), addRoot: vi.fn(),
  workspaceWidth: 260, setFileTreeWidth: vi.fn(), addCodeSelection: vi.fn(),
  fileTreeCollapsed: false, setFileTreeCollapsed: vi.fn(),
  openWorkspaceFile: vi.fn(),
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
vi.mock('@/stores/workspace', async () => {
  const { reactive } = await import('vue')
  const workspaceState = reactive({ fileTreeWidth: state.workspaceWidth, fileTreeCollapsed: state.fileTreeCollapsed })
  state.setFileTreeWidth.mockImplementation((value: number) => { workspaceState.fileTreeWidth = value })
  state.setFileTreeCollapsed.mockImplementation((value: boolean) => { workspaceState.fileTreeCollapsed = value })
  return {
    DEFAULT_FILE_TREE_WIDTH: 260,
    DEFAULT_WORKSPACE_WIDTH: 560,
    MIN_FILE_TREE_WIDTH: 180,
    useWorkspaceStore: () => ({
      state: workspaceState,
      setFileTreeWidth: state.setFileTreeWidth,
      setFileTreeCollapsed: state.setFileTreeCollapsed,
      addCodeSelectionToComposer: state.addCodeSelection,
    }),
  }
})
vi.mock('@/composables/useMarkdown', () => ({
  renderMarkdown: vi.fn(() => '<h1>示例文档</h1>'),
}))
vi.mock('@/composables/useWorkspaceFile', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/composables/useWorkspaceFile')>(),
  openWorkspaceFile: state.openWorkspaceFile,
}))

let app: ReturnType<typeof createApp> | null = null
let host: HTMLDivElement | null = null

beforeEach(() => {
  clearMarkdownRenderCache()
  state.workspaceWidth = 260
  state.setFileTreeWidth(260)
  state.setFileTreeWidth.mockClear()
  state.setFileTreeCollapsed(false)
  state.setFileTreeCollapsed.mockClear()
  state.addCodeSelection.mockClear()
  state.openWorkspaceFile.mockReset()
  vi.mocked(renderMarkdown).mockReset().mockReturnValue('<h1>示例文档</h1>')
  state.currentAsset = null
  state.currentFile = { path: '', content: '', totalSize: 20, truncated: false }
  state.fileError = ''
  state.loading = false
  state.visibleRows = []
})

afterEach(() => {
  app?.unmount()
  app = null
  host?.remove()
  host = null
})

async function render(path: string, content: string | null, truncated = false, asset: FileAssetDTO | null = null) {
  state.currentAsset = asset
  state.currentFile = content === null
    ? null as unknown as typeof state.currentFile
    : { path, content, truncated, totalSize: 20 }
  const app = createSSRApp({ render: () => h(FileTreePanel, { show: true, embedded: true }) })
  app.component('NButton', (_, { slots }) => h('span', slots.default?.()))
  return renderToString(app)
}

async function mountBrowser(path = 'notes.txt', content = 'plain text', truncated = false) {
  host = document.createElement('div')
  document.body.append(host)
  state.currentAsset = null
  state.currentFile = { path, content, totalSize: 20, truncated }
  app = createApp({ render: () => h(FileTreePanel, { show: true, embedded: true }) })
  app.component('NButton', defineComponent({
    setup(_, { slots }) {
      return () => h('button', { type: 'button' }, slots.default?.())
    },
  }))
  app.mount(host)
  await nextTick()
  const browser = host.querySelector('.file-browser') as HTMLElement | null
  const separator = host.querySelector('.tree-resizer') as HTMLElement | null
  if (!browser || !separator) throw new Error('文件树或宽度分隔条未渲染')
  separator.setPointerCapture = vi.fn()
  separator.hasPointerCapture = vi.fn(() => true)
  separator.releasePointerCapture = vi.fn()
  return { browser, separator }
}

function pointerEvent(type: string, clientX: number): PointerEvent {
  const event = new MouseEvent(type, { bubbles: true, cancelable: true, button: 0, clientX })
  Object.defineProperty(event, 'pointerId', { value: 1 })
  return event as PointerEvent
}

describe('工作区文件预览', () => {
  it('文件树右侧提供可拖拽且可键盘操作的宽度分隔条', async () => {
    const html = await render('notes.txt', 'plain text')
    expect(html).toContain('role="separator"')
    expect(html).toContain('aria-label="调整文件树宽度"')
    expect(html).toContain('aria-orientation="vertical"')
    expect(html).toContain('aria-valuenow="260"')
    expect(html).toMatch(/--file-tree-width:\s*260px/)
  })

  it('文件树分隔条保持轻量握柄，不铺设整条品牌色', () => {
    const resizerRule = fileTreePanelSource.match(/\.tree-resizer \{([\s\S]*?)\n\}/)?.[1] ?? ''
    expect(resizerRule).toContain('background: transparent;')
    expect(resizerRule).not.toContain('var(--w-color-primary-soft)')
    expect(fileTreePanelSource).toContain('.tree-resizer::after')
    expect(fileTreePanelSource).toContain('background: var(--w-divider-handle);')
    expect(fileTreePanelSource).toContain('.tree-resizer:focus-visible::after')
  })

  it('文件树与预览共享透明滚动条令牌', () => {
    expect(fileTreePanelSource).toContain('--tree-scroll-thumb: transparent;')
    expect(fileTreePanelSource).toContain('--preview-scroll-thumb: transparent;')
    expect(fileTreePanelSource).toContain('var(--w-scrollbar-thumb)')
    expect(fileTreePanelSource).toContain('scrollbar-gutter: stable;')
  })

  it('文件树与工具栏不铺设额外区域底色', () => {
    const treePaneRule = fileTreePanelSource.match(/\.tree-pane \{([\s\S]*?)\n\}/)?.[1] ?? ''
    const toolbarRule = fileTreePanelSource.match(/\.pane-toolbar, \.preview-header \{([\s\S]*?)\n\}/)?.[1] ?? ''
    expect(treePaneRule).not.toContain('background:')
    expect(toolbarRule).not.toContain('background:')
    expect(fileTreePanelSource).not.toContain('--w-workspace-tree-bg')
    expect(fileTreePanelSource).not.toContain('--w-workspace-toolbar-bg')
  })

  it('文件树工具栏左右贴边，预览头部保持原有留白', () => {
    const toolbarRule = fileTreePanelSource.match(/(?:^|\n)\.pane-toolbar \{([\s\S]*?)\n\}/)?.[1] ?? ''
    expect(toolbarRule).toContain('padding-inline: 0;')
    expect(fileTreePanelSource).not.toMatch(/\.file-browser\.is-tree-collapsed \.pane-toolbar \{[^}]*padding-inline:/)
    expect(fileTreePanelSource).not.toMatch(/@container \(max-width: 220px\) \{\s*\.pane-toolbar \{[^}]*padding-inline:/)
    expect(fileTreePanelSource).toMatch(/\.pane-toolbar, \.preview-header \{[\s\S]*?padding: 0 var\(--w-space-3\);/)
  })

  it('拖动文件树分隔条更新宽度并限制在可用范围内', async () => {
    const { separator } = await mountBrowser()

    separator.dispatchEvent(pointerEvent('pointerdown', 260))
    separator.dispatchEvent(pointerEvent('pointermove', 300))
    await nextTick()
    expect(state.setFileTreeWidth).toHaveBeenLastCalledWith(300)
    expect(separator.getAttribute('aria-valuenow')).toBe('300')

    separator.dispatchEvent(pointerEvent('pointermove', 999))
    expect(state.setFileTreeWidth).toHaveBeenLastCalledWith(312)
    separator.dispatchEvent(pointerEvent('pointermove', -999))
    expect(state.setFileTreeWidth).toHaveBeenLastCalledWith(180)
    separator.dispatchEvent(pointerEvent('pointerup', -999))
    expect(separator.releasePointerCapture).toHaveBeenCalledWith(1)
  })

  it('文件树分隔条支持方向键、Home、End 和双击恢复默认', async () => {
    const { separator } = await mountBrowser()

    separator.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }))
    expect(state.setFileTreeWidth).toHaveBeenLastCalledWith(268)
    separator.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true, cancelable: true }))
    expect(state.setFileTreeWidth).toHaveBeenLastCalledWith(260)
    separator.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true, cancelable: true }))
    expect(state.setFileTreeWidth).toHaveBeenLastCalledWith(312)
    separator.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true, cancelable: true }))
    expect(state.setFileTreeWidth).toHaveBeenLastCalledWith(180)

    separator.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))
    expect(state.setFileTreeWidth).toHaveBeenLastCalledWith(260)
  })

  it('收起文件树后隐藏分隔条并让预览占满剩余空间', async () => {
    const { browser } = await mountBrowser()
    const toggle = host?.querySelector<HTMLButtonElement>('button[aria-label="收起文件树"]')
    expect(toggle).not.toBeNull()
    toggle?.click()
    await nextTick()

    expect(browser.classList.contains('is-tree-collapsed')).toBe(true)
    expect(browser.querySelector('.tree-resizer')).toBeNull()
    expect(state.setFileTreeCollapsed).toHaveBeenLastCalledWith(true)
  })

  it('文件树折叠状态由工作区状态提供，手动收起会写回', async () => {
    state.setFileTreeCollapsed(true)
    const html = await render('notes.txt', 'plain text')
    expect(html).toContain('is-tree-collapsed')
    expect(html).toContain('style="display:none;"')
    expect(html).not.toContain('role="separator"')

    state.setFileTreeCollapsed(false)
    state.setFileTreeCollapsed.mockClear()
    const { browser } = await mountBrowser()
    const toggle = host?.querySelector<HTMLButtonElement>('button[aria-label="收起文件树"]')
    toggle?.click()
    await nextTick()

    expect(state.setFileTreeCollapsed).toHaveBeenCalledExactlyOnceWith(true)
    expect(browser.classList.contains('is-tree-collapsed')).toBe(true)
  })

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

  it('Markdown 相对链接通过统一渲染入口打开工作区文件', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="../README.md">README</a></p>')
    const { browser } = await mountBrowser('docs/README.md', '当前文档')
    const link = browser.querySelector('a')!
    link.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    await nextTick()

    expect(state.openWorkspaceFile).toHaveBeenCalledExactlyOnceWith('README.md')
  })

  it('已知源码接入只读编辑器，未知文件仍只保留转义源码', async () => {
    const editor = await render('src/main.ts', 'const answer = 42')
    expect(editor).toContain('code-editor')
    expect(editor).toContain('aria-label="main.ts 源码预览"')
    expect(editor).not.toContain('hljs-keyword')
    expect(editor).not.toContain('Markdown 预览')
    expect(editor).not.toContain('role="radiogroup"')

    const escaped = await render('notes.txt', '<script>untrusted</script>')
    expect(escaped).toContain('&lt;script&gt;untrusted&lt;/script&gt;')
    expect(escaped).toContain('code-preview')
    expect(escaped).not.toContain('<script>untrusted</script>')
    expect(await render('empty.md', '')).toContain('空文件')
  })

  it('源码编辑器外层零边距，代码正文贴边并保留滚动条安全命中区', async () => {
    const style = document.createElement('style')
    style.textContent = fileTreePanelSource.match(/<style scoped>([\s\S]*?)<\/style>/)?.[1] ?? ''
    document.head.append(style)
    try {
      await mountBrowser('src/main.ts', 'const answer = 42')
      await vi.waitFor(() => expect(host?.querySelector('.cm-editor')).not.toBeNull())

      const previewScroll = host?.querySelector<HTMLElement>('.preview-scroll.is-code')
      const previewContent = host?.querySelector<HTMLElement>('.preview-content.is-code')
      const editorWrapper = host?.querySelector<HTMLElement>('.file-code-wrapper')
      const editor = host?.querySelector<HTMLElement>('.file-code-editor')
      expect(previewScroll).not.toBeNull()
      expect(previewContent).not.toBeNull()
      expect(editorWrapper).not.toBeNull()
      expect(editor).not.toBeNull()

      // happy-dom 不解析 CSS 变量，直接检查最终样式规则，确保外层与正文均不保留间距。
      const rules = Array.from(document.styleSheets).flatMap((sheet) => Array.from(sheet.cssRules))
      const previewRule = rules.filter((rule) =>
        'selectorText' in rule && String(rule.selectorText).split(',').some((item) => item.trim().endsWith('.preview-scroll.is-code')),
      ).at(-1) as CSSStyleRule | undefined
      expect(previewRule?.style.getPropertyValue('padding')).toBe('0px')
      expect(getComputedStyle(previewContent!).padding).toBe('0px')
      expect(getComputedStyle(editor!).height).toBe('100%')
    } finally {
      style.remove()
    }
  })

  it('文件源码右键将主选区与路径加入会话草稿', async () => {
    await mountBrowser('src/main.ts', 'const answer = 42')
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
      text: 'answer', startLine: 1, endLine: 1, source: 'src/main.ts', language: 'typescript',
    })
  })

  it('超长源码关闭语法高亮并显示说明', async () => {
    const html = await render('src/large.ts', 'x'.repeat(16 * 1024 + 1))
    expect(html).toContain('文件较大，已关闭语法高亮')
    expect(html).toContain('code-preview')
    expect(html).not.toContain('hljs-keyword')
  })

  it('未选择文件时显示统一的预览空态', async () => {
    const html = await render('', null)
    expect(html).toContain('暂未打开文件')
    expect(html).toContain('从左侧文件树选择文件，内容会在这里显示。')
    expect(html).toContain('empty-state')
  })

  it('预览空态、加载态和错误态禁用滚动', async () => {
    let html = await render('', null)
    expect(html).toMatch(/class="[^"]*preview-scroll[^"]*is-empty/)

    state.loading = true
    html = await render('', null)
    expect(html).toMatch(/class="[^"]*preview-scroll[^"]*is-loading/)

    state.loading = false
    state.fileError = '读取失败'
    html = await render('', null)
    expect(html).toMatch(/class="[^"]*preview-scroll[^"]*is-error/)
    expect(fileTreePanelSource).toContain('.preview-scroll.is-empty, .preview-scroll.is-loading, .preview-scroll.is-error { overflow: hidden; scrollbar-color: transparent transparent; }')
  })

  it('有内容预览与对话统一细滚动条和悬浮显示', async () => {
    const html = await render('notes.txt', 'plain text')
    expect(html).toMatch(/class="[^"]*preview-scroll[^"]*"/)
    expect(html).not.toMatch(/class="[^"]*preview-scroll[^"]*is-(empty|loading|error)/)
    expect(fileTreePanelSource).toContain('scrollbar-width: thin;')
    expect(fileTreePanelSource).toContain('width: var(--w-scrollbar-size); height: var(--w-scrollbar-size);')
    expect(fileTreePanelSource).toContain('.preview-scroll:is(:hover, :focus-within, :active) { --preview-scroll-thumb: var(--w-scrollbar-thumb); }')
  })

  it('CSS 文件复用只读源码编辑器且不执行样式', async () => {
    const html = await render('styles/theme.css', '.button { color: red; }')
    expect(html).toContain('code-editor')
    expect(html).toContain('aria-label="theme.css 源码预览"')
    expect(html).not.toContain('hljs-selector-class')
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
