import type { CatalogProvider, ModelMeta, ProviderDTO } from '@/api'

const effortLabels: Record<string, string> = {
  none: '关闭', minimal: '最低', low: '低', medium: '中', high: '高', xhigh: '极高', max: '最高',
}
export function effortLabel(value: string) {
  return value ? effortLabels[value] ?? value : '默认'
}
export const effortOptions = Object.keys(effortLabels).map(value => ({ label: effortLabel(value), value }))

const compactLimit = new Intl.NumberFormat('en', { notation: 'compact', maximumSignificantDigits: 3 })
export function tokenLabel(value: number) {
  return compactLimit.format(value)
}

export function supportsChatModel(type?: string) {
  return !type || type === 'chat'
}

export function supportsEmbeddingModel(type?: string) {
  return type === 'embedding'
}

export function modelTypeLabel(type?: string) {
  if (type === 'embedding') return '嵌入'
  if (type === 'chat') return '对话'
  return '对话（旧版未分类）'
}

export function catalogMatch(providers: Pick<CatalogProvider, 'id' | 'baseUrl'>[], baseUrl: string) {
  const url = baseUrl.trim().replace(/\/+$/, '')
  const matches = providers.filter(p => p.baseUrl === url)
  return matches.length === 1 ? matches[0].id : undefined
}

export function draftModel(meta?: ModelMeta) {
  return {
    id: meta?.id ?? '', name: meta?.name ?? '', type: meta ? meta.type ?? '' : 'chat',
    contextWindow: meta?.contextWindow || null, inputTokenLimit: meta?.inputTokenLimit || null,
    outputTokenLimit: meta?.outputTokenLimit || null, capabilities: [...(meta?.capabilities ?? ['tools'])],
    inputModalities: meta?.inputModalities, imageOverride: meta?.imageOverride ?? '',
    reasoningEfforts: [...(meta?.reasoningEfforts ?? [])], reasoningEffort: meta?.reasoningEffort ?? '',
  }
}
export type ModelDraft = ReturnType<typeof draftModel>

// 在草稿上合并，保持本地排列和别名。目录没有独立上限时沿用已填的值。
export function importModels(rows: ModelDraft[], selection: ModelMeta[]): ModelDraft[] {
  const result = rows.slice()
  const positions = new Map(rows.map((row, i) => [row.id.trim(), i]))
  for (const meta of selection) {
    const position = positions.get(meta.id) ?? result.length
    const current = result[position]
    const next = draftModel(meta)
    if (current) {
      next.imageOverride = current.imageOverride
      next.name = current.name || next.name
      next.contextWindow ??= current.contextWindow
      next.inputTokenLimit ??= current.inputTokenLimit
      next.outputTokenLimit ??= current.outputTokenLimit
      if (!next.reasoningEfforts.length) next.reasoningEfforts = [...current.reasoningEfforts]
      if (next.reasoningEfforts.includes(current.reasoningEffort)) next.reasoningEffort = current.reasoningEffort
    }
    positions.set(meta.id, position)
    result[position] = next
  }
  return result
}

export function saveModels(rows: ModelDraft[]): ModelMeta[] {
  const ids = new Set<string>()
  return rows.map(row => {
    const id = row.id.trim()
    if (!id) throw new Error('请填写模型 ID，或移除空白行')
    if (ids.has(id)) throw new Error('模型 ID 重复，请检查 ' + id)
    ids.add(id)
    return { ...row, id, name: row.name.trim() || id,
      contextWindow: row.contextWindow ?? 0, inputTokenLimit: row.inputTokenLimit ?? 0,
      outputTokenLimit: row.outputTokenLimit ?? 0,
      reasoningEffort: row.reasoningEfforts.includes(row.reasoningEffort) ? row.reasoningEffort : '',
    }
  })
}

export function accountModels(providers: ProviderDTO[]) {
  return providers.filter(p => p.enabled).flatMap(p => {
    const providerName = p.authKind === 'openai-codex-oauth' && p.accountLabel ? `ChatGPT · ${p.accountLabel}` : p.name
    return (p.models ?? []).map(m => ({
      ref: p.id + '::' + m.id, label: providerName + ' · ' + (m.name || m.id), providerId: p.id, providerName,
      id: m.id, modelName: m.name || m.id, type: m.type ?? '', contextWindow: m.contextWindow,
      imageSupport: p.imageSupport?.[m.id] ?? 'unknown',
      reasoningEfforts: m.reasoningEfforts ?? [], reasoningEffort: m.reasoningEffort ?? '',
    }))
  })
}
export type AccountModel = ReturnType<typeof accountModels>[number]

export function groupModels(models: AccountModel[], search: string) {
  const query = search.trim().toLowerCase()
  const groups = new Map<string, { id: string; name: string; models: AccountModel[] }>()
  for (const model of models) {
    if (query && !(model.label + ' ' + model.id).toLowerCase().includes(query)) continue
    const group = groups.get(model.providerId) ?? { id: model.providerId, name: model.providerName, models: [] }
    group.models.push(model)
    groups.set(model.providerId, group)
  }
  return [...groups.values()]
}
