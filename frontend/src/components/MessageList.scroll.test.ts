// @vitest-environment happy-dom
import { createApp, h, nextTick } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MessageDTO } from '@/api'
import MessageList from './MessageList.vue'

type WorkspaceMock = {
  activeConversationId: string
  stateKey: string
  state: { messageScrollTop: number | null }
  setMessageScrollTop: ReturnType<typeof vi.fn>
}

const workspaceMock = vi.hoisted(() => ({ current: undefined as WorkspaceMock | undefined }))

vi.mock('@/stores/workspace', async () => {
  const { customRef, reactive } = await import('vue')
  let key = 'c|root|primary'
  const stateKey = customRef<string>((track, trigger) => ({
    get() { track(); return key },
    set(value: string) { key = value; trigger() },
  }))
  const state = reactive({ messageScrollTop: null as number | null })
  const store = reactive({
    activeConversationId: 'c',
    stateKey,
    state,
    setMessageScrollTop: vi.fn((value: number) => { state.messageScrollTop = value }),
  })
  workspaceMock.current = store
  return { useWorkspaceStore: () => store }
})
const workspace = workspaceMock.current!
const visibilityMock = vi.hoisted(() => ({ current: undefined as { settled: { value: boolean } } | undefined }))
vi.mock('@/stores/conversationTasks', () => ({ useConversationTasksStore: () => ({ lists: {} }) }))
vi.mock('@/composables/useMessageVisibility', async () => {
  const { ref } = await import('vue')
  const settled = ref(true)
  visibilityMock.current = { settled }
  return { useMessageVisibility: () => ({ settled, isVisible: () => true }) }
})
vi.mock('./ConversationMinimap.vue', () => ({ default: () => h('div') }))
vi.mock('./UserMessage.vue', () => ({ default: (props: { message: MessageDTO }) => h('div', props.message.id) }))
vi.mock('./AssistantMessage.vue', () => ({ default: (props: { message: MessageDTO }) => h('div', props.message.id) }))
vi.mock('./TaskDecisionCard.vue', () => ({ default: () => h('div') }))
vi.mock('./Icon.vue', () => ({ default: () => h('span') }))

let app: ReturnType<typeof createApp> | undefined
let host: HTMLDivElement | undefined
let scrollHeight = 10_000
let resizeCallback: ResizeObserverCallback | undefined
let frameId = 0
const frameCallbacks = new Map<number, FrameRequestCallback>()

function messages(): MessageDTO[] {
  return Array.from({ length: 20 }, (_, index) => ({
    id: `m-${index}`,
    role: index % 2 ? 'assistant' : 'user',
    runId: index % 2 ? `r-${index}` : '',
    createdAt: '',
    status: 'done',
    parts: [{ seq: 1, type: 'text', content: `message-${index}` }],
  }))
}

function mount(saved: number | null): HTMLDivElement {
  workspace.state.messageScrollTop = saved
  workspace.setMessageScrollTop.mockClear()
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({
    render: () => h(MessageList, { messages: messages(), plans: [], sending: false, conversationId: 'c' }),
  })
  app.component('NTooltip', (_, { slots }) => h('div', [slots.trigger?.(), slots.default?.()]))
  app.mount(host)
  return host
}

async function flushFrames(): Promise<void> {
  const callbacks = [...frameCallbacks.values()]
  frameCallbacks.clear()
  for (const callback of callbacks) callback(0)
  await nextTick()
}

function triggerResize(): void {
  resizeCallback?.([], {} as ResizeObserver)
}

beforeEach(() => {
  workspace.activeConversationId = 'c'
  workspace.stateKey = 'c|root|primary'
  workspace.state.messageScrollTop = null
  visibilityMock.current!.settled.value = true
  scrollHeight = 10_000
  resizeCallback = undefined
  frameCallbacks.clear()
  vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockImplementation(function (this: HTMLElement) {
    return this.classList.contains('message-list') ? scrollHeight : 0
  })
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockImplementation(function (this: HTMLElement) {
    return this.classList.contains('message-list') ? 800 : 0
  })
  vi.spyOn(HTMLElement.prototype, 'scrollTo').mockImplementation(() => {})
  vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
    frameCallbacks.set(++frameId, callback)
    return frameId
  })
  vi.stubGlobal('cancelAnimationFrame', (id: number) => frameCallbacks.delete(id))
  vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: false })))
  Object.defineProperty(document, 'elementsFromPoint', { configurable: true, value: undefined })
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: ResizeObserverCallback) { resizeCallback = callback }
    observe = vi.fn()
    disconnect = vi.fn()
    unobserve = vi.fn()
  })
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host?.remove()
  host = undefined
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(document, 'elementsFromPoint')
})

describe('MessageList 滚动恢复与回到最新', () => {
  it.each([
    [null, 9_200],
    [1_234, 1_234],
  ])('首次挂载前的滚动事件不覆盖已保存阅读位置 %s', async (saved, expected) => {
    const mounted = mount(saved)
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    scroller.scrollTop = 0
    scroller.dispatchEvent(new Event('scroll'))

    await nextTick()
    await flushFrames()

    expect(scroller.scrollTop).toBe(expected)
    expect(workspace.state.messageScrollTop).not.toBe(0)
  })

  it('首次可见性回调前不按完整正文恢复，避免离屏卸载后丢失阅读位置', async () => {
    visibilityMock.current!.settled.value = false
    const mounted = mount(4_000)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    expect(scroller.scrollTop).not.toBe(4_000)

    visibilityMock.current!.settled.value = true
    await nextTick()
    await flushFrames()

    expect(scroller.scrollTop).toBe(4_000)
    expect(workspace.state.messageScrollTop).toBe(4_000)
  })

  it('首次可见性稳定前用户滚动会取消延迟恢复', async () => {
    visibilityMock.current!.settled.value = false
    const mounted = mount(4_000)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!

    scroller.scrollTop = 1_500
    scroller.dispatchEvent(new WheelEvent('wheel', { deltaY: -120, bubbles: true }))
    scroller.dispatchEvent(new Event('scroll'))
    visibilityMock.current!.settled.value = true
    await nextTick()
    await flushFrames()

    expect(scroller.scrollTop).toBe(1_500)
    expect(workspace.state.messageScrollTop).toBe(1_500)
  })

  it('回到最新使用即时定位，并在懒加载增高后继续贴底', async () => {
    const mounted = mount(1_200)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    const latest = mounted.querySelector<HTMLButtonElement>('.scroll-latest')!
    expect(latest).not.toBeNull()

    latest.click()
    expect(scroller.scrollTo).toHaveBeenCalledWith({ top: 10_000, behavior: 'auto' })
    scroller.scrollTop = 10_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()

    scrollHeight = 12_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBeGreaterThanOrEqual(11_200)
  })

  it('跟随底部时流式正文连续增高，在每次 resize 回调内完成贴底', async () => {
    const mounted = mount(null)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    expect(scroller.scrollTop).toBe(9_200)

    for (const delta of [28, 28, 56]) {
      scrollHeight += delta
      triggerResize()
      // 在下一帧之前断言，避免只验证最终位置而漏掉短暂偏移。
      expect(scroller.scrollTop).toBe(scrollHeight - scroller.clientHeight)
      scroller.dispatchEvent(new Event('scroll'))
      await flushFrames()
    }
  })

  it('用户上翻与内容增高同帧发生时仍能停止跟随', async () => {
    const mounted = mount(1_200)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    mounted.querySelector<HTMLButtonElement>('.scroll-latest')!.click()
    scroller.scrollTop = 10_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()

    scrollHeight = 12_000
    scroller.scrollTop = 3_000
    scroller.dispatchEvent(new WheelEvent('wheel', { deltaY: -120, bubbles: true }))
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBeLessThan(5_000)
  })

  it('底部向上滚轮意图在 scroll 事件前即可退出尾部跟随', async () => {
    const mounted = mount(null)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    expect(scroller.scrollTop).toBe(9_200)

    scrollHeight = 12_000
    scroller.dispatchEvent(new WheelEvent('wheel', { deltaY: -120, bubbles: true }))
    triggerResize()
    expect(scroller.scrollTop).toBe(9_200)
    await flushFrames()

    expect(scroller.scrollTop).toBe(9_200)
  })

  it('新会话定位到底部后，历史占位高度变化不会把视图停在中间', async () => {
    const mounted = mount(null)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    expect(scroller.scrollTop).toBe(9_200)

    scrollHeight = 12_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBeGreaterThanOrEqual(11_200)
  })

  it('保存位置超出占位高度时等待真实 hydration，再恢复原阅读位置', async () => {
    scrollHeight = 6_000
    const mounted = mount(8_000)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    expect(scroller.scrollTop).toBe(5_200)
    expect(workspace.state.messageScrollTop).toBe(8_000)

    scrollHeight = 12_000
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBe(8_000)
    expect(workspace.state.messageScrollTop).toBe(8_000)
  })

  it('普通点击不会取消尚未完成的阅读位置恢复', async () => {
    scrollHeight = 6_000
    const mounted = mount(8_000)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    scroller.querySelector('div')!.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    const actionButton = document.createElement('button')
    scroller.append(actionButton)
    actionButton.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', bubbles: true }))

    scrollHeight = 12_000
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBe(8_000)
    expect(workspace.state.messageScrollTop).toBe(8_000)
  })

  it('阅读位置恢复期间发生外部导航时，以新位置为准', async () => {
    scrollHeight = 6_000
    const mounted = mount(8_000)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!

    scroller.scrollTop = 2_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()
    scrollHeight = 12_000
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBe(2_000)
    expect(workspace.state.messageScrollTop).toBe(2_000)
  })

  it('外部跳转尚未结束时发生 resize，不再被尾部跟随拉回', async () => {
    const mounted = mount(1_200)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    mounted.querySelector<HTMLButtonElement>('.scroll-latest')!.click()
    scroller.scrollTop = 10_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()

    scrollHeight = 12_000
    scroller.scrollTop = 2_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBe(2_000)
    scroller.dispatchEvent(new Event('scrollend'))
  })

  it('同一会话切换工作区状态时恢复新状态的阅读位置', async () => {
    const mounted = mount(1_234)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!

    workspace.stateKey = 'c|other-root|primary'
    workspace.state.messageScrollTop = 4_321
    await nextTick()
    await flushFrames()

    expect(scroller.scrollTop).toBe(4_321)
  })
})

describe('MessageList 流式输出期间的阅读锚点', () => {
  function rect(top: number, height: number): DOMRect {
    return { top, left: 0, right: 800, bottom: top + height, width: 800, height, x: 0, y: top, toJSON: () => ({}) } as DOMRect
  }

  function anchorFixture(scroller: HTMLElement, paragraphTop: number) {
    const row = scroller.querySelector<HTMLElement>('.inner .message-row')!
    const paragraph = document.createElement('p')
    row.append(paragraph)
    const state = { paragraphTop }
    vi.spyOn(scroller, 'getBoundingClientRect').mockImplementation(() => rect(0, 800))
    vi.spyOn(paragraph, 'getBoundingClientRect').mockImplementation(() => rect(state.paragraphTop - scroller.scrollTop, 24))
    vi.spyOn(row, 'getBoundingClientRect').mockImplementation(() => rect(state.paragraphTop - 100 - scroller.scrollTop, 400))
    Object.defineProperty(document, 'elementsFromPoint', { configurable: true, value: () => [paragraph] })
    return { paragraph, row, state }
  }

  it('拖拽滚动条时过期的阅读锚点不会把视图拉回', async () => {
    const mounted = mount(null)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    anchorFixture(scroller, 3_000)

    scroller.scrollTop = 5_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()

    // 下一帧：流式高度增长先调度 keepPositionOnResize，随后本帧拖拽把位置改到 4_000。
    scrollHeight = 10_400
    triggerResize()
    scroller.scrollTop = 4_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()

    expect(scroller.scrollTop).toBe(4_000)
  })

  it('连续拖拽多帧时位置单调跟随指针，不来回抖动', async () => {
    const mounted = mount(null)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    anchorFixture(scroller, 3_000)

    scroller.scrollTop = 5_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()

    for (const next of [4_600, 4_200, 3_800]) {
      scrollHeight += 120
      triggerResize()
      scroller.scrollTop = next
      scroller.dispatchEvent(new Event('scroll'))
      await flushFrames()
      expect(scroller.scrollTop).toBe(next)
    }
  })

  it('内容在视口上方增长且用户未移动时仍按锚点补偿', async () => {
    const mounted = mount(null)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    const fixture = anchorFixture(scroller, 3_000)

    scroller.scrollTop = 5_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()
    scroller.dispatchEvent(new Event('scrollend'))

    scrollHeight = 10_400
    fixture.state.paragraphTop = 3_200
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBe(5_200)
  })

  it('滚轮滚动期间内容在视口上方增长仍补偿，不冻结阅读位置', async () => {
    const mounted = mount(null)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    const fixture = anchorFixture(scroller, 3_000)

    scroller.scrollTop = 5_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()
    scroller.dispatchEvent(new Event('scrollend'))

    scrollHeight = 10_400
    fixture.state.paragraphTop = 3_200
    scroller.dispatchEvent(new WheelEvent('wheel', { deltaY: -120, bubbles: true }))
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBe(5_200)
  })

  it('滚轮位移与上方内容增长同帧发生时保留用户位移并补偿布局变化', async () => {
    const mounted = mount(null)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    const fixture = anchorFixture(scroller, 3_000)

    scroller.scrollTop = 5_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()
    scroller.dispatchEvent(new Event('scrollend'))

    scrollHeight = 10_400
    fixture.state.paragraphTop = 3_200
    scroller.dispatchEvent(new WheelEvent('wheel', { deltaY: -120, bubbles: true }))
    scroller.scrollTop = 4_800
    scroller.dispatchEvent(new Event('scroll'))
    triggerResize()
    await flushFrames()

    expect(scroller.scrollTop).toBe(5_000)
  })

  it('滚动条持续拖拽期间内容增高不会执行阅读锚点补偿', async () => {
    const mounted = mount(null)
    await nextTick()
    await flushFrames()
    const scroller = mounted.querySelector<HTMLElement>('.message-list')!
    const fixture = anchorFixture(scroller, 3_000)

    scroller.scrollTop = 5_000
    scroller.dispatchEvent(new Event('scroll'))
    await flushFrames()
    scroller.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, clientX: 799 }))

    for (const next of [4_600, 4_200, 3_800]) {
      scrollHeight += 120
      fixture.state.paragraphTop += 120
      scroller.scrollTop = next
      scroller.dispatchEvent(new Event('scroll'))
      triggerResize()
      await flushFrames()
      expect(scroller.scrollTop).toBe(next)
    }

    window.dispatchEvent(new PointerEvent('pointerup'))
    expect(scroller.scrollTop).toBe(3_800)
  })
})
