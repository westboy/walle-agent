// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { renderMarkdown } from './useMarkdown'

function parse(html: string): HTMLElement {
  const root = document.createElement('div')
  root.innerHTML = html
  return root
}

describe('renderMarkdown Mermaid 占位符', () => {
  it('聊天 Markdown 保留 Mermaid 源码回退', () => {
    const html = renderMarkdown('```mermaid\nflowchart LR\nA --> B\n```')
    const root = parse(html)

    expect(html).toContain('w-mermaid-fallback')
    expect(root.querySelector('.w-mermaid-fallback code')?.textContent).toContain('flowchart LR')
    expect(root.querySelector('.w-mermaid-fallback code')?.textContent).toContain('A --> B')
    expect(root.querySelector('.w-code-block')).toBeNull()
  })

  it('文件预览使用同一 Mermaid 源码回退', () => {
    const html = renderMarkdown('```mermaid\nsequenceDiagram\nA->>B: hello\n```', 'file')
    const root = parse(html)

    expect(html).toContain('w-mermaid-fallback')
    expect(root.querySelector('.w-mermaid-fallback code')?.textContent).toContain('sequenceDiagram')
  })

  it('Mermaid 源码中的 HTML 只作为文本保留', () => {
    const root = parse(renderMarkdown('```mermaid\n<script>alert(1)</script>\n```'))

    expect(root.querySelector('script')).toBeNull()
    expect(root.querySelector('.w-mermaid-fallback code')?.textContent).toContain('<script>alert(1)</script>')
  })
})
