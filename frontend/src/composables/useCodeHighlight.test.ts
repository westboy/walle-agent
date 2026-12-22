import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  CODE_HIGHLIGHT_LIMITS,
  codeLanguage,
  escapeCodeHtml,
  exceedsCodeHighlightLimits,
  highlightCode,
  highlightCodeLanguage,
  highlightCodeResult,
} from './useCodeHighlight'

const sanitize = vi.hoisted(() => vi.fn((html: string) => html))
vi.mock('dompurify', () => ({ default: { sanitize } }))

beforeEach(() => sanitize.mockClear())

describe('源码语法高亮', () => {
  it('按完整文件名、扩展名与常见别名识别语言', () => {
    expect(codeLanguage('src/README.v2.MD')).toBe('markdown')
    expect(codeLanguage('docs/guide.markdown')).toBe('markdown')
    expect(codeLanguage('notes.mdx')).toBe('markdown')
    expect(codeLanguage('C:\\repo\\src\\main.TS')).toBe('typescript')
    expect(codeLanguage('page.htm')).toBe('html')
    expect(codeLanguage('assets/vector.svg')).toBe('html')
    expect(codeLanguage('styles/theme.css')).toBe('css')
    expect(codeLanguage('config.toml')).toBe('ini')
    expect(codeLanguage('Dockerfile')).toBe('dockerfile')
    expect(codeLanguage('build/GNUmakefile')).toBe('makefile')
    expect(codeLanguage('folder.md/code.ts')).toBe('typescript')
    expect(codeLanguage('docs.v1/README')).toBe('')
    expect(codeLanguage('notes.unknown')).toBe('')
  })

  it('已知语言产生高亮标记，并在浏览器出口执行白名单消毒', () => {
    const result = highlightCodeResult('const answer = 42', 'src/main.ts')
    expect(result).toMatchObject({ language: 'typescript', limited: false })
    expect(result.html).toContain('hljs-keyword')
    expect(sanitize).toHaveBeenCalledWith(result.html, {
      ALLOWED_TAGS: ['span'],
      ALLOWED_ATTR: ['class'],
    })
  })

  it('未知语言与恶意源码只保留转义文本', () => {
    const source = '<script>alert("x")</script>'
    expect(highlightCodeResult(source, 'notes.txt')).toEqual({
      html: '&lt;script&gt;alert(&quot;x&quot;)&lt;/script&gt;',
      language: '',
      limited: false,
    })
    expect(highlightCode(source, 'notes.txt')).not.toContain('<script>')
    expect(highlightCodeLanguage(source, 'unknown')).toBe(escapeCodeHtml(source))
    expect(sanitize).not.toHaveBeenCalled()
  })

  it('总字符数或单行长度超限时退回纯文本并标记原因', () => {
    const byTotalSize = highlightCodeResult('x'.repeat(CODE_HIGHLIGHT_LIMITS.maxChars + 1), 'src/main.ts')
    expect(byTotalSize).toMatchObject({ language: 'typescript', limited: true })
    expect(byTotalSize.html).not.toContain('hljs-')

    const byLineSize = highlightCodeResult('x'.repeat(CODE_HIGHLIGHT_LIMITS.maxLineChars + 1), 'src/main.ts')
    expect(byLineSize).toMatchObject({ language: 'typescript', limited: true })
    expect(byLineSize.html).not.toContain('hljs-')
    expect(sanitize).not.toHaveBeenCalled()
  })

  it('导出的超限判断与高亮降级使用同一阈值', () => {
    const totalAtLimit = 'x\n'.repeat(CODE_HIGHLIGHT_LIMITS.maxChars / 2)
    expect(exceedsCodeHighlightLimits(totalAtLimit)).toBe(false)
    expect(exceedsCodeHighlightLimits(`${totalAtLimit}x`)).toBe(true)
    expect(exceedsCodeHighlightLimits('x'.repeat(CODE_HIGHLIGHT_LIMITS.maxLineChars))).toBe(false)
    expect(exceedsCodeHighlightLimits('x'.repeat(CODE_HIGHLIGHT_LIMITS.maxLineChars + 1))).toBe(true)
  })

  it('CSS 与 SVG 源码分别走 CSS 和 XML 高亮', () => {
    expect(highlightCodeResult('.button { color: red; }', 'theme.css')).toMatchObject({ language: 'css', limited: false })
    expect(highlightCode('.button { color: red; }', 'theme.css')).toContain('hljs-selector-class')
    expect(highlightCodeResult('<svg><rect width="1"/></svg>', 'vector.svg')).toMatchObject({ language: 'html', limited: false })
    expect(highlightCode('<svg><rect width="1"/></svg>', 'vector.svg')).toContain('hljs-tag')
  })

  it('Markdown 源码与直接语言高亮入口沿用同一降级规则', () => {
    expect(highlightCode('# 标题', 'README.md')).toContain('hljs-section')
    expect(highlightCodeLanguage('const answer = 42', 'typescript')).toContain('hljs-keyword')
    expect(highlightCodeLanguage('x'.repeat(CODE_HIGHLIGHT_LIMITS.maxLineChars + 1), 'typescript')).not.toContain('hljs-')
  })
})
