import { describe, expect, it } from 'vitest'
import type { ProviderDTO } from '@/api'
import { runModelLabel, runSourceLabel } from './runPresentation'

const providers = [{
  id: 'provider-a', name: '示例 Provider', models: [{ id: 'model-a', name: '示例模型' }],
}] as ProviderDTO[]

describe('Run 来源与模型展示', () => {
  it('使用持久模型 ID，并补充当前 Provider 元数据', () => {
    expect(runModelLabel({ modelRef: 'provider-a::model-a', modelId: 'model-a' }, providers))
      .toBe('示例 Provider · 示例模型（model-a）')
    expect(runModelLabel({ modelRef: 'provider-a::model-a' }, providers))
      .toBe('示例 Provider · 示例模型（model-a）')
  })

  it('Provider 或模型元数据缺失时只显示已知模型标识', () => {
    expect(runModelLabel({ modelRef: 'missing::model-b', modelId: 'model-b' }, providers)).toBe('model-b')
    expect(runModelLabel({ modelRef: 'provider-a::unknown', modelId: 'unknown' }, providers))
      .toBe('示例 Provider · unknown')
    expect(runModelLabel({}, providers)).toBe('')
  })

  it('将持久来源映射为中文，未知来源保持原值', () => {
    expect(runSourceLabel('goal')).toBe('目标')
    expect(runSourceLabel('task')).toBe('自动化')
    expect(runSourceLabel('future_source')).toBe('future_source')
  })
})
