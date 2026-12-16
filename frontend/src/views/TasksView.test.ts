import { describe, expect, it } from 'vitest'
import tasksSource from './TasksView.vue?raw'

describe('自动化页面文案', () => {
  it('页头与空状态不重复解释任务规则', () => {
    expect(tasksSource).toContain('description="按周期、指定时间或系统空闲自动执行任务。"')
    expect(tasksSource).toContain("'支持定时、一次性和闲时触发。'")
    expect(tasksSource).not.toContain('定时任务按设定周期执行')
    expect(tasksSource).not.toContain('定时任务如')
  })

  it('类型说明纵向排列并保持简洁', () => {
    expect(tasksSource).toContain('class="type-field"')
    expect(tasksSource).toContain('系统空闲 5 分钟后执行（仅 Windows）')
    expect(tasksSource).not.toContain('电脑空闲满 5 分钟后执行一次，仅支持 Windows')
  })
})
