/** 单个 Run 的运行指标快照。可选字段只有取得实际样本后才会出现。 */
export interface RunMetricsSnapshot {
  source: string
  startedAtMs: number
  running: boolean
  elapsedMs?: number
  firstReplyMs?: number
  totalTokens?: number
  inputTokens?: number
  outputTokens?: number
  outputTokensPerSecond?: number
  cacheHitTokens?: number
}
