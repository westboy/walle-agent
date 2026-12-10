import { useFileStore } from '@/stores/file'
import { useWorkspaceStore } from '@/stores/workspace'

export async function openWorkspaceFile(path: string): Promise<void> {
  const workspaceStore = useWorkspaceStore()
  const fileStore = useFileStore()
  workspaceStore.openFile(path)
  await fileStore.revealFile(path)
}
