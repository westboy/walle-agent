import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { TaskService } from '@/api'
import { useTaskStore } from './task'

vi.mock('@/api', () => ({
  TaskService: {
    ListTasks: vi.fn().mockResolvedValue([]),
  },
}))

describe('task store task_notify 通知文案', () => {
  let pinia: Pinia

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    vi.mocked(TaskService.ListTasks).mockClear()
  })

  afterEach(() => disposePinia(pinia))

  it('done、error、cancelled、interrupted 映射为中文标题而不拼英文枚举', () => {
    const store = useTaskStore()
    expect(store.applyNotify({ status: 'done', summary: '日报已生成' })).toEqual({ title: '任务完成', body: '日报已生成' })
    expect(store.applyNotify({ status: 'error', summary: '模型鉴权失败' }).title).toBe('任务执行失败')
    expect(store.applyNotify({ status: 'cancelled' }).title).toBe('任务已取消')
    expect(store.applyNotify({ status: 'interrupted' }).title).toBe('任务已中断')
    expect(store.applyNotify({ status: 'error' })).toEqual({ title: '任务执行失败', body: '请打开任务来源查看详情。' })
  })

  it('未知或缺失状态与空摘要都给中文兜底，绝不出现「任务error」或空白正文', () => {
    const store = useTaskStore()
    const unknown = store.applyNotify({ status: 'weird_code', summary: 123 })
    expect(unknown.title).toBe('任务状态更新')
    expect(unknown.body).toBe('请打开任务来源查看详情。')
    expect(store.applyNotify(null).title).toBe('任务状态更新')
    expect(store.applyNotify({ status: '' }).title).toBe('任务状态更新')
  })
})
