import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useConfigStore } from './config'

const api = vi.hoisted(() => ({
  GetModelCatalog: vi.fn(), ListProviders: vi.fn(), ListProviderTemplates: vi.fn(), GetSetting: vi.fn(), SetSetting: vi.fn(),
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

  it('AI 标题默认关闭，保存后可恢复，保存失败不改变状态', async () => {
    const config = useConfigStore()
    await config.load()
    expect(config.aiTitle).toBe(false)
    await config.setAITitle(true)
    expect(api.SetSetting).toHaveBeenCalledWith('chat.aiTitle', 'true')
    api.GetSetting.mockImplementation((key: string) => key === 'chat.aiTitle' ? 'true' : '')
    await config.load()
    expect(config.aiTitle).toBe(true)
    api.SetSetting.mockRejectedValueOnce(new Error('write failed'))
    await expect(config.setAITitle(false)).rejects.toThrow('write failed')
    expect(config.aiTitle).toBe(true)
  })

  it('对话字号默认标准，归一化未知值，保存失败不改变偏好', async () => {
    const config = useConfigStore()
    await config.load()
    expect(config.chatFontSize).toBe('standard')
    await config.setChatFontSize('large')
    expect(api.SetSetting).toHaveBeenCalledWith('ui.chatFontSize', 'large')
    expect(config.chatFontSize).toBe('large')
    api.GetSetting.mockImplementation((key: string) => key === 'ui.chatFontSize' ? 'large' : '')
    await config.load()
    expect(config.chatFontSize).toBe('large')
    api.GetSetting.mockImplementation((key: string) => key === 'ui.chatFontSize' ? 'unknown' : '')
    await config.load()
    expect(config.chatFontSize).toBe('standard')
    api.SetSetting.mockRejectedValueOnce(new Error('write failed'))
    await expect(config.setChatFontSize('large')).rejects.toThrow('write failed')
    expect(config.chatFontSize).toBe('standard')
  })

  it('执行过程默认折叠，显式展开偏好仍可恢复', async () => {
    const config = useConfigStore()
    expect(config.executionCollapseMode).toBe('collapsed')
    api.GetSetting.mockResolvedValue('')
    await config.load()
    expect(config.executionCollapseMode).toBe('collapsed')

    api.GetSetting.mockImplementation((key: string) => key === 'ui.executionCollapseMode' ? 'expanded' : '')
    await config.load()
    expect(config.executionCollapseMode).toBe('expanded')

    api.GetSetting.mockImplementation((key: string) => key === 'ui.executionCollapseMode' ? 'unknown' : '')
    await config.load()
    expect(config.executionCollapseMode).toBe('collapsed')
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

  it('聊天与嵌入模型分流，旧版未分类模型仅兼容当前嵌入引用', async () => {
    const config = useConfigStore()
    api.ListProviders.mockResolvedValueOnce([{
      id: 'a', enabled: true, name: '示例', models: [
        { id: 'embed', type: 'embedding' },
        { id: 'chat', type: 'chat' },
        { id: 'legacy' },
      ],
    }])
    await config.load()
    expect(config.defaultModelRef).toBe('a::chat')
    expect(config.availableModels().map(model => model.ref)).toEqual(['a::chat', 'a::legacy'])
    expect(config.availableEmbeddingModels().map(model => model.ref)).toEqual(['a::embed'])
    expect(config.availableEmbeddingModels('a::legacy').map(model => model.ref)).toEqual(['a::embed', 'a::legacy'])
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
