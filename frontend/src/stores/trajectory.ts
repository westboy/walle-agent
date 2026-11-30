import { defineStore } from 'pinia'
import { ref } from 'vue'
import { TrajectoryService, type RunEventDTO } from '@/api'

/* Trajectory Store：运行轨迹回放（T2 落盘数据的查询层）。 */
export const useTrajectoryStore = defineStore('trajectory', () => {
  const runIds = ref<string[]>([])
  const events = ref<RunEventDTO[]>([])
  const currentRunId = ref<string | null>(null)
  const enabled = ref(true)

  async function loadRunIds() {
    runIds.value = await TrajectoryService.ListRunIDs(50)
  }

  async function loadRun(runId: string) {
    currentRunId.value = runId
    events.value = await TrajectoryService.GetRunEvents(runId)
  }

  async function loadEnabled() {
    enabled.value = await TrajectoryService.Enabled()
  }

  async function setEnabled(v: boolean) {
    await TrajectoryService.SetEnabled(v)
    enabled.value = v
  }

  return { runIds, events, currentRunId, enabled, loadRunIds, loadRun, loadEnabled, setEnabled }
})
