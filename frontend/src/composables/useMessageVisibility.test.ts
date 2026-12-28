// @vitest-environment happy-dom
import { createApp, defineComponent, h, nextTick, ref } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useMessageVisibility } from './useMessageVisibility'

let app: ReturnType<typeof createApp> | undefined

afterEach(() => {
  app?.unmount()
  app = undefined
  vi.unstubAllGlobals()
})

describe('消息可见性预取窗口', () => {
  it('首次回调前不 hydration 全部历史，回调后只保留交集窗口', async () => {
    let callback!: IntersectionObserverCallback
    const observe = vi.fn()
    const disconnect = vi.fn()
    vi.stubGlobal('IntersectionObserver', class {
      constructor(handler: IntersectionObserverCallback) { callback = handler }
      observe = observe
      disconnect = disconnect
    })
    const root = ref<HTMLElement>()
    const items = ref([{ id: 'a' }, { id: 'b' }])
    let visible = ref<Set<string>>(new Set())
    let settled = ref(false)
    let isVisible = (_id: string) => false
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp(defineComponent({
      setup() {
        const state = useMessageVisibility(root, items)
        visible = state.visibleIds
        settled = state.settled
        isVisible = state.isVisible
        return () => h('div', { ref: root }, items.value.map(item => h('div', {
          'data-message-id': item.id,
          'data-visible': String(isVisible(item.id)),
        })))
      },
    }))
    app.mount(host)
    await nextTick()
    expect(observe).toHaveBeenCalled()
    expect(settled.value).toBe(false)
    expect(isVisible('a')).toBe(false)
    expect(isVisible('b')).toBe(false)
    callback([
      { target: host.querySelector('[data-message-id="a"]')!, isIntersecting: true } as IntersectionObserverEntry,
      { target: host.querySelector('[data-message-id="b"]')!, isIntersecting: false } as IntersectionObserverEntry,
    ], {} as IntersectionObserver)
    expect([...visible.value]).toEqual(['a'])
    expect(settled.value).toBe(true)
    expect(isVisible('a')).toBe(true)
    expect(isVisible('b')).toBe(false)
    items.value = [...items.value, { id: 'c' }]
    await nextTick()
    expect(settled.value).toBe(false)
    expect(isVisible('b')).toBe(false)
    expect(isVisible('c')).toBe(true)
    expect(host.querySelector('[data-message-id="b"]')?.getAttribute('data-visible')).toBe('false')
    expect(host.querySelector('[data-message-id="c"]')?.getAttribute('data-visible')).toBe('true')
    app.unmount()
    app = undefined
    expect(disconnect).toHaveBeenCalled()
  })

  it('消息内容变化但 ID 列表不变时不重建 IntersectionObserver', async () => {
    const observe = vi.fn()
    const disconnect = vi.fn()
    vi.stubGlobal('IntersectionObserver', class {
      constructor(_handler: IntersectionObserverCallback) {}
      observe = observe
      disconnect = disconnect
    })
    const root = ref<HTMLElement>()
    const items = ref([{ id: 'a' }, { id: 'b' }])
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp(defineComponent({
      setup() {
        useMessageVisibility(root, items)
        return () => h('div', { ref: root })
      },
    }))
    app.mount(host)
    await nextTick()
    observe.mockClear()
    disconnect.mockClear()

    // 流式输出会替换消息对象，但不会改变消息 ID；可见性观察器不应随之断开重连。
    items.value = [{ id: 'a' }, { id: 'b' }]
    await nextTick()

    expect(observe).not.toHaveBeenCalled()
    expect(disconnect).not.toHaveBeenCalled()
  })

  it('新增消息只观察新行，不重连已有 IntersectionObserver', async () => {
    const observe = vi.fn()
    const unobserve = vi.fn()
    const disconnect = vi.fn()
    vi.stubGlobal('IntersectionObserver', class {
      constructor(_handler: IntersectionObserverCallback) {}
      observe = observe
      unobserve = unobserve
      disconnect = disconnect
    })
    const root = ref<HTMLElement>()
    const items = ref([{ id: 'a' }, { id: 'b' }])
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp(defineComponent({
      setup() {
        useMessageVisibility(root, items)
        return () => h('div', { ref: root }, items.value.map(item => h('div', {
          'data-message-id': item.id,
        })))
      },
    }))
    app.mount(host)
    await nextTick()
    observe.mockClear()
    disconnect.mockClear()

    items.value = [...items.value, { id: 'c' }]
    await nextTick()

    expect(disconnect).not.toHaveBeenCalled()
    expect(observe).toHaveBeenCalledTimes(1)
    expect((observe.mock.calls[0][0] as HTMLElement).dataset.messageId).toBe('c')
    expect(unobserve).not.toHaveBeenCalled()
  })

  it('不支持 IntersectionObserver 时回退为全部可见', async () => {
    vi.stubGlobal('IntersectionObserver', undefined)
    const root = ref<HTMLElement>()
    const items = ref([{ id: 'a' }, { id: 'b' }])
    let visible = ref(new Set<string>())
    const host = document.createElement('div')
    document.body.append(host)
    app = createApp(defineComponent({
      setup() {
        const state = useMessageVisibility(root, items)
        visible = state.visibleIds
        return () => h('div', { ref: root })
      },
    }))
    app.mount(host)
    await nextTick()
    expect([...visible.value]).toEqual(['a', 'b'])
  })
})
