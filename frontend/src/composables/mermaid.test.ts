// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mermaid = vi.hoisted(() => ({
  initialize: vi.fn(),
  parse: vi.fn(),
  render: vi.fn(),
}))
vi.mock('mermaid', () => ({ default: mermaid }))
vi.mock('dompurify', () => ({ default: { sanitize: (value: string) => value } }))

import { hydrateMermaid } from './mermaid'

function placeholder(source = 'flowchart LR\nA --> B'): HTMLElement {
  const root = document.createElement('div')
  root.innerHTML = `<div class="w-mermaid w-mermaid-pending">` +
    `<pre class="w-mermaid-fallback"><code>${source.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')}</code></pre>` +
    `<p class="w-mermaid-status">正在渲染图表…</p>` +
    `<p class="w-mermaid-error">图表渲染失败，已显示源码。</p>` +
    `</div>`
  document.body.append(root)
  return root
}

beforeEach(() => {
  document.body.innerHTML = ''
  mermaid.initialize.mockReset()
  mermaid.parse.mockReset().mockResolvedValue({ diagramType: 'flowchart-v2' })
  mermaid.render.mockReset()
})

describe('hydrateMermaid', () => {
  it('渲染 SVG 并在注入前移除脚本、事件和外部图片', async () => {
    const root = placeholder()
    mermaid.render.mockResolvedValue({
      svg: '<svg xmlns="http://www.w3.org/2000/svg">' +
        '<script>alert(1)</script>' +
        '<image href="https://example.invalid/tracker.png" />' +
        '<rect width="10" height="10" onload="alert(1)" />' +
        '</svg>',
    })

    hydrateMermaid(root)
    await vi.waitFor(() => expect(root.querySelector('.w-mermaid-rendered')).not.toBeNull())

    expect(mermaid.parse).toHaveBeenCalledWith('flowchart LR\nA --> B')
    expect(root.querySelector('svg')).not.toBeNull()
    expect(root.querySelector('script')).toBeNull()
    expect(root.querySelector('image')).toBeNull()
    expect(root.querySelector('rect')?.hasAttribute('onload')).toBe(false)
    expect(root.querySelector('svg')?.getAttribute('aria-label')).toBe('Mermaid 图表')
  })

  it('解析失败时保留源码并显示降级提示', async () => {
    const root = placeholder('not a diagram')
    mermaid.parse.mockRejectedValue(new Error('invalid diagram'))

    hydrateMermaid(root)
    await vi.waitFor(() => expect(root.querySelector('.w-mermaid-error')).not.toBeNull())

    expect(root.querySelector('.w-mermaid-fallback code')?.textContent).toBe('not a diagram')
    expect(root.querySelector('.w-mermaid-error')?.textContent).toContain('渲染失败')
    expect(mermaid.render).not.toHaveBeenCalled()
  })

  it('占位符卸载后忽略迟到的渲染结果', async () => {
    const root = placeholder()
    let finish: ((value: { svg: string }) => void) | undefined
    mermaid.render.mockReturnValue(new Promise((resolve) => { finish = resolve }))

    hydrateMermaid(root)
    await vi.waitFor(() => expect(mermaid.render).toHaveBeenCalled())
    root.remove()
    finish?.({ svg: '<svg xmlns="http://www.w3.org/2000/svg"></svg>' })
    await Promise.resolve()
    await Promise.resolve()

    expect(document.querySelector('svg')).toBeNull()
  })

  it('空源码直接降级且不调用 Mermaid', async () => {
    const root = placeholder('   ')

    hydrateMermaid(root)

    expect(root.querySelector('.w-mermaid-error')).not.toBeNull()
    expect(mermaid.parse).not.toHaveBeenCalled()
    expect(mermaid.render).not.toHaveBeenCalled()
  })
})
