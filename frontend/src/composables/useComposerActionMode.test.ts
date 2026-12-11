import { describe, expect, it } from 'vitest'

const modeModule = await import('./useComposerActionMode').catch(() => null)

function createMode() {
  return modeModule?.useComposerActionMode()
}

describe('composer action mode', () => {
  it('presents plan as an input mode chip', () => {
    const mode = createMode()
    mode?.select('plan')

    expect(mode?.chip.value).toEqual({ key: 'plan', label: '计划', icon: 'file-text' })
    expect(mode?.planAction.value).toBe(true)
    expect(mode?.goalAction.value).toBe(false)
  })

  it('switches between plan and goal without overlapping modes', () => {
    const mode = createMode()
    mode?.select('plan')
    mode?.select('goal')

    expect(mode?.chip.value).toEqual({ key: 'goal', label: '目标', icon: 'target' })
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
})
