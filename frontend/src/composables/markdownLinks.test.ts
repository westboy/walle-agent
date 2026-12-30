import { describe, expect, it } from 'vitest'
import { chatMarkdownFileLink, classifyMarkdownLink } from './markdownLinks'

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
    expect(classifyMarkdownLink('../README.md').kind).toBe('relative')
    expect(classifyMarkdownLink('javascript:alert(1)').kind).toBe('unsafe')
    expect(classifyMarkdownLink('file:///etc/passwd').kind).toBe('unsafe')
    expect(classifyMarkdownLink('data:text/html,<script>alert(1)</script>').kind).toBe('unsafe')
  })

  it('拒绝畸形外链而不是交给主 WebView 导航', () => {
    expect(classifyMarkdownLink('https://').kind).toBe('unsafe')
    expect(classifyMarkdownLink('   ').kind).toBe('unsafe')
  })

  it('拒绝带用户信息或控制字符的网页地址', () => {
    expect(classifyMarkdownLink('https://user:password@example.com').kind).toBe('unsafe')
    expect(classifyMarkdownLink('https://example.com/\u0000path').kind).toBe('unsafe')
  })
})

describe('chatMarkdownFileLink', () => {
  it('按工作区根解析聊天相对文件链接并去掉查询和章节', () => {
    expect(chatMarkdownFileLink('docs/startup-performance-design.md')).toEqual({
      kind: 'file', path: 'docs/startup-performance-design.md',
    })
    expect(chatMarkdownFileLink('./docs/guide%20v2.md?view=1#usage')).toEqual({
      kind: 'file', path: 'docs/guide v2.md',
    })
  })

  it('保留外部链接、章节和危险协议的既有处理', () => {
    expect(chatMarkdownFileLink('https://example.com')).toEqual({ kind: 'ignored' })
    expect(chatMarkdownFileLink('#usage')).toEqual({ kind: 'ignored' })
    expect(chatMarkdownFileLink('javascript:alert(1)')).toEqual({ kind: 'ignored' })
  })

  it('拒绝越界、绝对路径、目录和畸形编码', () => {
    for (const href of ['../outside.md', '..%2F..%2Foutside.md', '/root/file.md', 'docs/', '%xx']) {
      expect(chatMarkdownFileLink(href)).toEqual({ kind: 'invalid' })
    }
  })
})
