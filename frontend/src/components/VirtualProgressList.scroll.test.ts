// @vitest-environment happy-dom
import { createApp, h, nextTick } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import VirtualProgressList from './VirtualProgressList.vue'
import { useMessageScrollInteractionState } from '@/composables/useMessageScrollInteraction'

interface Item {
  id: string
  estimatedHeight: number
}

let app: ReturnType<typeof createApp> | undefined
let host: HTMLDivElement | undefined
let scroller: HTMLDivElement | undefined
let interaction: ReturnType<typeof useMessageScrollInteractionState> | undefined
let resizeCallback: ResizeObserverCallback | undefined
let resizeObserverInstance: {
  observe: ReturnType<typeof vi.fn>
  unobserve: ReturnType<typeof vi.fn>
  disconnect: ReturnType<typeof vi.fn>
} | undefined
let frameId = 0
const frameCallbacks = new Map<number, FrameRequestCallback>()

function items(): Item[] {
  return Array.from({ length: 100 }, (_, index) => ({ id: `item-${index}`, estimatedHeight: 100 }))
}

function mount(scrolling = false, followTail = false, heightCache?: Map<string, number>): void {
  host = document.createElement('div')
  scroller = document.createElement('div')
  scroller.className = 'message-list'
  const mountPoint = document.createElement('div')
  scroller.append(mountPoint)
  host.append(scroller)
  document.body.append(host)
  app = createApp({
    setup() {
      interaction = useMessageScrollInteractionState(() => {})
      interaction.active.value = scrolling
      return () => h(VirtualProgressList, { items: items(), overscan: 20, followTail, heightCache }, {
        default: ({ item }: { item: Item }) => h('div', { class: 'virtual-item-content' }, item.id),
      })
    },
  })
  app.mount(mountPoint)
}

async function flushFrames(): Promise<void> {
  const callbacks = [...frameCallbacks.values()]
  frameCallbacks.clear()
  for (const callback of callbacks) callback(0)
  await nextTick()
}

function triggerResize(target: HTMLElement): void {
  resizeCallback?.([{ target } as unknown as ResizeObserverEntry], {} as ResizeObserver)
}

function rect(height: number): DOMRect {
  return { top: 0, left: 0, right: 800, bottom: height, width: 800, height, x: 0, y: 0, toJSON: () => ({}) }
}

function setHeight(element: HTMLElement, height: number): void {
  vi.spyOn(element, 'getBoundingClientRect').mockImplementation(() => rect(height))
}

beforeEach(() => {
  resizeCallback = undefined
  resizeObserverInstance = undefined
  frameCallbacks.clear()
  vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockImplementation(function (this: HTMLElement) {
    return this.classList.contains('message-list') ? 20_000 : 0
  })
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockImplementation(function (this: HTMLElement) {
    return this.classList.contains('message-list') ? 800 : 0
  })
  vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
    frameCallbacks.set(++frameId, callback)
    return frameId
  })
  vi.stubGlobal('cancelAnimationFrame', (id: number) => frameCallbacks.delete(id))
  vi.stubGlobal('ResizeObserver', class {
    observe = vi.fn()
    unobserve = vi.fn()
    disconnect = vi.fn()
    constructor(callback: ResizeObserverCallback) {
      resizeCallback = callback
      resizeObserverInstance = this
    }
  })
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host?.remove()
  host = undefined
  scroller = undefined
  interaction = undefined
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('VirtualProgressList 滚动稳定', () => {
  it('新进入窗口的块首次测量高度时按真实高度补偿上方占位', async () => {
    mount()
    await nextTick()
    const root = scroller!.querySelector<HTMLElement>('.virtual-progress')!
    vi.spyOn(root, 'getBoundingClientRect').mockImplementation(() => ({
      top: -scroller!.scrollTop, left: 0, right: 800, bottom: 800 - scroller!.scrollTop,
      width: 800, height: 20_000, x: 0, y: -scroller!.scrollTop, toJSON: () => ({}),
    } as DOMRect))

    scroller!.scrollTop = 5_000
    scroller!.dispatchEvent(new Event('scroll'))
    await flushFrames()
    await nextTick()

    const content = scroller!.querySelector<HTMLElement>('[data-block-id="item-40"] .virtual-progress-content')!
    expect(content).not.toBeNull()
    setHeight(content, 300)
    triggerResize(content)
    await nextTick()
    await flushFrames()

    expect(scroller!.scrollTop).toBe(5_200)
  })

  it('用户滚动期间真实高度变化不修正父容器位置', async () => {
    mount()
    await nextTick()
    const root = scroller!.querySelector<HTMLElement>('.virtual-progress')!
    vi.spyOn(root, 'getBoundingClientRect').mockImplementation(() => ({
      top: -scroller!.scrollTop, left: 0, right: 800, bottom: 800 - scroller!.scrollTop,
      width: 800, height: 20_000, x: 0, y: -scroller!.scrollTop, toJSON: () => ({}),
    } as DOMRect))

    scroller!.scrollTop = 5_000
    scroller!.dispatchEvent(new Event('scroll'))
    await flushFrames()
    await nextTick()

    const content = scroller!.querySelector<HTMLElement>('[data-block-id="item-40"] .virtual-progress-content')!
    interaction!.active.value = true
    interaction!.dragging.value = true
    setHeight(content, 300)
    triggerResize(content)
    await nextTick()
    await flushFrames()

    setHeight(content, 400)
    triggerResize(content)
    await nextTick()
    await flushFrames()

    expect(scroller!.scrollTop).toBe(5_000)
  })

  it('空闲时视口上方真实高度变化仍按锚点补偿', async () => {
    mount()
    await nextTick()
    const root = scroller!.querySelector<HTMLElement>('.virtual-progress')!
    vi.spyOn(root, 'getBoundingClientRect').mockImplementation(() => ({
      top: -scroller!.scrollTop, left: 0, right: 800, bottom: 800 - scroller!.scrollTop,
      width: 800, height: 20_000, x: 0, y: -scroller!.scrollTop, toJSON: () => ({}),
    } as DOMRect))

    scroller!.scrollTop = 5_000
    scroller!.dispatchEvent(new Event('scroll'))
    await flushFrames()
    await nextTick()

    const content = scroller!.querySelector<HTMLElement>('[data-block-id="item-40"] .virtual-progress-content')!
    let height = 300
    vi.spyOn(content, 'getBoundingClientRect').mockImplementation(() => rect(height))
    triggerResize(content)
    await nextTick()
    await flushFrames()

    height = 400
    triggerResize(content)
    await nextTick()
    await flushFrames()
    expect(scroller!.scrollTop).toBe(5_300)
  })

  it('重新挂载沿用消息内已测高度，避免虚拟占位从真实高度回退到估值', async () => {
    const heightCache = new Map([['item-40', 300]])
    mount(false, false, heightCache)
    await nextTick()
    const spacer = scroller!.querySelector<HTMLElement>('.virtual-progress-spacer')!
    expect(spacer.style.height).toBe('10200px')
  })

  it('同一块同一帧多次测量只应用一次净高度变化', async () => {
    mount()
    await nextTick()
    const root = scroller!.querySelector<HTMLElement>('.virtual-progress')!
    vi.spyOn(root, 'getBoundingClientRect').mockImplementation(() => ({
      top: -scroller!.scrollTop, left: 0, right: 800, bottom: 800 - scroller!.scrollTop,
      width: 800, height: 20_000, x: 0, y: -scroller!.scrollTop, toJSON: () => ({}),
    } as DOMRect))

    scroller!.scrollTop = 5_000
    scroller!.dispatchEvent(new Event('scroll'))
    await flushFrames()
    await nextTick()

    const content = scroller!.querySelector<HTMLElement>('[data-block-id="item-40"] .virtual-progress-content')!
    let height = 100
    vi.spyOn(content, 'getBoundingClientRect').mockImplementation(() => rect(height))
    triggerResize(content)
    await nextTick()
    await flushFrames()

    height = 300
    triggerResize(content)
    height = 400
    triggerResize(content)
    await nextTick()
    await flushFrames()

    expect(scroller!.scrollTop).toBe(5_300)
  })

  it('仅收到原生 scroll 时立即退出尾部跟随，不被高度测量拉回底部', async () => {
    mount(false, true)
    await nextTick()
    const root = scroller!.querySelector<HTMLElement>('.virtual-progress')!
    vi.spyOn(root, 'getBoundingClientRect').mockImplementation(() => ({
      top: -scroller!.scrollTop, left: 0, right: 800, bottom: 800 - scroller!.scrollTop,
      width: 800, height: 20_000, x: 0, y: -scroller!.scrollTop, toJSON: () => ({}),
    } as DOMRect))

    scroller!.scrollTop = 19_200
    scroller!.dispatchEvent(new Event('scroll'))
    await flushFrames()
    await nextTick()

    const content = scroller!.querySelector<HTMLElement>('[data-block-id="item-90"] .virtual-progress-content')!
    let height = 100
    vi.spyOn(content, 'getBoundingClientRect').mockImplementation(() => rect(height))
    triggerResize(content)
    await nextTick()
    await flushFrames()

    // WebView2 拖拽原生滚动条时可能只派发 scroll；高度测量发生在下一帧之前。
    scroller!.scrollTop = 5_000
    scroller!.dispatchEvent(new Event('scroll'))
    height = 300
    triggerResize(content)
    await nextTick()
    await flushFrames()

    expect(scroller!.scrollTop).toBeLessThan(10_000)
  })

  it('窗口变化只观察新进入条目，不断开已有 ResizeObserver', async () => {
    mount()
    await nextTick()
    const root = scroller!.querySelector<HTMLElement>('.virtual-progress')!
    vi.spyOn(root, 'getBoundingClientRect').mockImplementation(() => ({
      top: -scroller!.scrollTop, left: 0, right: 800, bottom: 800 - scroller!.scrollTop,
      width: 800, height: 20_000, x: 0, y: -scroller!.scrollTop, toJSON: () => ({}),
    } as DOMRect))
    const beforeIds = new Set([...scroller!.querySelectorAll<HTMLElement>('[data-block-id]')]
      .map(element => element.dataset.blockId))
    const observer = resizeObserverInstance!
    observer.observe.mockClear()
    observer.unobserve.mockClear()
    observer.disconnect.mockClear()

    scroller!.scrollTop = 5_000
    scroller!.dispatchEvent(new Event('scroll'))
    await flushFrames()
    await nextTick()

    expect(observer.disconnect).not.toHaveBeenCalled()
    expect(observer.unobserve).toHaveBeenCalled()
    expect(observer.observe).toHaveBeenCalled()
    for (const [element] of observer.observe.mock.calls) {
      const id = (element as HTMLElement).parentElement?.dataset.blockId
      expect(id).toBeTruthy()
      expect(beforeIds.has(id!)).toBe(false)
    }
  })
})
