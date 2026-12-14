import { describe, expect, it } from 'vitest'

const modeModule = await import('./useComposerActionMode').catch(() => null)

function createMode() {
  return modeModule?.useComposerActionMode()
}

describe('composer action mode', () => {
  it('presents plan as an input mode chip', () => {
    const mode = createMode()
    mode?.select('plan')

    expect(mode?.chip.value).toMatchObject({ key: 'plan', label: '计划', icon: 'file-text', placeholder: '描述要交付的结果，Enter 生成只读计划' })
    expect(mode?.planAction.value).toBe(true)
    expect(mode?.goalAction.value).toBe(false)
  })

  it('switches between plan and goal without overlapping modes', () => {
    const mode = createMode()
    mode?.select('plan')
    mode?.select('goal')

    expect(mode?.chip.value).toMatchObject({ key: 'goal', label: '目标', icon: 'target', placeholder: '描述要达成的目标，Enter 直接创建并执行' })
    expect(mode?.planAction.value).toBe(false)
    expect(mode?.goalAction.value).toBe(true)
  })

  it('dismisses the active mode chip', () => {
    const mode = createMode()
    mode?.select('goal')
    mode?.clear()

    expect(mode?.chip.value).toBeNull()
    expect(mode?.planAction.value).toBe(false)
    expect(mode?.goalAction.value).toBe(false)
  })

  it('keeps one request id for the selected goal and clears it on exit', () => {
    const mode = createMode()
    mode?.select('goal')
    const first = mode?.requestId.value
    expect(first).toMatch(/^[0-9a-f-]{36}$/)
    mode?.select('goal')
    expect(mode?.requestId.value).toBe(first)
    mode?.clear()
    expect(mode?.requestId.value).toBeNull()
  })

  it('预选当前模型，退出对比后清空多选并恢复普通模式', () => {
    const mode = createMode()!
    mode.select('goal')
    mode.select('compare', 'p::a')
    expect(mode.chip.value).toMatchObject({ key: 'compare', label: '对比模式', icon: 'columns' })
    expect(mode.requestId.value).toBeNull()
    expect(mode.compareMode.value).toBe(true)
    expect(mode.compareModels.value).toEqual(['p::a'])
    mode.compareModels.value.push('p::b')
    mode.clear()
    expect(mode.chip.value).toBeNull()
    expect(mode.compareMode.value).toBe(false)
    expect(mode.compareModels.value).toEqual([])
    mode.select('compare', 'p::c')
    expect(mode.compareModels.value).toEqual(['p::c'])
  })
})
