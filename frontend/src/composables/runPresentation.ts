import type { ProviderDTO, RunDetailDTO } from '@/api'

export function runModelLabel(
  current: Pick<RunDetailDTO, 'modelRef' | 'modelId'> | null | undefined,
  providers: ProviderDTO[],
): string {
  if (!current?.modelRef && !current?.modelId) return ''
  const modelRef = current.modelRef?.trim() ?? ''
  const separator = modelRef.indexOf('::')
  const providerId = separator > 0 ? modelRef.slice(0, separator) : ''
  const refModelId = separator >= 0 ? modelRef.slice(separator + 2) : modelRef
  const provider = providers.find((item) => item.id === providerId)
  const modelId = current.modelId || refModelId
  const metadata = provider?.models.find((model) => model.id === modelId)
  const model = metadata?.name && metadata.name !== modelId ? `${metadata.name}（${modelId}）` : modelId
  return provider?.name ? `${provider.name} · ${model}` : model
}

export function runSourceLabel(source: string): string {
  return ({
    chat: '对话', plan_generation: '计划制定', plan_implementation: '计划实施',
    goal: '目标', task: '自动化', compare: '对比', subagent: '子任务', legacy: '历史记录',
  } as Record<string, string>)[source] ?? source
}
