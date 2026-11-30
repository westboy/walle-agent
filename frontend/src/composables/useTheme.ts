/* useTheme：主题模式（跟随系统 / 浅色 / 暗色，localStorage 持久化 + 手动切换）。
 * mode 为模块级共享状态：App.vue（naive-ui 主题提供）、ConversationSidebar（切换）、
 * SettingsGeneral（外观设置）必须拿到同一份状态。
 * effective 为最终生效值（system 时解出系统偏好），data-theme 属性与 naive 主题都以它为准。 */
import { computed, ref, watch } from 'vue'

export type ThemeMode = 'light' | 'dark' | 'system'

const mode = ref<ThemeMode>((localStorage.getItem('walle:theme') as ThemeMode) ?? 'system')

const systemDark = ref(window.matchMedia('(prefers-color-scheme: dark)').matches)
window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', (e) => {
  systemDark.value = e.matches
})

const effective = computed<Exclude<ThemeMode, 'system'>>(() =>
  mode.value === 'system' ? (systemDark.value ? 'dark' : 'light') : mode.value,
)

function apply() {
  document.documentElement.setAttribute('data-theme', effective.value)
  localStorage.setItem('walle:theme', mode.value)
}

// mode 或系统偏好变化时统一应用（immediate 保证首帧前属性就位）
watch([mode, systemDark], apply, { immediate: true })

export function useTheme() {
  function toggle() {
    mode.value = effective.value === 'dark' ? 'light' : 'dark'
  }

  return { mode, effective, toggle }
}
