import { beforeEach, describe, expect, it, vi } from 'vitest'
import { clearMarkdownRenderCache, markdownCacheDiagnostics, renderMarkdownCached } from './markdownRenderCache'

describe('历史 Markdown 渲染缓存', () => {
  beforeEach(clearMarkdownRenderCache)

  it('只缓存可封存历史，流式内容每次重新渲染', () => {
    const render = vi.fn(() => '<p>history</p>')
    expect(renderMarkdownCached('same', 'chat', true, render)).toBe('<p>history</p>')
    expect(renderMarkdownCached('same', 'chat', true, render)).toBe('<p>history</p>')
    expect(render).toHaveBeenCalledOnce()
    renderMarkdownCached('same', 'chat', false, render)
    renderMarkdownCached('same', 'chat', false, render)
    expect(render).toHaveBeenCalledTimes(3)
  })

  it('缓存字节预算包含 Markdown 原文，超大原文不长期驻留', () => {
    const source = 'x'.repeat(4_300_000)
    const html = renderMarkdownCached(source, 'chat', true, () => '<p>x</p>')

    expect(html).toBe('<p>x</p>')
    expect(markdownCacheDiagnostics().entries).toBe(0)
    expect(markdownCacheDiagnostics().bytes).toBe(0)
  })

  it('渲染器来源参与 key，条目数始终有上限', () => {
    const render = vi.fn((source: string) => source)
    renderMarkdownCached('same', 'chat', true, () => render('chat'))
    renderMarkdownCached('same', 'file', true, () => render('file'))
    expect(render).toHaveBeenNthCalledWith(1, 'chat')
    expect(render).toHaveBeenNthCalledWith(2, 'file')
    for (let index = 0; index < 210; index++) renderMarkdownCached(`source-${index}`, 'chat', true, () => 'html')
    expect(markdownCacheDiagnostics().entries).toBeLessThanOrEqual(200)
  })
})
