import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { ArtifactService } from '@/api'
import { useArtifactBrowser } from './useArtifactBrowser'

vi.mock('@/api', () => ({
  ArtifactService: {
    ListByConversation: vi.fn(),
    GetDetail: vi.fn(),
    UpdateContent: vi.fn(),
    Delete: vi.fn(),
  },
}))

type ArtifactDetail = NonNullable<Awaited<ReturnType<typeof ArtifactService.GetDetail>>>
type ArtifactItem = Awaited<ReturnType<typeof ArtifactService.ListByConversation>>[number]

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

function detail(id: string): ArtifactDetail {
  return {
    artifact: {
      id, conversationId: 'c1', runId: 'r1', title: id, type: 'markdown', currentVersion: 1, createdAt: '2026-01-01',
    },
    versions: [{ version: 1, content: id, createdAt: '2026-01-01' }],
  }
}

describe('artifact browser request ownership', () => {
  beforeEach(() => { vi.clearAllMocks() })

  it('does not let an older detail response replace the newer selection', async () => {
    const first = deferred<ArtifactDetail>()
    const second = deferred<ArtifactDetail>()
    vi.mocked(ArtifactService.GetDetail)
      .mockReturnValueOnce(first.promise as ReturnType<typeof ArtifactService.GetDetail>)
      .mockReturnValueOnce(second.promise as ReturnType<typeof ArtifactService.GetDetail>)
    const browser = useArtifactBrowser({ conversationId: () => 'c1', visible: () => true })
    const firstLoad = browser.select('a')
    const secondLoad = browser.select('b')
    second.resolve(detail('b'))
    await secondLoad
    first.resolve(detail('a'))
    await firstLoad
    expect(browser.currentId.value).toBe('b')
    expect(browser.detail.value?.artifact.id).toBe('b')
  })

  it('rejects a list response from the previous conversation', async () => {
    const pending = deferred<ArtifactItem[]>()
    vi.mocked(ArtifactService.ListByConversation).mockImplementation((id: string) => {
      if (id === 'c1') return pending.promise as ReturnType<typeof ArtifactService.ListByConversation>
      return Promise.resolve([]) as unknown as ReturnType<typeof ArtifactService.ListByConversation>
    })
    const conversationId = ref('c1')
    const browser = useArtifactBrowser({ conversationId: () => conversationId.value, visible: () => true })
    const loading = browser.reload()
    conversationId.value = 'c2'
    pending.resolve([detail('old').artifact])
    await loading
    expect(browser.list.value).toEqual([])
  })

  it('ignores a response after the panel closes', async () => {
    const pending = deferred<ArtifactDetail>()
    vi.mocked(ArtifactService.GetDetail).mockReturnValue(pending.promise as ReturnType<typeof ArtifactService.GetDetail>)
    const visible = ref(true)
    const browser = useArtifactBrowser({ conversationId: () => 'c1', visible: () => visible.value })
    const loading = browser.select('a')
    visible.value = false
    pending.resolve(detail('a'))
    await loading
    expect(browser.detail.value).toBeNull()
  })
})
