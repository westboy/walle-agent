import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import characterSource from './CompanionCharacter.vue?raw'
import CompanionCharacter from './CompanionCharacter.vue'
import { companionStatusCopy, type CompanionStatus } from './copy'

const statuses: CompanionStatus[] = ['idle', 'thinking', 'working', 'waiting', 'done', 'error', 'resting']

describe('小瓦状态动画', () => {
  it('七个状态都有独立标记与可访问文案', async () => {
    for (const status of statuses) {
      const app = createSSRApp({ render: () => h(CompanionCharacter, { status }) })
      const html = await renderToString(app)
      expect(html).toContain(`data-state="${status}"`)
      expect(html).toContain(companionStatusCopy[status])
    }
  })

  it('待机与执行状态保留眨眼、视线和反馈结构', async () => {
    const idleApp = createSSRApp({ render: () => h(CompanionCharacter, { status: 'idle' }) })
    const idleHtml = await renderToString(idleApp)
    expect(idleHtml).toContain('character-motion')
    expect(idleHtml).toContain('character-eye')
    expect(idleHtml).toContain('character-pupil')

    const thinkingApp = createSSRApp({ render: () => h(CompanionCharacter, { status: 'thinking' }) })
    const thinkingHtml = await renderToString(thinkingApp)
    expect(thinkingHtml).toContain('thinking-dots')

    const workingApp = createSSRApp({ render: () => h(CompanionCharacter, { status: 'working' }) })
    const workingHtml = await renderToString(workingApp)
    expect(workingHtml).toContain('character-work-lines')
  })

  it('待机头部会左右转头探头，并与视线同步', async () => {
    const idleApp = createSSRApp({ render: () => h(CompanionCharacter, { status: 'idle' }) })
    const idleHtml = await renderToString(idleApp)
    expect(idleHtml).toContain('character-head')

    const idleMotion = characterSource.match(/@keyframes companion-head-idle \{[\s\S]*?\n\}/)?.[0] ?? ''
    const lookMotion = characterSource.match(/@keyframes companion-look \{[\s\S]*?\n\}/)?.[0] ?? ''
    expect(idleMotion).toContain('translateX(')
    expect(idleMotion).toContain('scaleX(')
    expect(lookMotion).toContain('translate(-')
    expect(lookMotion).toContain('translate(1.')
  })

  it('悬停唤醒好奇探头动作', async () => {
    const app = createSSRApp({ render: () => h(CompanionCharacter, { status: 'idle', curious: true }) })
    const html = await renderToString(app)
    expect(html).toContain('is-curious')
    expect(characterSource).toContain('@keyframes companion-head-curious')
    expect(characterSource).toContain('@keyframes companion-look-curious')
    expect(characterSource).toContain('.is-curious.is-idle .character-head')
  })

  it('思考、执行、等待和完成时履带纹路轻转', async () => {
    const workingApp = createSSRApp({ render: () => h(CompanionCharacter, { status: 'working' }) })
    const workingHtml = await renderToString(workingApp)
    expect(workingHtml).toContain('character-tread-links')
    expect(characterSource).toContain('.is-thinking .character-tread-links')
    expect(characterSource).toContain('.is-working .character-tread-links')
    expect(characterSource).toContain('.is-waiting .character-tread-links')
    expect(characterSource).toContain('.is-done .character-tread-links')
    expect(characterSource).toContain('@keyframes companion-treads-roll')
  })

  it('循环动画仅在允许动态效果时启用', () => {
    expect(characterSource).toContain('@media (prefers-reduced-motion: no-preference)')
    expect(characterSource).toContain('@keyframes companion-breathe')
    expect(characterSource).toContain('@keyframes companion-blink')
    expect(characterSource).toContain('@keyframes companion-look')
    expect(characterSource).toContain('@keyframes companion-treads-roll')
    expect(characterSource).toContain('@media (prefers-reduced-motion: reduce)')
    expect(characterSource).toContain('.character-tread-links')
    expect(characterSource).toContain('animation: none !important')
  })
})
