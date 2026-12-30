import { describe, expect, it } from 'vitest'
import assistantMessageSource from './AssistantMessage.vue?raw'
import progressTextSource from './ProgressText.vue?raw'
import artifactsPanelSource from './ArtifactsPanel.vue?raw'
import subagentDetailSource from './SubagentDetailDialog.vue?raw'
import chatViewSource from '@/views/ChatView.vue?raw'

describe('聊天网页链接入口集成', () => {
  it('聊天正文、进度文本和对比回答使用右侧浏览器链接策略', () => {
    expect(assistantMessageSource).toContain('link-target="workspace"')
    expect(progressTextSource).toContain('link-target="workspace"')
    expect(chatViewSource).toContain('<MarkdownContent :source="slot.answer" class="col-body" link-target="workspace" />')
  })

  it('文件、产物和子任务详情继续使用系统浏览器策略', () => {
    expect(artifactsPanelSource).not.toContain('link-target="workspace"')
    expect(subagentDetailSource).not.toContain('link-target="workspace"')
  })
})
