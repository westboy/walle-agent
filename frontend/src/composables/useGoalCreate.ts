/* useGoalCreate：目标创建弹窗的跨组件触发。
 * Composer 的「设定目标」快捷操作与 GoalPanel 的创建按钮共用同一入口，
 * 经模块级计数触发，避免两者互相持有引用。 */
import { ref } from 'vue'

const openRequest = ref(0)

function requestOpen() {
  openRequest.value++
}

export function useGoalCreate() {
  return { openRequest, requestOpen }
}
