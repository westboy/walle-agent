import { describe, expect, it, vi } from 'vitest'
import { isMarkdownFile, markdownFileLink, openWorkspaceFile } from './useWorkspaceFile'

const openFile = vi.fn()
const revealFile = vi.fn(async () => undefined)

vi.mock('@/stores/workspace', () => ({
  useWorkspaceStore: () => ({ openFile }),
}))
vi.mock('@/stores/file', () => ({
  useFileStore: () => ({ revealFile }),
}))

describe('openWorkspaceFile', () => {
  it('识别多段文件名和大小写扩展名，非 Markdown 文件不进入文档预览', () => {
    expect(['README.v2.md', 'docs/guide.MARKDOWN', 'notes.MDX'].every(isMarkdownFile)).toBe(true)
    expect(['README.md.txt', 'main.go', 'page.html', 'folder.md/code.ts'].some(isMarkdownFile)).toBe(false)
  })

  it('按当前文档解析相对路径和章节，拒绝越界、绝对路径与协议', () => {
    const resolve = (href: string) => markdownFileLink('docs/guide.md', href)
    expect(resolve('../README.v2.md#%E7%9B%AE%E5%BD%95')).toEqual({ path: 'README.v2.md', anchor: '目录', directory: false })
    expect(resolve('./spec%20v2.md')?.path).toBe('docs/spec v2.md')
    expect(resolve('#快速开始')?.path).toBe('docs/guide.md')
    expect(resolve('../.rule/')).toEqual({ path: '.rule', anchor: '', directory: true })
    for (const path of ['../../outside', '..%2F..%2Foutside', '/root/file', 'C:\\source', '//server/path', 'file:///tmp/x', 'javascript:alert(1)', '%xx']) {
      expect(resolve(path)).toBeNull()
    }
  })

  it('opens the tab and reveals the file exactly once', async () => {
    await openWorkspaceFile('src/main.go')
    expect(openFile).toHaveBeenCalledTimes(1)
    expect(openFile).toHaveBeenCalledWith('src/main.go')
    expect(revealFile).toHaveBeenCalledTimes(1)
    expect(revealFile).toHaveBeenCalledWith('src/main.go')
    expect(openFile.mock.invocationCallOrder[0]).toBeLessThan(revealFile.mock.invocationCallOrder[0])
  })
})
