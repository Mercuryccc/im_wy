/**
 * @im/core：连接层与登录（acct-core-login 交付项）。
 *
 * IM 核心逻辑只写在这里、不依赖 Vue：连接层与登录在本交付项交付，
 * 同步引擎与消息状态（im-core-sync）、桌面端存储/传输适配与降级状态机
 * （im-desktop-store / offline-desktop-p2p）在后续交付项扩展。
 * 对外接口形状以技术设计「@im/core 对外接口」为准（文档未入库，届时对齐）。
 */

export {
  detectRuntime,
  createRuntime,
  type Transport,
  type Store,
  type Notifier,
  type Runtime,
  type RuntimeKind,
} from './runtime'
export { AuthApi } from './api'
export { DEFAULT_PASSWORD_POLICY, passwordRules, type PasswordRule } from './password'
export { appCopyText, appView, type AppView, type CardTone } from './app-content'
export { parseInline, parseMarkdown, webHref, type MdBlock, type MdInline } from './markdown'
export { probeServer, serverStateText, type ServerState } from './server-status'
export { RestClient, ApiError, type FetchLike, type RestClientOptions, type RequestOptions, type QueryValue } from './rest'
export { ConvApi } from './conv-api'
export { AiApi } from './ai-api'
export { AiTasks, aiCaption, aiEnded, aiModelSource, type AiTask, type AiTaskState } from './ai'
export { OrgApi } from './org-api'
export { SearchApi } from './search-api'
export {
  IMAGE_BOX,
  IMAGE_EXTENSIONS,
  STICKER_BOX,
  STICKER_EXTENSIONS,
  stickerProblem,
  stickerSizeError,
  downloadListText,
  fitImage,
  formatEta,
  formatSpeed,
  isImageFile,
  messageFile,
  downloadView,
  uploadView,
} from './media'
export type { DownloadView, MessageFile, UploadView } from './media'
export { FileApi } from './file-api'
export { forwardWay, forwardTargetError, forwardError, type ForwardWay } from './forward'
export { RECORD_PREVIEW_LINES, recordEntries, recordView, type RecordEntry, type RecordView } from './record'
export { SpaceApi } from './space-api'
export { NoticeApi } from './notice-api'
export { AppApi } from './app-api'
export { DeviceApi } from './device-api'
export { SsoApi } from './sso-api'
export { WorkbenchApi } from './workbench-api'
export {
  isNoticeGone,
  nextRemindAt,
  noticeErrorText,
  noticeScopeLabel,
  noticeScopeText,
  readPercent,
  unreadNames,
} from './notices'
export {
  SPACE_NAME_MAX,
  countText,
  kbView,
  parseAppLink,
  previewKind,
  quotaView,
  spaceCaps,
  spaceErrorText,
  spaceHint,
  spaceNameProblem,
  spaceNote,
  spaceTitle,
  stemLength,
  type AppLink,
  type PreviewKind,
  type SpaceCaps,
  staleCursor,
} from './spaces'
export { Sha256, sha256Hex, toHex } from './sha256'
export {
  HASH_READ_SLICE,
  blobSource,
  defaultFileHasher,
  hashInThread,
  hashInWorker,
  sha256Of,
  type FileHasher,
  type HashOptions,
  type UploadSource,
} from './file-hash'
export {
  CHUNK_RETRY_DELAYS,
  UploadManager,
  UploadTask,
  decodeBitmap,
  encodeBitmap,
  fileExtension,
  isTransient,
  uploadErrorText,
  uploadProblem,
  type UploadJournal,
  type UploadManagerOptions,
  type UploadPhase,
  type UploadPurpose,
  type UploadRecord,
  type UploadSnapshot,
  type UploadTarget,
} from './upload'
export {
  DownloadManager,
  DownloadMismatch,
  interruptReason,
  type DownloadManagerOptions,
  type DownloadPhase,
  type DownloadSink,
  type DownloadSnapshot,
} from './download'
export {
  SearchRunner,
  SEARCH_MAX_KEYWORD,
  SEARCH_TOTAL_CAP,
  HIGHLIGHT_START,
  HIGHLIGHT_END,
  normalizeKeyword,
  keywordProblem,
  splitHighlight,
  markKeyword,
  presetTimeRange,
  customTimeRange,
  formatResultTime,
  formatTotal,
  searchGroups,
  type HighlightPart,
  type SearchTimePreset,
  type SearchTimeRange,
  type SearchKind,
  type SearchStatus,
  type SearchBucket,
  type SearchCriteria,
  type SearchSnapshot,
  type SearchRunnerOptions,
  type SearchSource,
  type SearchPage,
} from './search'
export { OrgBook, primaryMembership, membershipIn, isListedUser } from './contacts'
export {
  UNKNOWN_MSG_TEXT,
  SELF_CONV_TITLE,
  UNKNOWN_USER_NAME,
  RECALL_WINDOW_MS,
  recallWindowText,
  conversationTitle,
  appNames,
  messageSummary,
  conversationPreview,
  senderLabel,
  messageTime,
  formatClock,
  formatListTime,
  formatMessageTime,
  dayLabel,
  systemMessageText,
  recallText,
  formatFileSize,
  fileBadge,
  conversationCaps,
  isConvActive,
  readonlyText,
  splitText,
  readStats,
  buildMessageRows,
  mentionNames,
  AI_NAME,
  answersMe,
  type ConvCaps,
  type MentionName,
  type MessageRow,
  type FileBadge,
  type SystemTextContext,
  type TextSegment,
} from './present'
export { WsRequestError, WsTransport, type WsStatus, type KickedInfo, type UpgradeInfo, type WsTransportOptions } from './ws'
export { createClient, isConnected, type ImClient, type ImState, type LanInfo, type CreateClientOptions } from './client'
export { HlcClock, parseHlc, encodeHlc, compareHlc, compareMessageOrder, type HlcValue } from './hlc'
export { uuid7, isUuid7 } from './uuid7'
export {
  createMemorySyncStore,
  type AskOptions,
  type SyncStore,
  type StoredConversation,
  type StoredMessage,
  type StoredContact,
  type MemberRead,
  type StoredPeer,
} from './store-adapter'
export {
  createDesktopSyncStore,
  createSecretStore,
  type DesktopSyncStore,
  type Invoke,
  type LocalSearchPage,
  type LocalSearchQuery,
} from './desktop-store'
export {
  SyncEngine,
  type SyncEngineOptions,
  type MessageSendStatus,
  type SendStateChange,
  type RemindEvent,
  type OutgoingMessage,
} from './sync'
export { DirectEngine, type DirectOptions } from './p2p/direct'
export { plainName } from './file-name'
export { TEXT_MAX } from './p2p/message'
export type { DirectInbox, DirectReceiving } from './p2p/files'
export type { ReachCount } from './p2p/reach'
export type { MembersAsk } from './p2p/trust'
export type { ResyncProgress } from './p2p/resync'
export {
  DirectError,
  type DirectCert,
  type DirectFetch,
  type DirectIdentity,
  type DirectLink,
  type DirectRequest,
  type DirectSighting,
  type DirectTarget,
  type InstallCert,
} from './p2p/link'
export type { LocalUsage, P2PState } from './store-adapter'
