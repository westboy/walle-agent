import { ref } from 'vue'
import { TrajectoryService } from '@/api'

// 运行时级别由后端实例持有，打开设置时读取，不写入持久设置。
export function useSessionLogLevel() {
  const level = ref<string | null>(null)
  const busy = ref(false)
  const error = ref('')

  async function load() {
    if (busy.value) return
    busy.value = true
    error.value = ''
    try {
      level.value = await TrajectoryService.GetLogLevel()
    } catch {
      error.value = '读取日志级别失败'
    } finally {
      busy.value = false
    }
  }

  async function change(next: string) {
    if (busy.value || !level.value || level.value === next) return
    busy.value = true
    error.value = ''
    try {
      await TrajectoryService.SetLogLevel(next)
      level.value = next
    } catch {
      error.value = '切换失败，已保留原日志级别'
    } finally {
      busy.value = false
    }
  }

  return { level, busy, error, load, change }
}
