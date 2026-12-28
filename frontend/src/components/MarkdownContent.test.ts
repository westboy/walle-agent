// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, ref } from 'vue'
import MarkdownContent from './MarkdownContent.vue'
import { renderMarkdown } from '@/composables/useMarkdown'
import { clearMarkdownRenderCache } from '@/composables/markdownRenderCache'

const { hydrateMermaid, openURL, toast } = vi.hoisted(() => ({
  hydrateMermaid: vi.fn(),
  openURL: vi.fn(),
  toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn(), info: vi.fn() },
}))
vi.mock('@/composables/mermaid', () => ({ hydrateMermaid }))
vi.mock('@/api', () => ({ Browser: { OpenURL: openURL } }))
vi.mock('naive-ui', () => ({ useMessage: () => toast }))
vi.mock('@/composables/useMarkdown', () => ({ renderMarkdown: vi.fn() }))

let app: ReturnType<typeof createApp> | undefined
const clipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, 'clipboard')

beforeEach(() => {
  clearMarkdownRenderCache()
  vi.useFakeTimers()
  hydrateMermaid.mockReset()
  openURL.mockReset().mockResolvedValue(undefined)
  toast.success.mockReset()
  toast.error.mockReset()
  toast.warning.mockReset()
  toast.info.mockReset()
  vi.mocked(renderMarkdown).mockReset()
  vi.mocked(renderMarkdown).mockImplementation(source => `<div class="w-mermaid">${source}</div>`)
})

afterEach(() => {
  app?.unmount()
  app = undefined
  document.body.innerHTML = ''
  if (clipboardDescriptor) Object.defineProperty(navigator, 'clipboard', clipboardDescriptor)
  else Reflect.deleteProperty(navigator, 'clipboard')
  vi.useRealTimers()
})

async function mount(source = 'diagram', sourceType: 'chat' | 'file' = 'chat', onLinkClick?: (href: string) => void) {
  const host = document.createElement('div')
  document.body.append(host)
  app = createApp({
    setup: () => () => h(MarkdownContent, {
      source,
      sourceType,
      ...(onLinkClick ? { onLinkClick } : {}),
    }),
  })
  app.mount(host)
  await nextTick()
  return host
}

function click(element: Element, type = 'click', button = 0): MouseEvent {
  const event = new MouseEvent(type, { bubbles: true, cancelable: true, button })
  element.dispatchEvent(event)
  return event
}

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
    await mount('diagram')
    app!.unmount()
    app = undefined
    await vi.advanceTimersByTimeAsync(200)

    expect(hydrateMermaid).not.toHaveBeenCalled()
  })

  it('聊天外链交给系统浏览器且不触发主页面导航', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="https://github.com/walle">GitHub</a></p>')
    const host = await mount('link')
    const event = click(host.querySelector('a')!)

    expect(event.defaultPrevented).toBe(true)
    expect(openURL).toHaveBeenCalledExactlyOnceWith('https://github.com/walle')
  })

  it('文件中键外链同样交给系统浏览器', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="//example.com/docs">文档</a></p>')
    const host = await mount('link')
    const event = click(host.querySelector('a')!, 'auxclick', 1)

    expect(event.defaultPrevented).toBe(true)
    expect(openURL).toHaveBeenCalledExactlyOnceWith('https://example.com/docs')
  })

  it('危险协议被阻止且不调用外部打开能力', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="javascript:alert(1)">危险链接</a></p>')
    const host = await mount('link')
    const event = click(host.querySelector('a')!)

    expect(event.defaultPrevented).toBe(true)
    expect(openURL).not.toHaveBeenCalled()
    expect(toast.warning).toHaveBeenCalledWith('已阻止不安全的链接')
  })

  it('文件相对链接通过自定义事件保留工作区跳转', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="../README.md#usage">说明</a></p>')
    const onLinkClick = vi.fn()
    const host = await mount('link', 'file', onLinkClick)
    const event = click(host.querySelector('a')!)

    expect(event.defaultPrevented).toBe(true)
    expect(onLinkClick).toHaveBeenCalledExactlyOnceWith('../README.md#usage')
    expect(openURL).not.toHaveBeenCalled()
  })

  it('聊天章节链接只滚动当前 Markdown 内容', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<h2 id="usage">Usage</h2><p><a href="#usage">查看用法</a></p>')
    const host = await mount('link')
    const heading = host.querySelector('h2')!
    heading.scrollIntoView = vi.fn()
    const event = click(host.querySelector('a')!)

    expect(event.defaultPrevented).toBe(true)
    expect(heading.scrollIntoView).toHaveBeenCalledWith({ block: 'start' })
    expect(openURL).not.toHaveBeenCalled()
  })

  it('右键链接提供打开与复制菜单而不是 WebView 默认导航', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="https://example.com">示例</a></p>')
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    const host = await mount('link')
    const event = new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 40, clientY: 50 })
    host.querySelector('a')!.dispatchEvent(event)
    await nextTick()

    expect(event.defaultPrevented).toBe(true)
    const menu = document.querySelector<HTMLElement>('[aria-label="链接操作"]')
    expect(menu).not.toBeNull()
    const copy = Array.from(menu!.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'))
      .find(item => item.textContent?.includes('复制链接'))!
    copy.click()
    await Promise.resolve()
    await nextTick()

    expect(writeText).toHaveBeenCalledExactlyOnceWith('https://example.com')
    expect(toast.success).toHaveBeenCalledWith('链接已复制')
    expect(document.querySelector('[aria-label="链接操作"]')).toBeNull()
  })
})
