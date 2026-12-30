import { watch } from 'vue'
import { useBrowserStore } from '@/stores/browser'
import { useWorkspaceStore } from '@/stores/workspace'

/** 将浏览器标签同步为右侧工作区顶层标签；会话切换后重新投影同一浏览器会话。 */
export function useBrowserWorkspaceSync(): void {
  const browserStore = useBrowserStore()
  const workspaceStore = useWorkspaceStore()
  const sync = (): void => workspaceStore.syncBrowserTabs(
    browserStore.tabs,
    browserStore.activeTabId,
    browserStore.pendingOpenCount > 0,
    browserStore.activatingTabId,
  )

  watch([() => browserStore.tabs, () => browserStore.activeTabId, () => browserStore.pendingOpenCount, () => browserStore.activatingTabId], sync, { deep: true, immediate: true })
  watch(() => workspaceStore.stateKey, sync)
}
