import { defineConfig, presetWind3 } from 'unocss'

export default defineConfig({
  presets: [presetWind3()],
  theme: {
    colors: {
      primary: 'var(--w-color-primary)',
      'primary-hover': 'var(--w-color-primary-hover)',
      'primary-soft': 'var(--w-color-primary-soft)',
      bg: 'var(--w-color-bg)',
      surface: 'var(--w-color-surface)',
      'surface-2': 'var(--w-color-surface-2)',
      border: 'var(--w-color-border)',
      text: 'var(--w-color-text)',
      'text-2': 'var(--w-color-text-2)',
      'text-3': 'var(--w-color-text-3)',
      success: 'var(--w-color-success)',
      warning: 'var(--w-color-warning)',
      danger: 'var(--w-color-danger)',
      info: 'var(--w-color-info)',
      thinking: 'var(--w-color-thinking)',
      agent: 'var(--w-color-agent)',
    },
  },
})
