import { useFileStore } from '@/stores/file'
import { useWorkspaceStore } from '@/stores/workspace'

export { markdownFileLink } from './markdownLinks'

export function isMarkdownFile(path: string): boolean {
  return /\.(md|markdown|mdx)$/i.test(path)
}

export async function openWorkspaceFile(path: string): Promise<void> {
  const workspaceStore = useWorkspaceStore()
  const fileStore = useFileStore()
  workspaceStore.openFile(path)
  await fileStore.revealFile(path)
}

export async function openWorkspaceFileReference(reference: string): Promise<void> {
  await useFileStore().openFileReference(reference)
}
