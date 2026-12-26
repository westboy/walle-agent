import { describe, expect, it } from 'vitest'
import { classifyMarkdownLink } from './markdownLinks'

describe('classifyMarkdownLink', () => {
  it('将 http(s) 与协议相对链接识别为外部网页并规范化地址', () => {
    expect(classifyMarkdownLink('https://github.com/walle')).toEqual({
      kind: 'external', href: 'https://github.com/walle', url: 'https://github.com/walle',
    })
    expect(classifyMarkdownLink('//example.com/docs')).toEqual({
      kind: 'external', href: '//example.com/docs', url: 'https://example.com/docs',
    })
  })

  it('区分章节锚点、工作区相对链接与危险协议', () => {
    expect(classifyMarkdownLink('#usage').kind).toBe('fragment')
    expect(classifyMarkdownLink('../README.md#usage').kind).toBe('relative')
    expect(classifyMarkdownLink('javascript:alert(1)').kind).toBe('unsafe')
    expect(classifyMarkdownLink('file:///etc/passwd').kind).toBe('unsafe')
    expect(classifyMarkdownLink('data:text/html,<script>alert(1)</script>').kind).toBe('unsafe')
  })

  it('拒绝畸形外链而不是交给主 WebView 导航', () => {
    expect(classifyMarkdownLink('https://').kind).toBe('unsafe')
    expect(classifyMarkdownLink('   ').kind).toBe('unsafe')
  })
})
