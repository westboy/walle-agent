import { describe, expect, it } from 'vitest'
import type { RunArtifactDTO, RunFileDTO } from '@/api'
import { documentPresentation, messageOutputItems, outputTimeLabel } from './messageOutputs'

function file(relativePath: string, overrides: Partial<RunFileDTO> = {}): RunFileDTO {
  return {
    workspacePath: '/workspace',
    relativePath,
    outsideWorkspace: false,
    source: 'file_write',
    createdAt: '2026-12-09 07:25:00',
    ...overrides,
  }
}

function artifact(artifactId: string, version: number, overrides: Partial<RunArtifactDTO> = {}): RunArtifactDTO {
  return {
    artifactId,
    version,
    title: '报告',
    type: 'markdown',
    conversationId: 'conversation-1',
    createdAt: `2026-12-09 07:25:0${version}`,
    ...overrides,
  }
}

describe('message output presentation', () => {
  it('maps document types to consistent semantic icons', () => {
    expect(documentPresentation('report.md')).toEqual({ label: 'Markdown', icon: 'file-markdown' })
    expect(documentPresentation('main.go')).toEqual({ label: 'GO', icon: 'file-code' })
    expect(documentPresentation('page.html')).toEqual({ label: 'HTML', icon: 'file-code' })
    expect(documentPresentation('brief.pdf')).toEqual({ label: 'PDF', icon: 'file-pdf' })
    expect(documentPresentation('matrix.xlsx')).toEqual({ label: 'Sheet', icon: 'file-table' })
    expect(documentPresentation('deck.pptx')).toEqual({ label: 'Slides', icon: 'file-presentation' })
    expect(documentPresentation('diagram.svg')).toEqual({ label: 'SVG', icon: 'file-image' })
    expect(documentPresentation('archive.zip')).toEqual({ label: 'Archive', icon: 'package' })
    expect(documentPresentation('unknown')).toEqual({ label: '文件', icon: 'file' })
  })

  it('uses artifact type before a misleading filename extension', () => {
    expect(documentPresentation('report.pdf', 'markdown')).toEqual({ label: 'Markdown', icon: 'file-markdown' })
    expect(documentPresentation('page.html', 'html')).toEqual({ label: 'HTML', icon: 'file-code' })
  })

  it('deduplicates files and keeps the latest artifact version from the run', () => {
    const items = messageOutputItems(
      [file('README.md'), file('README.md')],
      [artifact('artifact-1', 1), artifact('artifact-1', 3), artifact('artifact-2', 2)],
    )
    expect(items).toHaveLength(3)
    expect(items.find((item) => item.kind === 'artifact' && item.artifactId === 'artifact-1')).toMatchObject({ version: 3 })
  })

  it('preserves chronological order and outside-workspace state', () => {
    const items = messageOutputItems(
      [file('/outside/report.pdf', { outsideWorkspace: true, createdAt: '2026-12-09 08:00:00' })],
      [artifact('artifact-1', 1, { createdAt: '2026-12-09 07:00:00' })],
    )
    expect(items.map((item) => item.kind)).toEqual(['artifact', 'file'])
    expect(items[1]).toMatchObject({ outsideWorkspace: true, path: '/outside/report.pdf' })
  })

  it('formats UTC instants in local time without changing unknown values', () => {
    const instant = new Date('2026-12-09T07:25:30Z')
    const pad = (value: number) => String(value).padStart(2, '0')
    const expected = `${instant.getFullYear()}-${pad(instant.getMonth() + 1)}-${pad(instant.getDate())} ${pad(instant.getHours())}:${pad(instant.getMinutes())}`
    expect(outputTimeLabel('2026-12-09T07:25:30Z')).toBe(expected)
    expect(outputTimeLabel('2026-12-09 07:25')).toBe('2026-12-09 07:25')
    expect(outputTimeLabel('')).toBe('')
    expect(outputTimeLabel('unknown')).toBe('unknown')
  })
})
