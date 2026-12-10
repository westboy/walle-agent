/* useSidebarSections：共享并记住侧栏一级分区的显示偏好，与项目内部展开状态独立。 */
import { ref, watch } from 'vue'

const storageKey = 'walle:sidebar-sections'

function readSections(): { projectsCollapsed: boolean; dialoguesCollapsed: boolean } {
  try {
    const value = JSON.parse(localStorage.getItem(storageKey) ?? 'null')
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      return {
        projectsCollapsed: value.projectsCollapsed === true,
        dialoguesCollapsed: value.dialoguesCollapsed === true,
      }
    }
  } catch {
    // 本地偏好损坏或存储不可用时，仍应允许访问两个分区。
  }
  return { projectsCollapsed: false, dialoguesCollapsed: false }
}

const savedSections = readSections()
const projectsCollapsed = ref(savedSections.projectsCollapsed)
const dialoguesCollapsed = ref(savedSections.dialoguesCollapsed)

watch([projectsCollapsed, dialoguesCollapsed], ([projects, dialogues]) => {
  try {
    localStorage.setItem(storageKey, JSON.stringify({
      projectsCollapsed: projects,
      dialoguesCollapsed: dialogues,
    }))
  } catch {
    // 保存失败只影响下次启动的恢复，当前窗口仍可正常展开与折叠。
  }
}, { flush: 'sync' })

export function useSidebarSections() {
  function toggleProjects(): void { projectsCollapsed.value = !projectsCollapsed.value }
  function toggleDialogues(): void { dialoguesCollapsed.value = !dialoguesCollapsed.value }
  function expandProjects(): void { projectsCollapsed.value = false }
  function expandDialogues(): void { dialoguesCollapsed.value = false }

  return { projectsCollapsed, dialoguesCollapsed, toggleProjects, toggleDialogues, expandProjects, expandDialogues }
}
