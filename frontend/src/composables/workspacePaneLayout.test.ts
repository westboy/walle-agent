import { describe, expect, it } from 'vitest'
import {
  DEFAULT_WORKSPACE_WIDTH,
  MAX_AUTO_WORKSPACE_WIDTH,
  MIN_AUTO_WORKSPACE_WIDTH,
  MIN_CHAT_WIDTH,
  MIN_WORKSPACE_WIDTH,
  WORKSPACE_RESIZER_TRACK_WIDTH,
  WORKSPACE_RESIZER_WIDTH,
  defaultWorkspaceWidth,
  normalizeWorkspaceWidthPreference,
  resolveWorkspaceWidth,
  workspaceWidthLimit,
} from './workspacePaneLayout'

describe('workspace pane width policy', () => {
  it('默认按内容区一半分配，并限制在舒适区间内', () => {
    expect(defaultWorkspaceWidth(1280)).toBe(640)
    expect(defaultWorkspaceWidth(1600)).toBe(800)
    expect(defaultWorkspaceWidth(1000)).toBe(500)
    expect(defaultWorkspaceWidth(2400)).toBe(MAX_AUTO_WORKSPACE_WIDTH)
    expect(defaultWorkspaceWidth(600)).toBe(MIN_AUTO_WORKSPACE_WIDTH)
    expect(defaultWorkspaceWidth(Number.NaN)).toBe(DEFAULT_WORKSPACE_WIDTH)
  })

  it('并排上限始终为对话列保留最小阅读宽度', () => {
    expect(WORKSPACE_RESIZER_TRACK_WIDTH).toBe(0)
    expect(WORKSPACE_RESIZER_WIDTH).toBe(12)
    expect(workspaceWidthLimit(1280)).toBe(1280 - MIN_CHAT_WIDTH - WORKSPACE_RESIZER_TRACK_WIDTH)
    expect(workspaceWidthLimit(1000)).toBe(600)
    expect(workspaceWidthLimit(100)).toBe(MIN_WORKSPACE_WIDTH)
  })

  it('未手动调整时使用自动宽度，手动选择后恢复并受当前窗口约束', () => {
    expect(resolveWorkspaceWidth(null, 1280)).toBe(640)
    expect(resolveWorkspaceWidth(undefined, 1600)).toBe(800)
    expect(resolveWorkspaceWidth(720, 1280)).toBe(720)
    expect(resolveWorkspaceWidth(720, 1000)).toBe(600)
    expect(resolveWorkspaceWidth(10, 1280)).toBe(MIN_WORKSPACE_WIDTH)
    expect(resolveWorkspaceWidth(Number.POSITIVE_INFINITY, 1280)).toBe(640)
  })

  it('只接受可恢复的有限宽度偏好', () => {
    expect(normalizeWorkspaceWidthPreference(688)).toBe(688)
    expect(normalizeWorkspaceWidthPreference(688.4)).toBe(688)
    expect(normalizeWorkspaceWidthPreference(MIN_WORKSPACE_WIDTH - 1)).toBeNull()
    expect(normalizeWorkspaceWidthPreference(Number.NaN)).toBeNull()
    expect(normalizeWorkspaceWidthPreference('688')).toBeNull()
  })
})
