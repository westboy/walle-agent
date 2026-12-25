// @vitest-environment happy-dom
import { createApp, h, nextTick, ref } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { EditorView, keymap } from '@codemirror/view'
import { openSearchPanel } from '@codemirror/search'
import { Transaction } from '@codemirror/state'
import CodeEditor from './CodeEditor.vue'
import codeEditorSource from './CodeEditor.vue?raw'
import { findCodeMirrorEditAdapter } from '@/composables/codeMirrorEditBridge'
import { CODE_EDITOR_SCROLLBAR_HIT_SIZE, CODE_EDITOR_SCROLLBAR_THUMB_INSET } from '@/theme/codemirror'

let app: ReturnType<typeof createApp> | null = null
let host: HTMLDivElement | null = null

afterEach(() => {
  app?.unmount()
  app = null
  host?.remove()
  host = null
})

async function mountEditor(initial: string, readOnly = false, lineWrapping?: boolean, options: { allowAddToChat?: boolean; chatContext?: string } = {}) {
  host = document.createElement('div')
  document.body.append(host)
  const value = ref(initial)
  const added: Array<{ text: string; startLine: number; endLine: number; source?: string; language?: string }> = []
  app = createApp({
    render: () => h(CodeEditor, {
      modelValue: value.value,
      readonly: readOnly,
      lineWrapping,
      language: 'typescript',
      allowAddToChat: options.allowAddToChat,
      chatContext: options.chatContext,
      'onUpdate:modelValue': (next: string) => { value.value = next },
      'onAddToChat': (selection: typeof added[number]) => { added.push(selection) },
    }),
  })
  app.mount(host)
  await vi.waitFor(() => expect(host?.querySelector('.cm-editor')).not.toBeNull())
  const content = host.querySelector('.cm-content') as HTMLElement
  const view = EditorView.findFromDOM(content)
  if (!view) throw new Error('CodeMirror view 未注册')
  return { value, view, content, added }
}

describe('CodeEditor', () => {
  it('SSR 回退只输出转义文本，不执行源码', async () => {
    const appSSR = createApp({ render: () => h(CodeEditor, { modelValue: '<script>alert(1)</script>', readonly: true }) })
    const html = await renderToString(appSSR)
    expect(html).toContain('&lt;script&gt;alert(1)&lt;/script&gt;')
    expect(html).not.toContain('<script>alert(1)</script>')
  })

  it('客户端输入回写父组件，外部回写不打断光标', async () => {
    const { value, view } = await mountEditor('const answer = 42')
    view.dispatch({ changes: { from: view.state.doc.length, insert: ';' }, selection: { anchor: view.state.doc.length + 1 } })
    await nextTick()
    expect(value.value).toBe('const answer = 42;')
    expect(view.state.selection.main.head).toBe(view.state.doc.length)

    value.value = 'const next = 1'
    await nextTick()
    expect(view.state.doc.toString()).toBe('const next = 1')
  })

  it('代码正文贴边并默认填满父容器、启用换行，避免长内容被裁切后无法滚动', async () => {
    const { view, content } = await mountEditor(Array.from({ length: 100 }, (_, index) => `line ${index}`).join('\n'))
    const firstLine = content.querySelector('.cm-line') as HTMLElement
    expect(view.lineWrapping).toBe(true)
    expect(view.contentDOM.classList.contains('cm-lineWrapping')).toBe(true)
    expect(getComputedStyle(view.dom).height).toBe('100%')
    expect(getComputedStyle(view.scrollDOM).minHeight).toBe('0')
    expect(getComputedStyle(content).padding).toBe('0px')
    expect(getComputedStyle(firstLine).padding).toBe('0px')
  })

  it('滚动条命中区避开 Windows 原生缩放边框，可见滑块仍保持细线', async () => {
    await mountEditor(Array.from({ length: 100 }, (_, index) => `line ${index}`).join('\n'))
    expect(CODE_EDITOR_SCROLLBAR_HIT_SIZE / 2).toBeGreaterThan(8)
    expect(CODE_EDITOR_SCROLLBAR_HIT_SIZE - CODE_EDITOR_SCROLLBAR_THUMB_INSET * 2).toBe(8)

    const rules = Array.from(document.styleSheets).flatMap((sheet) => Array.from(sheet.cssRules))
    const lastRule = (selector: string) => rules.filter((rule) =>
      'selectorText' in rule && String(rule.selectorText).split(',').some((item) => item.trim().endsWith(` ${selector}`)),
    ).at(-1) as CSSStyleRule | undefined
    const scrollbarRule = lastRule('.cm-scroller::-webkit-scrollbar')
    const thumbRule = lastRule('.cm-scroller::-webkit-scrollbar-thumb')
    expect(scrollbarRule?.style.getPropertyValue('width')).toBe(`${CODE_EDITOR_SCROLLBAR_HIT_SIZE}px`)
    expect(scrollbarRule?.style.getPropertyValue('height')).toBe(`${CODE_EDITOR_SCROLLBAR_HIT_SIZE}px`)
    expect(thumbRule?.style.getPropertyValue('border')).toBe(`${CODE_EDITOR_SCROLLBAR_THUMB_INSET}px solid transparent`)
    expect(thumbRule?.style.getPropertyValue('background-clip')).toBe('padding-box')
  })

  it('嵌入式编辑器无边框、无圆角且聚焦不显示描边', async () => {
    const style = document.createElement('style')
    style.textContent = codeEditorSource.match(/<style scoped>([\s\S]*?)<\/style>/)?.[1] ?? ''
    document.head.append(style)
    try {
      const { view } = await mountEditor('const answer = 42')
      const shell = host?.querySelector<HTMLElement>('.code-editor')
      expect(shell).not.toBeNull()
      expect(getComputedStyle(shell!).borderTopWidth).toBe('0px')
      expect(getComputedStyle(shell!).borderRadius).toBe('0px')
      expect(getComputedStyle(view.dom).borderRadius).toBe('0px')
      view.focus()
      expect(view.hasFocus).toBe(true)
      expect(getComputedStyle(view.dom).outlineStyle).not.toBe('solid')
      expect(getComputedStyle(view.dom).outlineWidth).not.toBe('1px')
    } finally {
      style.remove()
    }
  })

  it('搜索面板隔离基础主题与全局控件样式，字号、字体和面板表面保持一致', async () => {
    const { view } = await mountEditor('find sum\nfind value', true)
    openSearchPanel(view)
    await nextTick()
    const panel = host?.querySelector<HTMLElement>('.cm-panel.cm-search')
    const panelWrap = host?.querySelector<HTMLElement>('.cm-panels')
    const input = panel?.querySelector<HTMLElement>('.cm-textfield')
    const button = panel?.querySelector<HTMLElement>('button[name="next"]')
    const label = panel?.querySelector<HTMLElement>('label')
    expect(panel).not.toBeNull()
    expect(panelWrap).not.toBeNull()
    expect(input).not.toBeNull()
    expect(button).not.toBeNull()
    expect(label).not.toBeNull()
    const panelStyle = getComputedStyle(panel!)
    expect(panelStyle.display).toBe('flex')
    expect(panelStyle.borderRadius).toBe('0px')

    // happy-dom 不解析 CSS 变量，直接检查 CodeMirror 最终注入的主题规则，
    // 避免把基础主题的浅色默认值误判为通过。
    const rules = Array.from(document.styleSheets).flatMap((sheet) => Array.from(sheet.cssRules))
    const lastRule = (selector: string) => rules.filter((rule) =>
      'selectorText' in rule && String(rule.selectorText).split(',').some((item) => item.trim().endsWith(` ${selector}`)),
    ).at(-1) as CSSStyleRule | undefined
    const panelWrapRule = lastRule('.cm-panels')
    const panelRule = lastRule('.cm-panel.cm-search')
    const inputRule = lastRule('.cm-panel.cm-search .cm-textfield')
    const buttonRule = lastRule('.cm-panel.cm-search button')
    const labelRule = lastRule('.cm-panel.cm-search label')
    expect(panelWrapRule?.style.getPropertyValue('background-color')).toBe('var(--w-color-surface)')
    expect(panelRule?.style.getPropertyValue('background-color')).toBe('var(--w-color-surface)')
    expect(inputRule?.style.getPropertyValue('font-size')).toBe('var(--w-font-size-sm)')
    expect(inputRule?.style.getPropertyValue('font-family')).toBe('var(--w-font-family)')
    expect(inputRule?.style.getPropertyValue('margin')).toBe('0px')
    expect(inputRule?.style.getPropertyValue('height')).toBe('26px')
    expect(buttonRule?.style.getPropertyValue('font-size')).toBe('var(--w-font-size-sm)')
    expect(buttonRule?.style.getPropertyValue('font-family')).toBe('var(--w-font-family)')
    expect(buttonRule?.style.getPropertyValue('background-image')).toBe('none')
    expect(buttonRule?.style.getPropertyValue('cursor')).toBe('pointer')
    expect(labelRule?.style.getPropertyValue('font-size')).toBe('var(--w-font-size-sm)')
  })

  it('显式关闭换行时保持横向滚动模式', async () => {
    const { view } = await mountEditor('long line', false, false)
    expect(view.lineWrapping).toBe(false)
    expect(view.contentDOM.classList.contains('cm-lineWrapping')).toBe(false)
  })

  it('只读模式禁止 DOM 编辑并保留文本选择能力', async () => {
    const { view, content } = await mountEditor('read only', true)
    expect(view.state.readOnly).toBe(true)
    expect(content.contentEditable).toBe('false')
    expect(content.tabIndex).toBe(0)
    content.focus()
    expect(document.activeElement).toBe(content)
    expect(findCodeMirrorEditAdapter(content)).not.toBeNull()
  })

  it('只读编辑器注册 Ctrl+F 搜索快捷键', async () => {
    const { view } = await mountEditor('find sum', true)
    const flatten = (items: readonly unknown[]): unknown[] => items.flatMap((item) =>
      Array.isArray(item) ? flatten(item) : [item],
    )
    const bindings = flatten(view.state.facet(keymap))
    expect(bindings.some((binding) => (binding as { key?: string }).key === 'Mod-f')).toBe(true)
  })

  it('有选区右键提供添加到对话，并携带文件路径、语言和行号', async () => {
    const { view, content, added } = await mountEditor('first\nsecond\nthird', true, undefined, {
      allowAddToChat: true,
      chatContext: 'src/main.ts',
    })
    view.dispatch({ selection: { anchor: 6, head: 12 } })
    const event = new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 40, clientY: 50 })
    content.dispatchEvent(event)
    await nextTick()

    expect(event.defaultPrevented).toBe(true)
    const menu = document.querySelector('[role="menu"]')
    expect(menu?.textContent).toContain('添加到对话')
    const add = Array.from(menu?.querySelectorAll('button') ?? []).find(item => item.textContent?.includes('添加到对话'))
    add?.click()
    await nextTick()

    expect(added).toEqual([{ text: 'second', startLine: 2, endLine: 2, source: 'src/main.ts', language: 'typescript' }])
    expect(document.querySelector('[role="menu"]')).toBeNull()
  })

  it('无选区或未启用该入口时保留 WebView 原生右键行为', async () => {
    const first = await mountEditor('first\nsecond', true, undefined, { allowAddToChat: true })
    const emptyEvent = new MouseEvent('contextmenu', { bubbles: true, cancelable: true })
    first.content.dispatchEvent(emptyEvent)
    expect(emptyEvent.defaultPrevented).toBe(false)
    expect(document.querySelector('[role="menu"]')).toBeNull()
    app?.unmount()
    app = null
    host?.remove()
    host = null

    const second = await mountEditor('selected', true, undefined, { allowAddToChat: false })
    second.view.dispatch({ selection: { anchor: 0, head: 8 } })
    const disabledEvent = new MouseEvent('contextmenu', { bubbles: true, cancelable: true })
    second.content.dispatchEvent(disabledEvent)
    expect(disabledEvent.defaultPrevented).toBe(false)
    expect(document.querySelector('[role="menu"]')).toBeNull()
  })

  it('右键菜单支持 Escape 关闭，卸载后移除浮层', async () => {
    const { view, content } = await mountEditor('first\nsecond', true, undefined, { allowAddToChat: true })
    view.dispatch({ selection: { anchor: 0, head: 5 } })
    content.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }))
    await nextTick()
    expect(document.querySelector('[role="menu"]')).not.toBeNull()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    await nextTick()
    expect(document.querySelector('[role="menu"]')).toBeNull()
    app?.unmount()
    app = null
    expect(document.querySelector('[role="menu"]')).toBeNull()
  })

  it('CRLF 与中文输入法组合输入回写不丢字符', async () => {
    const { value, view } = await mountEditor('a\r\nb\r\n')
    view.dispatch({
      changes: { from: view.state.doc.length, insert: '中文' },
      selection: { anchor: view.state.doc.length + 2 },
      annotations: Transaction.userEvent.of('input.type.compose'),
    })
    await nextTick()
    expect(value.value).toBe('a\r\nb\r\n中文')
    expect(view.state.selection.main.head).toBe(view.state.doc.length)
  })

  it('源码只作为文本显示，卸载后移除视图与菜单桥接', async () => {
    const source = '<script>alert(1)</script><img src=x onerror=alert(1)>'
    const { content } = await mountEditor(source)
    expect(content.textContent).toContain(source)
    expect(host?.querySelector('script')).toBeNull()
    expect(host?.querySelector('img')).toBeNull()
    app?.unmount()
    app = null
    expect(host?.querySelector('.cm-editor')).toBeNull()
    expect(findCodeMirrorEditAdapter(content)).toBeNull()
  })
})
