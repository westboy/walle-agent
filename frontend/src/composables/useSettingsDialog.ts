/* useSettingsDialog：设置弹窗的模块级共享状态。
 * 侧栏齿轮、空态引导等处均可 open(category) 唤起；弹窗挂在 App.vue 根下，
 * 保证任何路由/页面都能打开（与 useTheme 同一模式）。 */
import { ref } from 'vue'

export type SettingsCategory =
  | 'general'
  | 'provider'
  | 'behavior'
  | 'skills'
  | 'plugins'
  | 'mcp'
  | 'knowledge'
  | 'im'
  | 'usage'
  | 'memory'
  | 'presets'
  | 'trajectory'

const visible = ref(false)
const category = ref<SettingsCategory>('general')

function open(cat: SettingsCategory = 'general') {
  category.value = cat
  visible.value = true
}

function close() {
  visible.value = false
}

export function useSettingsDialog() {
  return { visible, category, open, close }
}
