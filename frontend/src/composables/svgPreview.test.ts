import { describe, expect, it } from 'vitest'
import { isSafeSvgCss, isSafeSvgReference, isUnsafeSvgAttribute, sanitizeSvgPreview } from './svgPreview'

describe('SVG preview safety', () => {
  it('只允许本地图形引用，拒绝外链、导入和脚本样式', () => {
    expect(isSafeSvgCss('fill: url(#gradient); stroke: red')).toBe(true)
    expect(isSafeSvgCss('.a { fill: red }')).toBe(true)
    for (const value of [
      'background: url(https://example.test/pixel.png)',
      '@import "https://example.test/style.css";',
      'width: expression(alert(1))',
      'behavior: url(evil.htc)',
      'fill: url(javascript:alert(1))',
      'background: image-set("https://example.test/pixel.png" 1x)',
      'fill: u\\72l(https://example.test/pixel.png)',
      'fill: u/**/rl(https://example.test/pixel.png)',
    ]) expect(isSafeSvgCss(value)).toBe(false)
  })

  it('拒绝事件、外部引用与可触发资源加载的属性', () => {
    expect(isSafeSvgReference('#gradient')).toBe(true)
    expect(isSafeSvgReference(' https://example.test/a.svg ')).toBe(false)
    expect(isSafeSvgReference('data:image/svg+xml;base64,PHN2Zz4=')).toBe(false)
    expect(isUnsafeSvgAttribute('onload', 'alert(1)')).toBe(true)
    expect(isUnsafeSvgAttribute('href', 'https://example.test/a.svg')).toBe(true)
    expect(isUnsafeSvgAttribute('xlink:href', '#local')).toBe(false)
    expect(isUnsafeSvgAttribute('style', 'fill: url(https://example.test/a.svg)')).toBe(true)
    expect(isUnsafeSvgAttribute('fill', 'url(#gradient)')).toBe(false)
    expect(isUnsafeSvgAttribute('srcset', '#local')).toBe(true)
    expect(isUnsafeSvgAttribute('xml:base', 'https://example.test/')).toBe(true)
  })

  it('无浏览器 DOM 时明确失败，绝不退回原始 SVG', () => {
    const result = sanitizeSvgPreview('<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>')
    expect(result.markup).toBe('')
    expect(result.error).toContain('无法安全预览')
  })

  it('拒绝文档类型与实体声明，避免 XML 解析扩展', () => {
    const result = sanitizeSvgPreview('<!DOCTYPE svg [<!ENTITY x "boom">]><svg xmlns="http://www.w3.org/2000/svg">&x;</svg>')
    expect(result.markup).toBe('')
    expect(result.error).toContain('文档类型或实体声明')
  })
})
