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

  it('保留原版外壳与短圆纹，纵向循环一排后回到原图', async () => {
    const motion = characterSource.match(/@keyframes companion-tread-down \{[\s\S]*?\n\}/)?.[0] ?? ''
    const step = Number(motion.match(/translateY\((\d+)px\)/)?.[1])
    expect(motion).not.toMatch(/translateX|rotate/)
    for (const status of statuses) {
      const html = await renderToString(createSSRApp({ render: () => h(CompanionCharacter, { status }) }))
      const tracks = html.split('class="character-tracks"')[1].split('class="character-body"')[0]
      expect(tracks.match(/<rect/g)).toHaveLength(2)
      for (const x of [48, 143]) {
        expect(tracks).toContain(`x="${x}" y="157" width="65" height="40" rx="20"`)
      }
      expect(tracks).not.toContain('<circle')
      expect(tracks).toContain('stroke="var(--w-logo-tread)" stroke-width="5" stroke-linecap="round"')
      expect(tracks).toContain('class="tread-enter" d="M65 162h10M181 162h10" opacity="0"')
      const rows = [...tracks.matchAll(/M65 (\d+)h10M181 \1h10/g)].map(match => Number(match[1]))
      expect(rows.slice(1)).toEqual([173, 184])
      expect(rows.slice(0, -1).map(y => y + step)).toEqual(rows.slice(1))
    }
  })

  it('仅执行时两侧同步下移，进出纹路反向淡化', () => {
    const rules = characterSource.split('\n').filter(line => line.includes('animation: companion-tread-'))
    expect(rules).toHaveLength(3)
    expect(rules.every(rule => rule.trim().startsWith('.is-working '))).toBe(true)
    expect(new Set(rules.map(rule => rule.match(/[\d.]+s /)?.[0])).size).toBe(1)
    expect(rules.find(rule => rule.includes('.tread-exit'))).toContain('reverse')
  })

  it('循环动画仅在允许动态效果时启用', () => {
    expect(characterSource).toContain('@media (prefers-reduced-motion: no-preference)')
    expect(characterSource).toContain('@keyframes companion-breathe')
    expect(characterSource).toContain('@keyframes companion-blink')
    expect(characterSource).toContain('@keyframes companion-look')
    expect(characterSource).toContain('@keyframes companion-tread-down')
    expect(characterSource).toContain('@media (prefers-reduced-motion: reduce)')
    expect(characterSource).toContain('.character-treads')
    expect(characterSource).toContain('animation: none !important')
  })
})
