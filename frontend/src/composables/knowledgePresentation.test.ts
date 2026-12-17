import { describe, expect, it } from 'vitest'
import {
  documentStatus, errorActionLabel, formatBytes, formatDocumentTime,
  friendlyModelName, importStageLabel, sourceStateLabel,
} from './knowledgePresentation'

describe('知识库展示规则', () => {
  it('状态同时提供文字与图标，不仅依赖颜色', () => {
    expect(documentStatus('ready')).toEqual({ label: '可检索', icon: 'check', type: 'success' })
    expect(documentStatus('stale').label).toBe('待重新嵌入')
    expect(documentStatus('error').type).toBe('error')
  })

  it('格式化文件大小并保留未知值', () => {
    expect(formatBytes(0)).toBe('—')
    expect(formatBytes(1024)).toBe('1.0 KB')
    expect(formatBytes(1024 * 1024)).toBe('1.0 MB')
  })

  it('嵌入模型优先显示友好名称', () => {
    const models = [{ ref: 'p::emb', label: 'OpenAI / text-embedding-3-small' }]
    expect(friendlyModelName('p::emb', models)).toBe('OpenAI / text-embedding-3-small')
    expect(friendlyModelName('p::unknown', models)).toBe('unknown')
  })

  it('时间与恢复动作使用稳定中文文案', () => {
    expect(formatDocumentTime('')).toBe('—')
    expect(formatDocumentTime('2026-12-17 14:30')).toMatch(/2026|今天|昨天|天前/)
    expect(sourceStateLabel('modified')).toBe('源文件已修改')
    expect(errorActionLabel('select_model')).toBe('选择模型')
    expect(importStageLabel('embedding')).toBe('生成向量')
  })
})
