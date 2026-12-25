import { describe, expect, it } from 'vitest'
import { decodeBase64Bytes, decodeBase64Text, fileAssetDataUrl, filePreviewKind, normalizeFileReference, shouldAutoLoadTextFile, TEXT_PREVIEW_FULL_LOAD_MAX_BYTES } from './filePreview'

describe('file preview kinds', () => {
  it('按扩展名区分 Markdown、图片、SVG、CSS 与普通文本', () => {
    expect(filePreviewKind('docs/README.v2.MD')).toBe('markdown')
    expect(filePreviewKind('assets/logo.JPEG')).toBe('image')
    expect(filePreviewKind('assets/icon.webp')).toBe('image')
    expect(filePreviewKind('assets/vector.SVG')).toBe('svg')
    expect(filePreviewKind('styles/theme.css')).toBe('css')
    expect(filePreviewKind('src/main.ts')).toBe('text')
    expect(filePreviewKind('folder.svg/code.txt')).toBe('text')
  })

  it('小体积代码与纯文本自动完整加载，Markdown、资源与大文件保持分页边界', () => {
    expect(shouldAutoLoadTextFile('src/main.ts', 39 * 1024)).toBe(true)
    expect(shouldAutoLoadTextFile('styles/theme.css', 1024)).toBe(true)
    expect(shouldAutoLoadTextFile('notes.txt', TEXT_PREVIEW_FULL_LOAD_MAX_BYTES)).toBe(true)
    expect(shouldAutoLoadTextFile('src/large.go', TEXT_PREVIEW_FULL_LOAD_MAX_BYTES + 1)).toBe(false)
    expect(shouldAutoLoadTextFile('docs/guide.md', 1024)).toBe(false)
    expect(shouldAutoLoadTextFile('assets/logo.png', 1024)).toBe(false)
    expect(shouldAutoLoadTextFile('assets/vector.svg', 1024)).toBe(false)
  })

  it('完整解码资源字节并构造受限 data URL', () => {
    expect(decodeBase64Text('5L2g5aW9')).toBe('你好')
    expect(fileAssetDataUrl('image/png', 'cG5n')).toBe('data:image/png;base64,cG5n')
    expect(decodeBase64Bytes('AAEC')).toEqual(new Uint8Array([0, 1, 2]))
  })
})

describe('file references', () => {
  it('归一化工作区路径并移除行号后缀', () => {
    expect(normalizeFileReference('goal_criteria.go:186')).toBe('goal_criteria.go')
    expect(normalizeFileReference('internal/agent/goal_criteria.go:186:4')).toBe('internal/agent/goal_criteria.go')
    expect(normalizeFileReference('./docs/README.md')).toBe('docs/README.md')
    expect(normalizeFileReference('docs\\README.md')).toBe('docs/README.md')
  })

  it('拒绝绝对路径、父目录穿越和空引用', () => {
    expect(normalizeFileReference('/etc/passwd')).toBe('')
    expect(normalizeFileReference('C:\\work\\main.go')).toBe('')
    expect(normalizeFileReference('../main.go')).toBe('')
    expect(normalizeFileReference('docs/../../main.go')).toBe('')
    expect(normalizeFileReference('')).toBe('')
  })
})
