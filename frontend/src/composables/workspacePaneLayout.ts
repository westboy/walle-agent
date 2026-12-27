/* 右侧工作区宽度政策：自动默认值、当前窗口上限与本地偏好校验共用同一套计算。 */
export const MIN_WORKSPACE_WIDTH = 320
export const DEFAULT_WORKSPACE_WIDTH = 640
export const MIN_CHAT_WIDTH = 400
export const WORKSPACE_RESIZER_WIDTH = 12
// 分隔条仅覆盖边界提供拖动热区，不占布局宽度，避免两侧面板出现视觉间隙。
export const WORKSPACE_RESIZER_TRACK_WIDTH = 0
export const MIN_AUTO_WORKSPACE_WIDTH = 480
export const MAX_AUTO_WORKSPACE_WIDTH = 840
export const AUTO_WORKSPACE_RATIO = 0.5

function finiteWidth(value: number): boolean {
  return Number.isFinite(value) && value > 0
}

function clamp(value: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, value))
}

export function defaultWorkspaceWidth(contentWidth: number): number {
  const width = finiteWidth(contentWidth) ? contentWidth : DEFAULT_WORKSPACE_WIDTH / AUTO_WORKSPACE_RATIO
  return clamp(Math.round(width * AUTO_WORKSPACE_RATIO), MIN_AUTO_WORKSPACE_WIDTH, MAX_AUTO_WORKSPACE_WIDTH)
}

export function workspaceWidthLimit(contentWidth: number): number {
  const width = finiteWidth(contentWidth) ? contentWidth : DEFAULT_WORKSPACE_WIDTH + MIN_CHAT_WIDTH + WORKSPACE_RESIZER_TRACK_WIDTH
  return Math.max(MIN_WORKSPACE_WIDTH, Math.floor(width - MIN_CHAT_WIDTH - WORKSPACE_RESIZER_TRACK_WIDTH))
}

export function resolveWorkspaceWidth(preferred: number | null | undefined, contentWidth: number): number {
  const limit = workspaceWidthLimit(contentWidth)
  const base = typeof preferred === 'number' && Number.isFinite(preferred)
    ? preferred
    : defaultWorkspaceWidth(contentWidth)
  return clamp(Math.round(base), MIN_WORKSPACE_WIDTH, limit)
}

export function normalizeWorkspaceWidthPreference(value: unknown): number | null {
  if (typeof value !== 'number' || !Number.isFinite(value) || value < MIN_WORKSPACE_WIDTH) return null
  return Math.round(value)
}
