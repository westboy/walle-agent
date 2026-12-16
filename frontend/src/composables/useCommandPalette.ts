/* useCommandPalette：命令面板的模块级共享状态。
 * Ctrl/Cmd+K 全局唤起（App.vue 挂监听）；侧栏搜索按钮同样走 open()。
 * 面板内可执行的动作经回调注册，避免面板反向依赖各 store 的装配细节。 */
import { ref } from 'vue'

export interface PaletteAction {
  id: string
  label: string
  hint?: string
  keywords?: string
  group: string
  icon?: string
  run: () => void
}

const visible = ref(false)

function open() {
  visible.value = true
}

function close() {
  visible.value = false
}

function toggle() {
  visible.value = !visible.value
}

export function useCommandPalette() {
  return { visible, open, close, toggle }
}
