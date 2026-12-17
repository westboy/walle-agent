export type DocumentStatusMeta = { label: string; icon: string; type: 'success' | 'warning' | 'error' | 'default' }

export function documentStatus(status: string): DocumentStatusMeta {
  if (status === 'ready') return { label: '可检索', icon: 'check', type: 'success' }
  if (status === 'stale') return { label: '待重新嵌入', icon: 'refresh', type: 'warning' }
  if (status === 'error') return { label: '导入失败', icon: 'alert', type: 'error' }
  return { label: '处理中', icon: 'clock', type: 'default' }
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '—'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

export function formatDocumentTime(value: string): string {
  if (!value) return '—'
  const date = new Date(value.replace(' ', 'T'))
  if (Number.isNaN(date.getTime())) return value
  const now = new Date()
  const startToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const startDate = new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime()
  const dayDiff = Math.round((startToday - startDate) / 86_400_000)
  const time = date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
  if (dayDiff === 0) return `今天 ${time}`
  if (dayDiff === 1) return `昨天 ${time}`
  if (dayDiff > 1 && dayDiff < 7) return `${dayDiff} 天前`
  return date.toLocaleDateString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' })
}

export function friendlyModelName(ref: string, models: { ref?: string; value?: string; label: string }[]): string {
  if (!ref) return '未设置'
  return models.find((model) => (model.ref ?? model.value) === ref)?.label ?? ref.split('::').pop() ?? ref
}

export function sourceStateLabel(state: string): string {
  if (state === 'modified') return '源文件已修改'
  if (state === 'missing') return '源文件不可用'
  return ''
}

export function errorActionLabel(action: string): string {
  if (action === 'select_model') return '选择模型'
  if (action === 'replace_source') return '重新选择文件'
  if (action === 'replace_duplicate') return '替换已有文档'
  if (action === 'retry') return '重试'
  return ''
}

export function importStageLabel(stage: string): string {
  if (stage === 'parsing') return '解析文档'
  if (stage === 'chunking') return '切分片段'
  if (stage === 'embedding') return '生成向量'
  if (stage === 'storing') return '写入知识库'
  if (stage === 'complete') return '已完成'
  return '准备中'
}

export function importStatusLabel(status: string): string {
  if (status === 'completed') return '已完成'
  if (status === 'failed') return '失败'
  if (status === 'cancelled') return '已取消'
  if (status === 'duplicate') return '已存在'
  return '进行中'
}
