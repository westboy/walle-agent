import { describe, expect, it } from 'vitest'
import type { ModelMeta, ProviderDTO } from '@/api'
import { accountModels, catalogMatch, draftModel, effortLabel, groupModels, importModels, saveModels } from './modelCatalog'

const step: ModelMeta = {
  id: 'step-5-preview', name: 'Step 5 Preview', contextWindow: 1_000_000, outputTokenLimit: 65536,
  capabilities: ['tools', 'vision', 'reasoning'], reasoningEfforts: ['low', 'medium', 'high'],
}
const account: ProviderDTO = { id: 'cn', name: 'Step', type: 'openai-compatible', enabled: true, hasKey: true,
  isLocal: false, baseUrl: 'https://api.stepfun.com/step_plan/v1', models: [step] }

describe('模型目录与本地账号', () => {
  it('按完整端点匹配套餐，代理地址不自动套用同名模型的元数据', () => {
    const list = [{id: 'step', baseUrl: 'https://api.stepfun.com/v1'}, {id: 'plan', baseUrl: account.baseUrl}]
    expect(catalogMatch(list, account.baseUrl + '/')).toBe('plan')
    expect(catalogMatch(list, 'https://api.stepfun.com/proxy/v1')).toBeUndefined()
    expect(catalogMatch([...list, {id: 'other-plan', baseUrl: account.baseUrl}], account.baseUrl)).toBeUndefined()
  })
  it('只合并所选模型，保留别名、仍可用的默认档位和未声明的输入上限', () => {
    const before = draftModel({ ...step, name: '常用', contextWindow: 100, inputTokenLimit: 90, reasoningEffort: 'high' })
    const other = draftModel({ ...step, id: 'custom' })
    const next = importModels([before, other], [step, { ...step, id: 'new' }])
    expect(next.map(m => m.id)).toEqual([step.id, 'custom', 'new'])
    expect(next[0]).toMatchObject({ name: '常用', contextWindow: 1_000_000, inputTokenLimit: 90, reasoningEffort: 'high' })
    expect(before.contextWindow).toBe(100)
    expect(next[2].inputTokenLimit).toBeNull()
    expect(saveModels(next)[2].inputTokenLimit).toBe(0)
    expect(importModels(next, [{...step, reasoningEfforts:['low']}])[0].reasoningEffort).toBe('')
  })
  it('编辑不会改动模板，模型 ID 不允许在同一账号重复', () => {
    const draft = draftModel(step)
    draft.reasoningEfforts.push('max')
    expect(step.reasoningEfforts).not.toContain('max')
    expect(() => saveModels([draft, {...draft, id:' ' + step.id}])).toThrow('重复')
  })
  it('同名账号和同名模型按标识分组，支持搜索 ID、显示名和供应商名', () => {
    const rows = accountModels([account, {...account,id:'second'}, {...account,id:'off',enabled:false}])
    expect(groupModels(rows, 'STEP-5').map(g => g.models[0].ref)).toEqual(['cn::step-5-preview','second::step-5-preview'])
    expect(groupModels(rows,' preview ')).toHaveLength(2)
    expect(groupModels(rows,'step')).toHaveLength(2)
    expect(groupModels(rows,'missing')).toEqual([])
    expect(effortLabel('xhigh')).toBe('极高')
    expect(effortLabel('max')).toBe('最高')
    expect(effortLabel('none')).not.toBe(effortLabel(''))
  })
})
