import { describe, expect, it } from 'vitest'
import type { RunFileDTO } from '@/api'
import { parseDiff, relatedChanges, snapshotFiles } from './reviewDiff'

function file(relativePath: string, diffState?: string): RunFileDTO {
  return { workspacePath: '/work', relativePath, diffState, outsideWorkspace: false, source: 'file_write', createdAt: '' }
}

describe('变更审阅', () => {
  it('分块恢复双行号，忽略补丁头，不误删内容中的连续加减号', () => {
    const lines = parseDiff(['diff --git a/a b/a', '--- a/a', '+++ b/a', '@@ -9,2 +9,2 @@', ' context',
      '---value', '+++value', '\\ No newline at end of file', '@@ -22,0 +24 @@', '+new'].join('\n'))
    expect(lines.map(r => [r.kind, r.old, r.next])).toEqual([
      ['hunk', undefined, undefined], ['same', 9, 9], ['del', 10, undefined], ['add', undefined, 10],
      ['note', undefined, undefined], ['hunk', undefined, undefined], ['add', undefined, 24],
    ])
    expect(lines[3].text).toBe('++value')
  })
  it('排除独立交付物和项目外文件，未保存和无法归属的记录不伪造统计', () => {
    const files = snapshotFiles([file('src/x.ts', 'modified'), file('docs/a.md'), file('a.go', 'diverged'),
      file('README', 'unchanged'), file('export.pdf'), file('photo.png'), { ...file('secret'), outsideWorkspace: true }])
    expect(files.map(f => f.path)).toEqual(['src/x.ts', 'docs/a.md', 'a.go', 'README'])
    expect(files[1].notice).toContain('未保存')
    expect(files[1].added).toBeUndefined()
    expect(files[2].notice).toContain('其他变化')
    expect(files[3].added).toBe(0)
  })
  it('实时过滤按相对路径匹配，保留同一文件不同暂存状态和重命名', () => {
    const changes = [
      { path: 'a.ts', category: 'staged', status: 'M' }, { path: 'a.ts', category: 'unstaged', status: 'M' },
      { path: 'renamed.md', oldPath: 'doc.md', category: 'staged', status: 'R100' },
      { path: 'sub/a.ts', category: 'untracked', status: 'A' },
    ]
    expect(relatedChanges(changes, snapshotFiles([file('a.ts'), file('doc.md')]))).toEqual(changes.slice(0, 3))
  })
})
