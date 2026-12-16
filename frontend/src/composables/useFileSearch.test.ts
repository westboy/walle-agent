import { createSSRApp, ref } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { FileService } from '@/api'
import { useFileSearch } from './useFileSearch'

const state = vi.hoisted(() => ({
  activeId: 'c1',
  conversations: [{ id: 'c1', workspaceMode: 'bound', workspaceError: '' }],
  scopeKey: 'c1:root',
}))

vi.mock('@/api', () => ({ FileService: { SearchFiles: vi.fn() } }))
vi.mock('@/stores/conversation', () => ({ useConversationStore: () => state }))
vi.mock('@/stores/file', () => ({ useFileStore: () => ({ scopeKey: state.scopeKey, activeRootId: 'primary' }) }))

async function search(result: Awaited<ReturnType<typeof FileService.SearchFiles>>) {
  vi.mocked(FileService.SearchFiles).mockResolvedValue(result)
  let current!: ReturnType<typeof useFileSearch>
  const app = createSSRApp({
    setup() {
      current = useFileSearch(ref('needle'))
      return () => null
    },
  })
  await renderToString(app)
  expect(current.loading.value).toBe(true)
  await vi.advanceTimersByTimeAsync(150)
  return current
}

describe('工作区文件搜索信封', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.clearAllMocks()
    state.activeId = 'c1'
    state.conversations = [{ id: 'c1', workspaceMode: 'bound', workspaceError: '' }]
  })
  afterEach(() => vi.useRealTimers())

  it('保留结果上限及对应停止原因', async () => {
    const current = await search({ entries: [], truncated: true, stopReason: 'result_limit' })
    expect(current.truncated.value).toBe(true)
    expect(current.stopReason.value).toBe('result_limit')
    expect(current.error.value).toBe('')
  })

  it('区分访问上限，不把它误写为结果上限', async () => {
    const current = await search({ entries: [], truncated: true, stopReason: 'visit_limit' })
    expect(current.truncated.value).toBe(true)
    expect(current.stopReason.value).toBe('visit_limit')
  })

  it('搜索失败时清空结果并显示可重试文案', async () => {
    vi.mocked(FileService.SearchFiles).mockRejectedValue(new Error('offline'))
    let current!: ReturnType<typeof useFileSearch>
    const app = createSSRApp({
      setup() {
        current = useFileSearch(ref('needle'))
        return () => null
      },
    })
    await renderToString(app)
    await vi.advanceTimersByTimeAsync(150)
    expect(current.results.value).toEqual([])
    expect(current.truncated.value).toBe(false)
    expect(current.stopReason.value).toBe('')
    expect(current.error.value).toBe('未能搜索工作区文件，请重试。')
  })
})
