// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import type { ProviderDTO } from '@/api'
import CodexAccountPanel from './CodexAccountPanel.vue'

const api = vi.hoisted(() => ({
  BeginCodexLogin: vi.fn(),
  GetCodexLogin: vi.fn(),
  CancelCodexLogin: vi.fn(),
  RefreshCodexModels: vi.fn(),
  RevokeCodexLogin: vi.fn(),
  DeleteProvider: vi.fn(),
}))

vi.mock('@/api', () => ({
  ProviderAuthService: {
    BeginCodexLogin: api.BeginCodexLogin,
    GetCodexLogin: api.GetCodexLogin,
    CancelCodexLogin: api.CancelCodexLogin,
    RefreshCodexModels: api.RefreshCodexModels,
    RevokeCodexLogin: api.RevokeCodexLogin,
  },
  ConfigService: { DeleteProvider: api.DeleteProvider },
}))

let app: App | undefined
let host: HTMLDivElement

function mountPanel(accounts: ProviderDTO[] = [], changed = vi.fn()) {
  app = createApp({ render: () => h(CodexAccountPanel, { accounts, onChanged: changed }) })
  app.component('NButton', {
    props: ['loading'],
    setup(_, { attrs, slots }) {
      return () => h('button', attrs, slots.default?.())
    },
  })
  app.component('NTag', { setup(_, { slots }) { return () => h('span', slots.default?.()) } })
  app.component('NInput', {
    props: ['value'],
    setup(props) { return () => h('input', { value: props.value, readonly: true }) },
  })
  app.mount(host)
  return changed
}

async function flush() {
  await Promise.resolve()
  await nextTick()
  await Promise.resolve()
  await nextTick()
}

function codexAccount(): ProviderDTO {
  return {
    id: 'codex', name: 'ChatGPT', type: 'openai-codex', baseUrl: 'https://chatgpt.com/backend-api/codex',
    enabled: true, hasKey: false, hasCredential: true, authKind: 'openai-codex-oauth', authStatus: 'ready',
    accountId: 'account-1', accountLabel: 'dev@example.com', billingKind: 'subscription', planType: 'plus', isLocal: false,
    models: [{ id: 'gpt-test', name: 'GPT Test', contextWindow: 128000, capabilities: [] }],
  }
}

describe('Codex 账户设置', () => {
  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
    vi.clearAllMocks()
    api.BeginCodexLogin.mockReset()
    api.GetCodexLogin.mockReset()
    api.RefreshCodexModels.mockReset()
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    host.remove()
    vi.useRealTimers()
  })

  it('提供独立的账户登录入口并说明实验性边界', async () => {
    mountPanel()
    await nextTick()
    expect(host.textContent).toContain('Codex 账户')
    expect(host.textContent).toContain('实验性')
    expect(host.textContent).toContain('登录 ChatGPT')
    expect(host.textContent).toContain('无需 API Key')
    expect(host.textContent).toContain('非官方客户端，协议可能变化')
  })

  it('展示账号、套餐和模型数量', async () => {
    mountPanel([codexAccount()])
    await nextTick()
    expect(host.textContent).toContain('dev@example.com')
    expect(host.textContent).toContain('Plus')
    expect(host.textContent).toContain('1 个模型')
    expect(host.textContent).toContain('刷新模型')
    expect(host.textContent).toContain('退出登录')
  })

  it('轮询登录 attempt，成功后通知父级刷新供应商', async () => {
    api.BeginCodexLogin.mockResolvedValue({ attemptId: 'attempt-1', authUrl: 'https://auth.example.com/authorize', status: 'authenticating', expiresAt: '2026-12-29T12:00:00Z' })
    api.GetCodexLogin.mockResolvedValue({ attemptId: 'attempt-1', status: 'ready' })
    const changed = mountPanel()
    await nextTick()
    const loginButton = [...host.querySelectorAll('button')].find(button => button.textContent?.includes('登录 ChatGPT'))
    loginButton?.click()
    await flush()
    expect(api.BeginCodexLogin).toHaveBeenCalledWith('')
    expect(api.GetCodexLogin).toHaveBeenCalledWith('attempt-1')
    expect(changed).toHaveBeenCalledTimes(1)
    expect(host.textContent).toContain('登录成功，模型已同步')
  })

  it.each(['failed', 'cancelled'])('首次登录进入 %s 后仍可重新发起', async (status) => {
    api.BeginCodexLogin.mockResolvedValue({ attemptId: 'attempt-1', status: 'authenticating' })
    api.GetCodexLogin.mockResolvedValue({ attemptId: 'attempt-1', status, message: '登录未完成，请重试。' })
    const changed = mountPanel()
    await nextTick()
    host.querySelector<HTMLButtonElement>('button')?.click()
    await flush()
    expect(host.textContent).toContain('登录未完成，请重试。')
    expect(host.textContent).toContain('登录 ChatGPT')
    expect(changed).toHaveBeenCalledTimes(1)
    host.querySelector<HTMLButtonElement>('button')?.click()
    await flush()
    expect(api.BeginCodexLogin).toHaveBeenCalledTimes(2)
  })

  it('后台轮询短暂失败时静默重试并读取成功终态', async () => {
    vi.useFakeTimers()
    api.BeginCodexLogin.mockResolvedValue({ attemptId: 'attempt-1', status: 'authenticating' })
    api.GetCodexLogin.mockRejectedValueOnce(new Error('sql: database is locked')).mockResolvedValue({ attemptId: 'attempt-1', status: 'ready' })
    const changed = mountPanel()
    await nextTick()
    host.querySelector<HTMLButtonElement>('button')?.click()
    await flush()
    expect(host.querySelector('[role="alert"]')).toBeNull()
    await vi.advanceTimersByTimeAsync(500)
    await flush()
    expect(api.GetCodexLogin).toHaveBeenCalledTimes(2)
    expect(changed).toHaveBeenCalledTimes(1)
    expect(host.textContent).toContain('登录成功')
  })

  it('主动操作不会把底层存储错误展示到页面', async () => {
    api.RefreshCodexModels.mockRejectedValue(new Error('保存模型失败: sql: database is locked'))
    mountPanel([codexAccount()])
    await nextTick()
    const refresh = [...host.querySelectorAll('button')].find(button => button.textContent?.includes('刷新模型'))
    refresh?.click()
    await flush()
    expect(host.textContent).toContain('模型列表同步失败，请稍后重试。')
    expect(host.textContent).not.toContain('database')
    expect(host.textContent).not.toContain('sql:')
  })

  it('取消后的迟到轮询不会恢复已关闭的登录面板', async () => {
    let resolvePoll!: (value: { attemptId: string; status: string }) => void
    api.BeginCodexLogin.mockResolvedValue({ attemptId: 'attempt-1', status: 'authenticating' })
    api.GetCodexLogin.mockImplementation(() => new Promise(resolve => { resolvePoll = resolve }))
    api.CancelCodexLogin.mockResolvedValue(undefined)
    const changed = mountPanel()
    await nextTick()
    host.querySelector<HTMLButtonElement>('button')?.click()
    await flush()
    const cancel = [...host.querySelectorAll('button')].find(button => button.textContent === '取消')
    cancel?.click()
    await flush()
    resolvePoll({ attemptId: 'attempt-1', status: 'ready' })
    await flush()
    expect(changed).toHaveBeenCalledTimes(1)
    expect(host.textContent).not.toContain('登录成功')
    expect(host.textContent).toContain('登录 ChatGPT')
  })
})
