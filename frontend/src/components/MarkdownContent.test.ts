// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, ref } from 'vue'
import MarkdownContent from './MarkdownContent.vue'
import { renderMarkdown } from '@/composables/useMarkdown'
import { clearMarkdownRenderCache } from '@/composables/markdownRenderCache'

const { hydrateMermaid, openURL, openChatWebLink, isLoginAuthorizationURL, toast } = vi.hoisted(() => ({
  hydrateMermaid: vi.fn(),
  openURL: vi.fn(),
  openChatWebLink: vi.fn(),
  isLoginAuthorizationURL: vi.fn(),
  toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn(), info: vi.fn() },
}))
vi.mock('@/composables/mermaid', () => ({ hydrateMermaid }))
vi.mock('@/api', () => ({ Browser: { OpenURL: openURL } }))
vi.mock('@/composables/chatWebLinks', () => ({ openChatWebLink, isLoginAuthorizationURL }))
vi.mock('naive-ui', () => ({ useMessage: () => toast }))
vi.mock('@/composables/useMarkdown', () => ({ renderMarkdown: vi.fn() }))

let app: ReturnType<typeof createApp> | undefined
const clipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, 'clipboard')

beforeEach(() => {
  clearMarkdownRenderCache()
  vi.useFakeTimers()
  hydrateMermaid.mockReset()
  openURL.mockReset().mockResolvedValue(undefined)
  openChatWebLink.mockReset().mockResolvedValue('workspace')
  isLoginAuthorizationURL.mockReset().mockReturnValue(false)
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

async function mount(
  source = 'diagram',
  sourceType: 'chat' | 'file' = 'chat',
  onLinkClick?: (href: string) => void,
  linkTarget: 'system' | 'workspace' = 'system',
) {
  const host = document.createElement('div')
  document.body.append(host)
  app = createApp({
    setup: () => () => h(MarkdownContent, {
      source,
      sourceType,
      linkTarget,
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

  it('默认聊天外链交给系统浏览器且不触发主页面导航', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="https://github.com/walle">GitHub</a></p>')
    const host = await mount('link')
    const event = click(host.querySelector('a')!)

    expect(event.defaultPrevented).toBe(true)
    expect(openURL).toHaveBeenCalledExactlyOnceWith('https://github.com/walle')
    expect(openChatWebLink).not.toHaveBeenCalled()
  })

  it('文件中键外链同样交给系统浏览器', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="//example.com/docs">文档</a></p>')
    const host = await mount('link')
    const event = click(host.querySelector('a')!, 'auxclick', 1)

    expect(event.defaultPrevented).toBe(true)
    expect(openURL).toHaveBeenCalledExactlyOnceWith('https://example.com/docs')
  })

  it('聊天正文外链默认交给右侧受管浏览器', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="https://example.com/docs">文档</a></p>')
    const host = await mount('link', 'chat', undefined, 'workspace')
    const event = click(host.querySelector('a')!)

    expect(event.defaultPrevented).toBe(true)
    expect(openChatWebLink).toHaveBeenCalledExactlyOnceWith('https://example.com/docs')
    expect(openURL).not.toHaveBeenCalled()
  })

  it('聊天正文中键外链同样打开右侧标签页', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="https://example.com/docs">文档</a></p>')
    const host = await mount('link', 'chat', undefined, 'workspace')
    const event = click(host.querySelector('a')!, 'auxclick', 1)

    expect(event.defaultPrevented).toBe(true)
    expect(openChatWebLink).toHaveBeenCalledExactlyOnceWith('https://example.com/docs')
    expect(openURL).not.toHaveBeenCalled()
  })

  it('聊天链接右键同时保留右侧打开与系统浏览器打开', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="https://example.com">示例</a></p>')
    const host = await mount('link', 'chat', undefined, 'workspace')
    const event = new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 40, clientY: 50 })
    host.querySelector('a')!.dispatchEvent(event)
    await nextTick()

    const menu = document.querySelector<HTMLElement>('[aria-label="链接操作"]')!
    const items = Array.from(menu.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'))
    expect(items.some(item => item.textContent?.includes('在右侧打开'))).toBe(true)
    const system = items.find(item => item.textContent?.includes('在系统浏览器打开'))!
    system.click()
    await Promise.resolve()

    expect(openURL).toHaveBeenCalledExactlyOnceWith('https://example.com/')
    expect(openChatWebLink).not.toHaveBeenCalled()
  })

  it('授权链接的右键菜单只保留系统浏览器打开', async () => {
    isLoginAuthorizationURL.mockReturnValue(true)
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="https://auth.openai.com/oauth/authorize">授权</a></p>')
    const host = await mount('link', 'chat', undefined, 'workspace')
    host.querySelector('a')!.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }))
    await nextTick()

    const menu = document.querySelector<HTMLElement>('[aria-label="链接操作"]')!
    expect(menu.textContent).not.toContain('在右侧打开')
    expect(menu.textContent).toContain('在系统浏览器打开')
  })

  it('危险协议被阻止且不调用任何打开能力', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<p><a href="javascript:alert(1)">危险链接</a></p>')
    const host = await mount('link', 'chat', undefined, 'workspace')
    const event = click(host.querySelector('a')!)

    expect(event.defaultPrevented).toBe(true)
    expect(openURL).not.toHaveBeenCalled()
    expect(openChatWebLink).not.toHaveBeenCalled()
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
    const host = await mount('link', 'chat', undefined, 'workspace')
    const heading = host.querySelector('h2')!
    heading.scrollIntoView = vi.fn()
    const event = click(host.querySelector('a')!)

    expect(event.defaultPrevented).toBe(true)
    expect(heading.scrollIntoView).toHaveBeenCalledWith({ block: 'start' })
    expect(openURL).not.toHaveBeenCalled()
    expect(openChatWebLink).not.toHaveBeenCalled()
  })

  it('聊天章节链接的右键菜单仍执行当前内容跳转', async () => {
    vi.mocked(renderMarkdown).mockReturnValue('<h2 id="usage">Usage</h2><p><a href="#usage">查看用法</a></p>')
    const host = await mount('link', 'chat', undefined, 'workspace')
    const heading = host.querySelector('h2')!
    heading.scrollIntoView = vi.fn()
    host.querySelector('a')!.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }))
    await nextTick()

    const menu = document.querySelector<HTMLElement>('[aria-label="链接操作"]')!
    const open = Array.from(menu.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'))
      .find(item => item.textContent?.includes('打开链接'))!
    open.click()
    expect(heading.scrollIntoView).toHaveBeenCalledWith({ block: 'start' })
    expect(openURL).not.toHaveBeenCalled()
    expect(openChatWebLink).not.toHaveBeenCalled()
  })

  it('默认右键链接提供打开与复制菜单而不是 WebView 默认导航', async () => {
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
