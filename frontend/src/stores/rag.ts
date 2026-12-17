/* RAG 知识库 Store：文档列表、异步导入/重嵌入任务、取消与嵌入模型切换。
 * rag_document_status / rag_import_status 经 chat:event 到达；事件只触发刷新，
 * 任务终态与文档状态仍以服务端查询为准。 */
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { RAGService, Events, type DocumentDTO, type ImportJobDTO, type StreamEvent } from '@/api'

export type RagDocument = DocumentDTO
export type RagImportJob = ImportJobDTO

export const useRagStore = defineStore('rag', () => {
  const documents = ref<RagDocument[]>([])
  const jobs = ref<RagImportJob[]>([])
  const currentEmbeddingModel = ref('')
  const loading = ref(false)
  const importing = computed(() => jobs.value.some((job) => job.status === 'running'))

  async function load() {
    loading.value = true
    try {
      const [nextDocuments, model, nextJobs] = await Promise.all([
        RAGService.ListDocuments(),
        RAGService.CurrentEmbeddingModel(),
        RAGService.ListImportJobs(),
      ])
      documents.value = nextDocuments ?? []
      currentEmbeddingModel.value = model ?? ''
      jobs.value = nextJobs ?? []
    } finally {
      loading.value = false
    }
  }

  function upsertJob(job: RagImportJob) {
    const index = jobs.value.findIndex((item) => item.id === job.id)
    if (index < 0) jobs.value.unshift(job)
    else jobs.value[index] = job
  }

  async function startImport(path: string, replaceDuplicate = false) {
    const job = await RAGService.StartImport(path, replaceDuplicate)
    if (job) upsertJob(job)
    return job
  }

  async function startReplaceSource(path: string, documentId: string) {
    const job = await RAGService.StartReplaceSource(documentId, path)
    if (job) upsertJob(job)
    return job
  }

  async function startReembed(id: string) {
    const job = await RAGService.StartReembed(id)
    if (job) upsertJob(job)
    return job
  }

  async function startReembedAll() {
    const started = await RAGService.StartReembedAll()
    for (const job of started ?? []) upsertJob(job)
    return started ?? []
  }

  async function cancelImport(id: string) {
    const job = await RAGService.CancelImport(id)
    if (job) upsertJob(job)
    return job
  }

  async function remove(id: string) {
    await RAGService.DeleteDocument(id)
    await load()
  }

  async function setEmbeddingModel(modelRef: string) {
    await RAGService.SetEmbeddingModel(modelRef)
    currentEmbeddingModel.value = modelRef
    await load()
  }

  function applyDocStatus(event: StreamEvent) {
    if (event.type !== 'rag_document_status') return
    const payload = event.payload as {
      documentId?: string; name?: string; status?: string; chunkCount?: number
      error?: string; errorCode?: string; errorAction?: string
    }
    if (!payload?.documentId) return
    const document = documents.value.find((item) => item.id === payload.documentId)
    if (document) {
      if (payload.name) document.name = payload.name
      if (payload.status) document.status = payload.status
      if (typeof payload.chunkCount === 'number') document.chunkCount = payload.chunkCount
      if (payload.error !== undefined) document.error = payload.error
      if (payload.errorCode !== undefined) document.errorCode = payload.errorCode
      if (payload.errorAction !== undefined) document.errorAction = payload.errorAction
    }
    if (payload.status && payload.status !== 'pending') void load()
  }

  function applyImportStatus(event: StreamEvent) {
    if (event.type !== 'rag_import_status') return
    const job = event.payload as RagImportJob | undefined
    if (!job?.id) return
    upsertJob(job)
    if (job.status !== 'running') void load()
  }

  let unsubscribe: (() => void) | null = null
  function startListening() {
    if (unsubscribe) return
    unsubscribe = Events.On('chat:event', (event: any) => {
      const streamEvent = (event?.data ?? event) as StreamEvent
      applyDocStatus(streamEvent)
      applyImportStatus(streamEvent)
    })
  }

  function stopListening() {
    unsubscribe?.()
    unsubscribe = null
  }

  return {
    documents, jobs, currentEmbeddingModel, loading, importing,
    load, startImport, startReplaceSource, startReembed, startReembedAll, cancelImport, remove, setEmbeddingModel,
    startListening, stopListening,
  }
})
