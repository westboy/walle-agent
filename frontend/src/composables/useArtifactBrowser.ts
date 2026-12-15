import { computed, ref, watch } from 'vue'
import { ArtifactService } from '@/api'
import { outputTimeLabel } from './messageOutputs'

export type ArtifactBrowserItem = Awaited<ReturnType<typeof ArtifactService.ListByConversation>>[number]
export type ArtifactBrowserDetail = NonNullable<Awaited<ReturnType<typeof ArtifactService.GetDetail>>>

interface ArtifactBrowserOptions {
  conversationId: () => string | null
  artifactId?: () => string | null | undefined
  version?: () => number | undefined
  visible: () => boolean
  onOpenArtifact?: (id: string, title?: string, type?: string) => void
}

export function useArtifactBrowser(options: ArtifactBrowserOptions) {
  const list = ref<ArtifactBrowserItem[]>([])
  const loading = ref(false)
  const saving = ref(false)
  const currentId = ref<string | null>(null)
  const detail = ref<ArtifactBrowserDetail | null>(null)
  const viewingVersion = ref(0)
  const mode = ref<'preview' | 'edit'>('preview')
  const editContent = ref('')
  let listRequest = 0
  let detailRequest = 0

  const versionOptions = computed(() =>
    (detail.value?.versions ?? []).map((version) => ({ label: `v${version.version}（${outputTimeLabel(version.createdAt)}）`, value: version.version })),
  )
  const viewingContent = computed(() =>
    detail.value?.versions.find((version) => version.version === viewingVersion.value)?.content ?? '',
  )

  async function reload(): Promise<void> {
    const conversationId = options.conversationId()
    const request = ++listRequest
    if (!conversationId || !options.visible()) {
      list.value = []
      loading.value = false
      return
    }
    loading.value = true
    try {
      const rows = await ArtifactService.ListByConversation(conversationId)
      if (request !== listRequest || conversationId !== options.conversationId() || !options.visible()) {
        if (conversationId !== options.conversationId() || !options.visible()) list.value = []
        return
      }
      list.value = rows ?? []
    } finally {
      if (request === listRequest) loading.value = false
    }
  }

  async function select(id: string, requestedVersion?: number): Promise<void> {
    const conversationId = options.conversationId()
    if (currentId.value === id && requestedVersion === undefined && detail.value) return
    const request = ++detailRequest
    currentId.value = id
    mode.value = 'preview'
    if (!conversationId || !options.visible()) return
    const d = await ArtifactService.GetDetail(conversationId, id)
    if (request !== detailRequest || conversationId !== options.conversationId() || currentId.value !== id || !options.visible()) {
      if (currentId.value === id && (conversationId !== options.conversationId() || !options.visible())) detail.value = null
      return
    }
    detail.value = d
    viewingVersion.value = requestedVersion ?? d?.artifact.currentVersion ?? 0
    editContent.value = d?.versions.find((version) => version.version === viewingVersion.value)?.content ?? ''
    if (d) options.onOpenArtifact?.(id, d.artifact.title, d.artifact.type)
  }

  async function save(): Promise<ArtifactBrowserItem | undefined> {
    const conversationId = options.conversationId()
    const artifact = detail.value?.artifact
    if (!conversationId || !artifact) return
    saving.value = true
    try {
      const updated = await ArtifactService.UpdateContent(conversationId, artifact.id, editContent.value)
      if (!updated || conversationId !== options.conversationId()) return updated ?? undefined
      await reload()
      if (currentId.value !== artifact.id || conversationId !== options.conversationId()) return updated
      const refreshed = await ArtifactService.GetDetail(conversationId, updated.id)
      if (currentId.value === artifact.id && conversationId === options.conversationId()) {
        detail.value = refreshed
        viewingVersion.value = updated.currentVersion
        editContent.value = viewingContent.value
      }
      return updated
    } finally {
      saving.value = false
    }
  }

  async function remove(item: ArtifactBrowserItem): Promise<void> {
    const conversationId = options.conversationId()
    if (!conversationId) return
    await ArtifactService.Delete(conversationId, item.id)
    if (conversationId !== options.conversationId()) return
    if (currentId.value === item.id) {
      currentId.value = null
      detail.value = null
      detailRequest++
    }
    await reload()
  }

  watch(() => options.conversationId(), () => {
    listRequest++
    detailRequest++
    list.value = []
    currentId.value = null
    detail.value = null
    if (options.visible() && options.conversationId()) void reload()
  })
  watch([() => options.visible(), () => options.artifactId?.(), () => options.version?.()], async ([visible, artifactId, version]) => {
    if (!visible || !options.conversationId()) return
    if (!list.value.length) await reload()
    if (artifactId) await select(artifactId, version)
  }, { immediate: true })

  return {
    list, loading, saving, currentId, detail, viewingVersion, mode, editContent,
    versionOptions, viewingContent, reload, select, save, remove,
  }
}
