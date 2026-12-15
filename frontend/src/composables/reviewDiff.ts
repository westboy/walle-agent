import type { GitChangeDTO, RunFileDTO } from '@/api'
import { hasPatch, isReviewFile } from './messageOutputs'

export type ReviewFile = GitChangeDTO & { notice?: string; undoState?: string }
const reasons: Record<string, string> = {
  binary: '二进制文件不提供文本差异。',
  too_large: '文件超过快照大小限制。',
  diverged: '两次写入之间文件发生了其他变化，无法合并为本轮差异。',
  excluded: '此文件仅记录写入路径。',
  unchanged: '本轮写入后文件内容没有变化。',
}

export function snapshotFiles(files: RunFileDTO[]): ReviewFile[] {
  return files.filter(isReviewFile).map(file => {
    const counts = hasPatch(file) || file.diffState === 'unchanged'
    return {
      path: file.relativePath, category: 'snapshot', status: file.diffState === 'added' ? 'A' : 'M',
      undoState: file.undoState,
      added: counts ? file.added ?? 0 : undefined, removed: counts ? file.removed ?? 0 : undefined,
      notice: hasPatch(file) ? '' : reasons[file.diffState ?? ''] || '本轮未保存该文件的差异快照。',
    }
  })
}

export function relatedChanges(changes: GitChangeDTO[], files: ReviewFile[]) {
  const paths = new Set(files.map(file => file.path))
  return changes.filter(change => paths.has(change.path) || (!!change.oldPath && paths.has(change.oldPath)))
}

export type DiffRow = { kind: 'add' | 'del' | 'same' | 'hunk' | 'note'; old?: number; next?: number; text: string }

// 只在 @@ 块内解释 +/-。代码本身也可能以 +++ 或 --- 开头。
export function parseDiff(content: string): DiffRow[] {
  const rows: DiffRow[] = []
  let old = 0, next = 0, inHunk = false
  for (const line of content.split('\n')) {
    const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line)
    if (hunk) {
      old = Number(hunk[1])
      next = Number(hunk[2])
      inHunk = true
      rows.push({ kind: 'hunk', text: line })
    } else if (line.startsWith('diff --git ')) {
      inHunk = false
    } else if (inHunk && line.startsWith('+')) {
      rows.push({ kind: 'add', next: next++, text: line.slice(1) })
    } else if (inHunk && line.startsWith('-')) {
      rows.push({ kind: 'del', old: old++, text: line.slice(1) })
    } else if (inHunk && line.startsWith(' ')) {
      rows.push({ kind: 'same', old: old++, next: next++, text: line.slice(1) })
    } else if (inHunk && line.startsWith('\\')) {
      rows.push({ kind: 'note', text: '文件末尾没有换行' })
    }
  }
  return rows
}
