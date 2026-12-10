import { describe, expect, it, vi } from 'vitest'
import { openWorkspaceFile } from './useWorkspaceFile'

const openFile = vi.fn()
const revealFile = vi.fn(async () => undefined)

vi.mock('@/stores/workspace', () => ({
  useWorkspaceStore: () => ({ openFile }),
}))
vi.mock('@/stores/file', () => ({
  useFileStore: () => ({ revealFile }),
}))

describe('openWorkspaceFile', () => {
  it('opens the tab and reveals the file exactly once', async () => {
    await openWorkspaceFile('src/main.go')
    expect(openFile).toHaveBeenCalledTimes(1)
    expect(openFile).toHaveBeenCalledWith('src/main.go')
    expect(revealFile).toHaveBeenCalledTimes(1)
    expect(revealFile).toHaveBeenCalledWith('src/main.go')
    expect(openFile.mock.invocationCallOrder[0]).toBeLessThan(revealFile.mock.invocationCallOrder[0])
  })
})
