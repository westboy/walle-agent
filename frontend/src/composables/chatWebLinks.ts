import { Browser } from '@/api'
import { classifyMarkdownLink } from './markdownLinks'
import { useBrowserStore } from '@/stores/browser'
import { useWorkspaceStore } from '@/stores/workspace'

export type ChatWebLinkResult = 'workspace' | 'system' | 'blocked'

const AUTHORIZATION_PATH = /(?:^|\/)(?:oauth2?|authorize|auth|login|sso)(?:\/|$)/i

/** 登录授权需要用户既有浏览器会话，保守识别后固定走系统浏览器。 */
export function isLoginAuthorizationURL(rawURL: string): boolean {
  try {
    const url = new URL(rawURL)
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return false
    const host = url.hostname.toLowerCase()
    const path = url.pathname.toLowerCase()
    const params = url.searchParams
    if (host === 'auth.openai.com' && path.includes('/oauth/')) return true
    if (params.has('SAMLRequest') || params.has('SAMLResponse')) return true
    if (params.has('response_type') && (params.has('client_id') || params.has('redirect_uri'))) return true
    if (params.has('client_id') && params.has('redirect_uri') && AUTHORIZATION_PATH.test(path)) return true
    if (host === 'github.com' && (path === '/login/device' || path === '/login/oauth/authorize')) return true
    return false
  } catch {
    return false
  }
}

/** 聊天网页链接默认进入右侧受管浏览器；授权链接与启动失败保留系统浏览器出口。 */
export async function openChatWebLink(rawURL: string): Promise<ChatWebLinkResult> {
  const target = classifyMarkdownLink(rawURL)
  if (target.kind !== 'external' || !target.url) return 'blocked'
  if (isLoginAuthorizationURL(target.url)) {
    await Browser.OpenURL(target.url)
    return 'system'
  }

  useWorkspaceStore().openBrowser()
  const browserStore = useBrowserStore()
  const opened = await browserStore.openOrReuseURL(target.url)
  if (opened || browserStore.running) return 'workspace'

  await Browser.OpenURL(target.url)
  return 'system'
}
