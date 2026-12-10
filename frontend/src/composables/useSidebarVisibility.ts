import { ref } from 'vue'

export const sidebarVisible = ref(true)

export function toggleSidebar(): void {
  sidebarVisible.value = !sidebarVisible.value
}
