import { describe, expect, it } from 'vitest'
import { resolveWorkspaceRootPath } from './workspaceRootPath'

describe('workspace root path', () => {
  it('resolves a root-relative entry against the selected root', () => {
    expect(resolveWorkspaceRootPath('F:\\shared\\repo', '_hlc')).toBe('F:\\shared\\repo/_hlc')
    expect(resolveWorkspaceRootPath('/shared/repo/', 'nested/file.txt')).toBe('/shared/repo/nested/file.txt')
  })

  it('rejects a missing root', () => {
    expect(() => resolveWorkspaceRootPath('', 'file.txt')).toThrow('当前工作区根不可用')
  })
})
