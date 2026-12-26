import { defineStore } from 'pinia'
import { ref } from 'vue'
import { TaskService, type TaskDTO } from '@/api'

/* Task Store：任务中心（后台/cron/闲时/一次性任务）。 */
export const useTaskStore = defineStore('task', () => {
  const tasks = ref<TaskDTO[]>([])
  const loaded = ref(false)
  let currentFilter = ''
  let loadSequence = 0

  async function load(typeFilter = currentFilter) {
    currentFilter = typeFilter
    const sequence = ++loadSequence
    const rows = await TaskService.ListTasks(typeFilter)
    if (sequence !== loadSequence) return
    tasks.value = rows
    loaded.value = true
  }

  async function cancel(taskId: string) {
    await TaskService.CancelTask(taskId)
    await load()
  }

  async function remove(taskId: string) {
    await TaskService.DeleteTask(taskId)
    await load()
  }

  async function createCron(conversationId: string, prompt: string, cronExpr: string, presetId: string) {
    await TaskService.CreateCronTask(conversationId, prompt, cronExpr, presetId)
    await load()
  }

  async function createOnce(conversationId: string, prompt: string, runAtISO: string, presetId: string) {
    await TaskService.CreateOnceTask(conversationId, prompt, runAtISO, presetId)
    await load()
  }

  async function createIdle(conversationId: string, prompt: string, presetId: string) {
    await TaskService.CreateIdleTask(conversationId, prompt, presetId)
    await load()
  }

  // task_notify 事件入口：刷新 + 返回通知内容（供 UI toast）
  function applyNotify(payload: any): { title: string; body: string } {
    const status = typeof payload?.status === 'string' ? payload.status : ''
    const titles: Record<string, string> = {
      done: '任务完成',
      error: '任务执行失败',
      failed: '任务执行失败',
      cancelled: '任务已取消',
      interrupted: '任务已中断',
    }
    const title = titles[status] ?? '任务状态更新'
    void load()
    const summary = typeof payload?.summary === 'string' ? payload.summary.trim() : ''
    return { title, body: summary || '请打开任务来源查看详情。' }
  }

  return { tasks, loaded, load, cancel, remove, createCron, createOnce, createIdle, applyNotify }
})
