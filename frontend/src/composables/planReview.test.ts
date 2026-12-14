import { describe, expect, it } from 'vitest'
import { computed, ref } from 'vue'
import type { PlanRunDTO } from '@/api'
import { planNeedsAnswers, usePlanChecks, planChanges, planReview, planSummary } from './planReview'

describe('计划审阅', () => {
  it('将待补充与可选建议分开，忽略空白', () => {
    const review = planReview(JSON.stringify({ questions: [' ', ' 保留旧格式？ '], suggestions: ['默认 JSON'] }))
    expect(review.questions).toEqual(['保留旧格式？'])
    expect(planNeedsAnswers({currentVersion:2, versions:[{version:1,structured:{questions:['旧问题']}}, {version:2,structured:{}}]})).toBe(false)
    expect(planNeedsAnswers({currentVersion:1, versions:[{version:1,structured:review}]})).toBe(true)
    expect(review.suggestions).toEqual(['默认 JSON'])
    expect(planReview({ suggestions: ['默认 JSON'] }).questions).toEqual([])
  })
  it('比较相邻版本，标明新增、移除、顺序及预期变化', () => {
    const a = planReview({ writePaths: ['a', 'b'], steps: [{ title: '读' }, { title: '写' }], validations: [{ id:'v', name:'测试', expected:'1' }] })
    const b = planReview({ writePaths: ['b', 'c'], steps: [{ title: '写' }, { title: '读' }], validations: [{ id:'v', name:'测试', expected:'2' }] })
    const changes = planChanges(a, b).join(' ')
    for (const part of ['移除', 'a', '新增', 'c', '步骤', '测试', '1', '2']) expect(changes).toContain(part)
    expect(planChanges(a,a)).toEqual([])
  })
  it.each([
    [['passed','passed'], '已完成并验证'], [['passed','not_run'], '已实施 · 待验证'],
    [['failed','unknown'], '已实施 · 验证失败'], [['unknown'], '已实施 · 待核验'],
    [['cancelled'], '已实施 · 验证已取消'], [[], '已实施 · 待验证'],
  ] as const)('区分实施结果和验证状态 %j', (states,label) => {
    expect(planSummary(states).label).toBe(label)
  })
})

it('切换版本时丢弃迟到的验证结果，读取失败可重试', async () => {
  const version = ref(1)
  const active = computed(() => ({ id: String(version.value), status: 'done', planVersion: version.value }) as PlanRunDTO)
  const data = (id: string) => ({ planId: 'p', planVersion: Number(id), runId: id, conversationId: 'c', validations: [{itemId: 'v', status: id === '1' ? 'passed' : 'failed'}] })
  let resolve!: (value: ReturnType<typeof data>) => void
  const first = new Promise<ReturnType<typeof data>>(done => { resolve = done })
  let attempts = 0
  const {statuses, error, retry} = usePlanChecks(active, () => 'c', () => 'p', (_,id) => {
    if (id === '1') return first
    if (!attempts++) return Promise.reject(new Error('offline'))
    return Promise.resolve(data(id))
  })
  version.value = 2
  await Promise.resolve()
  expect(error.value).toBe(true)
  retry()
  await Promise.resolve()
  resolve(data('1'))
  await first
  expect(error.value).toBe(false)
  expect(statuses.value.get('v')).toBe('failed')
})
