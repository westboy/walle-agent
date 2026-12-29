import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import CompanionCharacter from './CompanionCharacter.vue'
import { companionStatusCopy, type CompanionStatus } from './copy'

const statuses: CompanionStatus[] = ['idle', 'thinking', 'working', 'waiting', 'done', 'error', 'resting']

describe('静态小瓦状态', () => {
  it('七个状态都有独立标记与可访问文案', async () => {
    for (const status of statuses) {
      const app = createSSRApp({ render: () => h(CompanionCharacter, { status }) })
      const html = await renderToString(app)
      expect(html).toContain(`data-state="${status}"`)
      expect(html).toContain(companionStatusCopy[status])
    }
  })
})
