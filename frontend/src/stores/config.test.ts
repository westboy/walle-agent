import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useConfigStore } from './config'

const api = vi.hoisted(() => ({
  GetModelCatalog: vi.fn(), ListProviders: vi.fn(), ListProviderTemplates: vi.fn(), GetSetting: vi.fn(),
}))
vi.mock('@/api', () => ({ ConfigService: api }))

const snapshot = { updatedAt: '2026-12-14T00:00:00Z', providers: [{ id: 'online' }] }

describe('供应商和目录隔离', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    setActivePinia(createPinia())
    api.ListProviders.mockResolvedValue([])
    api.ListProviderTemplates.mockResolvedValue([])
  })

  it('启动和切换账号不查目录，停用默认账号后从可用模型重新选择', async () => {
    const config = useConfigStore()
    const account = { id: 'a', enabled: true, name: '示例', models: [{ id: 'm' }] }
    api.ListProviders.mockResolvedValueOnce([account])
    await config.load()
    expect(config.defaultModelRef).toBe('a::m')
    api.ListProviders.mockResolvedValueOnce([{ ...account, enabled: false }, { ...account, id: 'b' }])
    await config.load()
    expect(config.defaultModelRef).toBe('b::m')
    await config.load()
    expect(config.defaultModelRef).toBe('')
    expect(api.GetModelCatalog).not.toHaveBeenCalled()
  })

  it('命中本地快照直接显示，刷新失败仍可浏览旧目录', async () => {
    const config = useConfigStore()
    api.GetModelCatalog.mockResolvedValueOnce(snapshot).mockRejectedValueOnce(new Error('offline'))
    await config.loadCatalog()
    await config.loadCatalog()
    expect(api.GetModelCatalog.mock.calls).toEqual([[false]])
    await expect(config.loadCatalog(true)).rejects.toThrow('offline')
    expect(config.catalog).toEqual(snapshot)
    expect(config.availableModels()).toEqual([])
  })

  it('首次打开没有快照时才拉取，重复打开不重复联网', async () => {
    const config = useConfigStore()
    api.GetModelCatalog.mockResolvedValueOnce({ providers: [] }).mockResolvedValueOnce(snapshot)
    await config.loadCatalog()
    await config.loadCatalog()
    expect(api.GetModelCatalog.mock.calls).toEqual([[false], [true]])
    expect(config.catalog).toEqual(snapshot)
  })
})
