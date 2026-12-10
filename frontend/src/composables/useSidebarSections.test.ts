import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const storageKey = 'walle:sidebar-sections'

describe('sidebar section preferences', () => {
  let saved: Map<string, string>

  beforeEach(() => {
    vi.resetModules()
    saved = new Map()
    vi.stubGlobal('localStorage', {
      getItem: (key: string) => saved.get(key) ?? null,
      setItem: (key: string, value: string) => { saved.set(key, value) },
    })
  })

  afterEach(() => { vi.unstubAllGlobals() })

  async function loadSections() {
    return (await import('./useSidebarSections')).useSidebarSections()
  }

  it('starts expanded and shares independent section controls across callers', async () => {
    const first = await loadSections()
    const second = await loadSections()
    expect(first.projectsCollapsed.value).toBe(false)
    expect(first.dialoguesCollapsed.value).toBe(false)

    first.toggleProjects()
    expect(second.projectsCollapsed.value).toBe(true)
    expect(second.dialoguesCollapsed.value).toBe(false)

    second.toggleDialogues()
    first.expandProjects()
    expect(second.projectsCollapsed.value).toBe(false)
    expect(first.dialoguesCollapsed.value).toBe(true)
  })

  it('restores both section choices after reload and persists explicit expansion', async () => {
    const sections = await loadSections()
    sections.toggleProjects()
    sections.toggleDialogues()

    vi.resetModules()
    const restored = await loadSections()
    expect(restored.projectsCollapsed.value).toBe(true)
    expect(restored.dialoguesCollapsed.value).toBe(true)

    restored.expandDialogues()
    vi.resetModules()
    const reopened = await loadSections()
    expect(reopened.projectsCollapsed.value).toBe(true)
    expect(reopened.dialoguesCollapsed.value).toBe(false)
  })

  it.each(['{broken', 'null', '[]', 'true', '"collapsed"', '{}'])(
    'keeps both sections accessible when saved preferences are invalid: %s',
    async (value) => {
      saved.set(storageKey, value)
      const sections = await loadSections()
      expect(sections.projectsCollapsed.value).toBe(false)
      expect(sections.dialoguesCollapsed.value).toBe(false)
    },
  )

  it('accepts only boolean collapse values and preserves a valid independent choice', async () => {
    saved.set(storageKey, JSON.stringify({ projectsCollapsed: 'true', dialoguesCollapsed: 1 }))
    const invalid = await loadSections()
    expect(invalid.projectsCollapsed.value).toBe(false)
    expect(invalid.dialoguesCollapsed.value).toBe(false)

    saved.set(storageKey, JSON.stringify({ projectsCollapsed: true, dialoguesCollapsed: 'false' }))
    vi.resetModules()
    const partial = await loadSections()
    expect(partial.projectsCollapsed.value).toBe(true)
    expect(partial.dialoguesCollapsed.value).toBe(false)
  })

  it('continues to toggle and expand when storage cannot be read or written', async () => {
    vi.stubGlobal('localStorage', {
      getItem: () => { throw new Error('storage unavailable') },
      setItem: () => { throw new Error('storage unavailable') },
    })
    const sections = await loadSections()
    expect(sections.projectsCollapsed.value).toBe(false)
    expect(sections.dialoguesCollapsed.value).toBe(false)

    expect(() => {
      sections.toggleProjects()
      sections.toggleDialogues()
    }).not.toThrow()
    expect(sections.projectsCollapsed.value).toBe(true)
    expect(sections.dialoguesCollapsed.value).toBe(true)

    sections.expandProjects()
    sections.expandDialogues()
    expect(sections.projectsCollapsed.value).toBe(false)
    expect(sections.dialoguesCollapsed.value).toBe(false)
  })
})
