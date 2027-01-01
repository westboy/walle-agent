/* 前端 API 唯一出口：重新导出 wails3 生成的绑定 + 定义 StreamEvent 类型。
 * 绑定生成命令：wails3 generate bindings -ts -d frontend/bindings ./...
 * 组件禁止直接 import frontend/bindings（工程契约 §3.3）。 */
/* 统一 API 出口：Wails v3 生成的绑定 + 事件订阅。
 * 绑定生成命令：wails3 generate bindings -ts -d frontend/bindings ./...
 * 生成文件勿手改；本文件是组件访问 API 的唯一入口。 */
export type { AttachmentInfo } from '../../bindings/walle-agent/internal/storage/index.js'
export type { CatalogModel, CatalogProvider, ModelCatalog, ModelMeta, ProviderTemplate } from '../../bindings/walle-agent/internal/provider/index.js'
export {
  type ProviderDTO,
  type ProviderInput,
  type CodexLoginDTO,
  type AttachmentStorageDTO,
  type AttachmentStorageInput,
  type TestResult,
  ChatService,
  ProjectService,
  PlanService,
  ConfigService,
  ProviderAuthService,
  MemoryService,
  SkillService,
  GoalService,
  TaskService,
  TrajectoryService,
  PluginService,
  MCPService,
  RAGService,
  UsageService,
  IMService,
  ArtifactService,
  RunResultService,
  CompareService,
  CompanionService,
  BrowserService,
  PingService,
  FileService,
  type ConversationDTO,
  type ConversationSummaryDTO,
  type ConversationPageDTO,
  type ConversationPageRequest,
  type ConversationTaskDTO,
  type TaskOperationSettlementDTO,
  type TaskContinueRequest,
  type LegacyTaskContinueRequest,
  type TaskContinueResult,
  type ProjectDTO,
  type WorkspaceRootDTO,
  type PlanDTO,
  type PlanVersionDTO,
  type PlanRunDTO,
  type MessageDTO,
  type MessageProgressDTO,
  type ProgressPartDTO,
  type ProgressCallDTO,
  type ProgressToolDetailDTO,
  type PartDTO,
  type PingResult,
  type SendResult,
  type FullAccessInput,
  type FullAccessAvailabilityDTO,
  type FullAccessPreviewDTO,
  type FullAccessRunDTO,
  type FullAccessSessionInput,
  type FullAccessSessionDTO,
  type SkillDTO,
  type MemoryDTO,
  type GoalDTO,
  type GoalBudgetInput,
  type GoalCriterionDTO,
  type GoalEvidenceDTO,
  type StartGoalInput,
  type TaskDTO,
  type RunEventDTO,
  type PluginDTO,
  type MCPServerDTO,
  type MCPTemplate,
  type PresetDTO,
  type FileEntryDTO,
  type FileAssetDTO,
  type FileListResultDTO,
  type FileSearchResultDTO,
  type FileContentDTO,
  type GitChangeDTO,
  type GitChangesDTO,
  type GitContextDTO,
  type GitDiffDTO,
  type WorkspaceExternalAppsDTO,
  type RunDetailDTO,
  type RunFullAccessDTO,
  type RunValidationDTO,
  type RunFileDTO,
  type RunArtifactDTO,
  type RunOutputsDTO,
  type RunSubagentDTO,
  type RunWorkItemDTO,
  type DocumentDTO,
  type ChunkDTO,
  type CompanionPositionDTO,
  type CompanionDesktopObservationDTO,
  type CompanionSettingsDTO,
  type CompanionSendResultDTO,
  type CompanionSnapshotDTO,
  type BrowserStatusDTO,
  type BrowserTabDTO,
  type BrowserSnapshotDTO,
  type BrowserSurfaceDTO,
  type BrowserSurfaceRectDTO,
  type DocumentDetailDTO,
  type ImportJobDTO,
  type ChatInputSubmitInput,
  type ChatInputSubmitResultDTO,
  type ChatQueueDTO,
  type ChatQueueItemDTO,
  type ChatQueueAttachmentDTO,
  type ChatQueueItemDetailDTO,
  type ChatQueueMutationResultDTO,
  type UpdateChatQueueItemInput,
  type MoveChatQueueItemInput,
  type DeleteChatQueueItemInput,
  type ClearChatQueueInput,
  type SetChatQueuePausedInput,
  type StopChatQueueCurrentInput,
} from '../../bindings/walle-agent/internal/services/index.js'

export type RunFileChangedPayload = {
  path: string
  source: string
  state: string
  added: number
  removed: number
  recorded: boolean
  batchId?: string
  callId?: string
}

export type StreamEvent = {
  conversationId: string
  messageId: string
  runId: string
  runSegmentId?: string
  type: string
  seq: number
  payload: any
  timestamp: number
}

export { Application, Browser, Dialogs, Events, System, Window } from '@wailsio/runtime'
