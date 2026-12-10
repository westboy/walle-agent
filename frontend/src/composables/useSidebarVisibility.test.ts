import { describe, expect, it } from 'vitest'
import { sidebarVisible, toggleSidebar } from './useSidebarVisibility'

describe('sidebar visibility', () => {
  it('shares one expanded state across title bar and layout toggles', () => {
    expect(sidebarVisible.value).toBe(true)
    toggleSidebar()
    expect(sidebarVisible.value).toBe(false)
    toggleSidebar()
    expect(sidebarVisible.value).toBe(true)
  })
})
