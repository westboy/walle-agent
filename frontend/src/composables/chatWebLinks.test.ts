import { beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  openURL: vi.fn(),
  openBrowser: vi.fn(),
  openOrReuseURL: vi.fn(),
  running: false,
}))

vi.mock('@/api', () => ({ Browser: { OpenURL: mocks.openURL } }))
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => ({ openBrowser: mocks.openBrowser }) }))
vi.mock('@/stores/browser', () => ({
  useBrowserStore: () => ({
    openOrReuseURL: mocks.openOrReuseURL,
    get running() { return mocks.running },
  }),
}))

import { isLoginAuthorizationURL, openChatWebLink } from './chatWebLinks'

describe('chatWebLinks', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.running = false
    mocks.openOrReuseURL.mockResolvedValue(true)
  })

  it('普通聊天外链默认打开右侧受管浏览器', async () => {
    expect(await openChatWebLink('https://example.com/docs')).toBe('workspace')
    expect(mocks.openBrowser).toHaveBeenCalledTimes(1)
    expect(mocks.openOrReuseURL).toHaveBeenCalledExactlyOnceWith('https://example.com/docs')
    expect(mocks.openURL).not.toHaveBeenCalled()
  })

  it('OAuth 与登录授权链接继续使用系统浏览器', async () => {
    const url = 'https://auth.openai.com/oauth/authorize?client_id=walle&response_type=code'
    expect(await openChatWebLink(url)).toBe('system')
    expect(mocks.openURL).toHaveBeenCalledExactlyOnceWith(url)
    expect(mocks.openBrowser).not.toHaveBeenCalled()
    expect(mocks.openOrReuseURL).not.toHaveBeenCalled()
  })

  it('受管浏览器无法启动时回退系统浏览器', async () => {
    mocks.openOrReuseURL.mockResolvedValue(false)
    expect(await openChatWebLink('https://example.com')).toBe('system')
    expect(mocks.openBrowser).toHaveBeenCalledTimes(1)
    expect(mocks.openURL).toHaveBeenCalledExactlyOnceWith('https://example.com/')
  })

  it('浏览器已运行但页面操作失败时保留侧边栏错误而不重复打开', async () => {
    mocks.running = true
    mocks.openOrReuseURL.mockResolvedValue(false)
    expect(await openChatWebLink('https://example.com')).toBe('workspace')
    expect(mocks.openURL).not.toHaveBeenCalled()
  })

  it('非法协议不会进入侧边栏或系统浏览器', async () => {
    expect(await openChatWebLink('javascript:alert(1)')).toBe('blocked')
    expect(mocks.openBrowser).not.toHaveBeenCalled()
    expect(mocks.openOrReuseURL).not.toHaveBeenCalled()
    expect(mocks.openURL).not.toHaveBeenCalled()
  })

  it('识别常见 OAuth、SAML 与设备授权特征', () => {
    expect(isLoginAuthorizationURL('https://example.com/authorize?response_type=code&client_id=walle')).toBe(true)
    expect(isLoginAuthorizationURL('https://example.com/sso?SAMLRequest=abc')).toBe(true)
    expect(isLoginAuthorizationURL('https://github.com/login/device')).toBe(true)
    expect(isLoginAuthorizationURL('https://example.com/docs?client_id=reference')).toBe(false)
  })
})
