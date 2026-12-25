// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, ref } from 'vue'
import MarkdownContent from './MarkdownContent.vue'

const { hydrateMermaid } = vi.hoisted(() => ({ hydrateMermaid: vi.fn() }))
vi.mock('@/composables/mermaid', () => ({ hydrateMermaid }))
vi.mock('@/composables/useMarkdown', () => ({
  renderMarkdown: (source: string) => `<div class="w-mermaid">${source}</div>`,
}))

let app: ReturnType<typeof createApp> | undefined

beforeEach(() => {
  vi.useFakeTimers()
  hydrateMermaid.mockReset()
})

afterEach(() => {
  app?.unmount()
  app = undefined
  document.body.innerHTML = ''
  vi.useRealTimers()
})

describe('MarkdownContent', () => {
  it('流式更新防抖后只渲染最新 DOM', async () => {
    const source = ref('first')
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ setup: () => () => h(MarkdownContent, { source: source.value }) })
    app.mount(host)
    await nextTick()

    source.value = 'second'
    await nextTick()
    source.value = 'third'
    await nextTick()
    expect(hydrateMermaid).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(200)
    expect(hydrateMermaid).toHaveBeenCalledTimes(1)
    expect(hydrateMermaid.mock.calls[0]?.[0].textContent).toContain('third')
  })

  it('卸载时取消尚未执行的渲染', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp({ setup: () => () => h(MarkdownContent, { source: 'diagram' }) })
    app.mount(host)
    await nextTick()

    app.unmount()
    app = undefined
    await vi.advanceTimersByTimeAsync(200)

    expect(hydrateMermaid).not.toHaveBeenCalled()
  })
})
