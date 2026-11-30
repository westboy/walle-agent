/* RAG 知识库 Store：文档列表 / 导入 / 删除 / 嵌入模型切换 / 重新嵌入。
 * rag_document_status 事件经 chat:event 主题到达（internal/rag/store.go emitStatus），
 * 由本 store 自行订阅：conversation store 的 onStreamEvent 按活跃会话过滤，
 * 知识库页与对话页互斥展示，独立订阅避免耦合。 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { RAGService, Events, type StreamEvent } from '@/api'

/** 文档条目（与 RAGService.ListDocuments 返回元素同构，经 @/api 推导，避免直连绑定目录）。 */
export type RagDocument = Awaited<ReturnType<typeof RAGService.ListDocuments>>[number]

export const useRagStore = defineStore('rag', () => {
  const documents = ref<RagDocument[]>([])
  const currentEmbeddingModel = ref('')
  const loading = ref(false)
  const importing = ref(false)

  async function load() {
    loading.value = true
    try {
      documents.value = await RAGService.ListDocuments()
      currentEmbeddingModel.value = await RAGService.CurrentEmbeddingModel()
    } finally {
      loading.value = false
    }
  }

  /** 导入为同步流程（后端解析→分块→嵌入→落库后返回），完成后拉列表兜底。 */
  async function importDocument(path: string) {
    importing.value = true
    try {
      await RAGService.ImportDocument(path)
      await load()
    } finally {
      importing.value = false
    }
  }

  async function remove(id: string) {
    await RAGService.DeleteDocument(id)
    await load()
  }

  /** 切换嵌入模型：旧模型文档被后端标 stale，需刷新列表体现状态变化。 */
  async function setEmbeddingModel(modelRef: string) {
    await RAGService.SetEmbeddingModel(modelRef)
    currentEmbeddingModel.value = modelRef
    await load()
  }

  /** 重新嵌入：error 文档的重试与 stale 文档的修复走同一入口（原文件需仍可访问）。 */
  async function reembed(id: string) {
    await RAGService.ReembedDocument(id)
    await load()
  }

  // ---- rag_document_status 事件（{documentId, status, chunkCount, error?}）----
  function applyDocStatus(ev: StreamEvent) {
    if (ev.type !== 'rag_document_status') return
    const p = ev.payload as { documentId?: string; status?: string; chunkCount?: number; error?: string }
    if (!p?.documentId) return
    const doc = documents.value.find((d) => d.id === p.documentId)
    if (doc) {
      if (p.status) doc.status = p.status
      if (typeof p.chunkCount === 'number') doc.chunkCount = p.chunkCount
      if (p.error) doc.error = p.error
    } else {
      void load()
    }
  }

  let unsub: (() => void) | null = null
  function startListening() {
    if (unsub) return
    // Wails v3 回调收到的是 WailsEvent 包装 {name, data, sender}，StreamEvent 在 ev.data
    unsub = Events.On('chat:event', (ev: any) => applyDocStatus((ev?.data ?? ev) as StreamEvent))
  }
  function stopListening() {
    unsub?.()
    unsub = null
  }

  return {
    documents, currentEmbeddingModel, loading, importing,
    load, importDocument, remove, setEmbeddingModel, reembed,
    startListening, stopListening,
  }
})
