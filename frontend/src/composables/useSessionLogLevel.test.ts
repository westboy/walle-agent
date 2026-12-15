import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useSessionLogLevel } from './useSessionLogLevel'

const api = vi.hoisted(() => ({ GetLogLevel: vi.fn(), SetLogLevel: vi.fn() }))
vi.mock('@/api', () => ({ TrajectoryService: api }))

describe('本次运行的日志级别', () => {
  beforeEach(() => vi.resetAllMocks())

  it('使用启动级别，保存期间阻止重复提交，后端确认后才更新', async () => {
    api.GetLogLevel.mockResolvedValue('warn')
    const state = useSessionLogLevel()
    await state.load()
    expect(state.level.value).toBe('warn')
    const pending = state.change('debug')
    expect(state.busy.value).toBe(true)
    expect(state.level.value).toBe('warn')
    await state.change('error')
    await pending
    expect(api.SetLogLevel).toHaveBeenCalledExactlyOnceWith('debug')
    expect(state.level.value).toBe('debug')
    expect(state.busy.value).toBe(false)
  })

  it('读取失败允许重试，切换失败保留实际级别且不显示原始异常', async () => {
    api.GetLogLevel.mockRejectedValueOnce(new Error('private')).mockResolvedValue('info')
    api.SetLogLevel.mockRejectedValue(new Error('private'))
    const state = useSessionLogLevel()
    await state.load()
    expect(state.level.value).toBeNull()
    expect(state.error.value).toContain('读取')
    await state.load()
    expect(state.error.value).toBe('')
    await state.change('warn')
    expect(state.level.value).toBe('info')
    expect(state.error.value).toContain('切换')
    expect(state.error.value).not.toContain('private')
  })
})
