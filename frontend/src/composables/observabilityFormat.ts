import type { ObservabilityContext } from '@/stores/conversationObservability'

const numberFormatter = new Intl.NumberFormat('zh-CN', { minimumFractionDigits: 1, maximumFractionDigits: 1 })
const compactFormatter = new Intl.NumberFormat('en', { notation: 'compact', minimumFractionDigits: 1, maximumFractionDigits: 1 })
const costFormatter = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 8 })

export function isMeasured(value: number | null | undefined): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
}

export function metricNumber(value: number | null | undefined, unknown = '未记录'): string {
  return isMeasured(value) ? numberFormatter.format(value) : unknown
}

export function compactTokens(value: number | null | undefined): string {
  return isMeasured(value) ? compactFormatter.format(value) : ''
}

export function executionDuration(value: number | null | undefined): string {
  if (!isMeasured(value)) return ''
  if (value < 1_000) return `${Math.round(value)} 毫秒`
  const totalSeconds = Math.floor(value / 1_000)
  if (totalSeconds < 60) return `${totalSeconds} 秒`
  const minutes = Math.floor(totalSeconds / 60)
  const seconds = totalSeconds % 60
  if (minutes < 60) return `${minutes} 分${seconds ? ` ${seconds} 秒` : ''}`
  return `${Math.floor(minutes / 60)} 小时${minutes % 60 ? ` ${minutes % 60} 分` : ''}${seconds ? ` ${seconds} 秒` : ''}`
}

export function contextPercent(data: ObservabilityContext | null | undefined): number | undefined {
  if (!data || !isMeasured(data.inputTokens) || !isMeasured(data.windowTokens) || data.windowTokens === 0) return
  return data.inputTokens / data.windowTokens * 100
}

export function metricTime(value: number | string | null | undefined): string {
  if (!value) return '未记录'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? '未记录' : date.toLocaleString('zh-CN', { hour12: false })
}

export function metricCost(amount: number | null | undefined, currency: string): string {
  if (!isMeasured(amount)) return '未计价'
  if (!currency) return costFormatter.format(amount)
  try {
    return new Intl.NumberFormat('zh-CN', { style: 'currency', currency, maximumFractionDigits: 8 }).format(amount)
  } catch {
    return costFormatter.format(amount) + ' ' + currency
  }
}
