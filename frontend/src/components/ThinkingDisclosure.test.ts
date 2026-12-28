// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick, type App } from 'vue'
import ThinkingDisclosure from './ThinkingDisclosure.vue'

describe('ThinkingDisclosure 文本对齐', () => {
  let app: App | undefined
  let host: HTMLDivElement | undefined

  afterEach(() => {
    app?.unmount()
    app = undefined
    host?.remove()
    host = undefined
  })

  async function renderThinking(text: string): Promise<HTMLPreElement> {
    host = document.createElement('div')
    document.body.append(host)
    app = createApp(ThinkingDisclosure, { text })
    app.mount(host)
    host.querySelector<HTMLButtonElement>('.thinking-trigger')?.click()
    await nextTick()
    const pre = host.querySelector('pre')
    if (!pre) throw new Error('思考正文未渲染')
    return pre
  }

  it('移除模型输出在行首留下的空格和制表符，保留换行与行内空格', async () => {
    const pre = await renderThinking('  第一行  \n\t第二行\n 第三行')

    expect(pre.textContent).toBe('第一行  \n第二行\n第三行')
  })

  it('统一 CRLF 和 CR 换行，避免 Windows 换行造成额外错位', async () => {
    const pre = await renderThinking('第一行\r\n 第二行\r 第三行')

    expect(pre.textContent).toBe('第一行\n第二行\n第三行')
  })
})

describe('ThinkingDisclosure 固定高度与底部遮罩', () => {
  const FIXED_HEIGHT = 240
  let app: App | undefined
  let host: HTMLDivElement | undefined
  let preScrollHeight = 600

  beforeEach(() => {
    preScrollHeight = 600
    vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.tagName === 'PRE' ? preScrollHeight : 0
    })
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.tagName === 'PRE' ? FIXED_HEIGHT : 0
    })
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    host?.remove()
    host = undefined
    vi.restoreAllMocks()
  })

  async function expand(text = '第一行\n第二行'): Promise<HTMLPreElement> {
    host = document.createElement('div')
    document.body.append(host)
    app = createApp(ThinkingDisclosure, { text })
    app.mount(host)
    host.querySelector<HTMLButtonElement>('.thinking-trigger')?.click()
    await nextTick()
    const pre = host.querySelector('pre')
    if (!pre) throw new Error('思考正文未渲染')
    return pre
  }

  function hasBottomFade(): boolean {
    return !!host?.querySelector('.thinking-body')?.classList.contains('has-bottom-fade')
  }

  it('内容超出固定高度且未滚到底部时显示底部遮罩', async () => {
    const pre = await expand()
    pre.scrollTop = 0
    pre.dispatchEvent(new Event('scroll'))
    await nextTick()

    expect(hasBottomFade()).toBe(true)
  })

  it('滚到底部后隐藏底部遮罩', async () => {
    const pre = await expand()
    pre.scrollTop = preScrollHeight - FIXED_HEIGHT
    pre.dispatchEvent(new Event('scroll'))
    await nextTick()

    expect(hasBottomFade()).toBe(false)
  })

  it('内容未超出固定高度时不显示底部遮罩', async () => {
    preScrollHeight = 200
    await expand()

    expect(hasBottomFade()).toBe(false)
  })
})
