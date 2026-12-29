<script setup lang="ts">
/**
 * 聊天区（sheet 里的 .pane）：头部（头像、标题、副标题、操作）+ 群公告条 + 消息流 + 输入区（或只读提示），
 * 群聊右侧可以展开群信息栏，“更多”打开群设置抽屉。
 * 这是接 session 的容器：打开的会话、消息、成员、已读快照都从这里拿，动作也从这里发。
 * 已读：可见区域里最大的序号上报（页面可见时才算看过）；离开会话、页面隐藏由 session 补报。
 * 文件：选择、粘贴（先确认）、拖放到聊天区发送；没传完的文件在消息流末尾显示上传卡片，
 * 右侧可以展开传输列表（和群信息栏二选一）；图片点开看大图。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import {
  conversationTitle,
  formatFileSize,
  isImageFile,
  primaryMembership,
  readonlyText,
  type MessageFile,
  type StoredConversation,
} from '@im/core'
import { ConvForwardMaxMsgs, type ConvNotice, type TextContent } from '@im/protocol'
import SummaryCard from '../ai/SummaryCard.vue'
import WritePanel from '../ai/WritePanel.vue'
import { stopTask } from '../ai/chats'
import { closeSummary, hasUnread, isStarting, summarize, summaryOf } from '../ai/summary'
import { im } from '../client'
import ImDialog from '../components/ImDialog.vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { blockedOffline, connected, directOn, downAt, localImageId, receiveFile, receiveImage, receivingOf, resyncing, serverDown, userReachable } from '../im/direct'
import { aiAppId, aiProblem, aiStatus, aiTaskList, groupMayUsePublic, mayUsePublic, PUBLIC_NOTE, useAiStatus } from '../im/ai'
import { toast } from '../im/notify'
import { prefs } from '../im/prefs'
import {
  addStickerFromFile,
  addStickerFromMessage,
  deleteSticker,
  ensureStickers,
  loadStickers,
  moveSticker,
  sendSticker,
  stickers,
  stickersAdding,
  stickersFailed,
  stickersLoaded,
} from '../im/stickers'
import { presenceText, presenceTone, usePresence } from '../im/presence'
import {
  activeCaps,
  activeConversation,
  activeMembers,
  activeMessages,
  activeReads,
  avatarOf,
  book,
  locateMessage,
  meId,
  recallWindowMs,
  names,
  openConversation,
  openSearch,
  pickFilesIn,
  originalContent,
  originalText,
  recall,
  refreshCards,
  remindUnread,
  resend,
  sendText,
  setMuted,
  setPinned,
} from '../im/session'
import {
  cancelDownload,
  cancelUpload,
  downloadFile,
  downloadRecords,
  hasTransfers,
  isDownloaded,
  isInterrupted,
  pastedName,
  pauseUpload,
  resumeDownload,
  resumeUpload,
  savedPathOf,
  storedInOf,
  savePathTaken,
  sendFiles,
  transferPanelOpen,
  uploadSnapshots,
  uploads,
  uploadsOf,
  wasInstant,
} from '../im/transfers'
import Composer from './Composer.vue'
import ForwardDialog from './ForwardDialog.vue'
import { isDesktop } from '../desktop/bridge'
import { startCapture } from '../desktop/capture'
import { useDesktopDrop } from '../desktop/drop'
import { pickSavePath, revealFile } from '../desktop/download'
import { pickFiles, sendPaths } from '../desktop/files'
import DirectPanel from './DirectPanel.vue'
import AppInfoPanel from './AppInfoPanel.vue'
import GroupInfoPanel from './GroupInfoPanel.vue'
import GroupRobots from './GroupRobots.vue'
import ImageViewer from './ImageViewer.vue'
import MessageRow from './MessageRow.vue'
import { togglePerson } from '../contacts/card'
import RecordDialog from './RecordDialog.vue'
import SelectBar from './SelectBar.vue'
import TransferPanel from './TransferPanel.vue'
import VirtualList from './VirtualList.vue'
import { buildRows, uploadRows, withAiTasks, type MessageVM, type RowContext, type RowVM } from './rows'
import { useSelection } from './select'
import { useFreshCards } from './fresh-cards'
import { useQuote } from './quote'
import { useStream } from './stream'
import GroupFiles from '../files/GroupFiles.vue'
import SaveDialog from '../files/SaveDialog.vue'
import { openLink } from '../files/links'
import { appInfo, appSender, refreshApp } from '../im/apps'
import { openPreview, openSource } from '../preview/state'
import { tier } from '../shell/tier'

/** settingsOpen：群设置抽屉开着，盖住聊天区和右侧栏。抽屉在 MainShell 里，和从会话列表打开的是同一个。 */
defineProps<{ settingsOpen: boolean }>()
const emit = defineEmits<{ groupSettings: [convId: number, tab: 'members' | 'robots' | 'settings'] }>()

const conv = activeConversation
const desktop = isDesktop()
const caps = activeCaps
const convId = computed(() => conv.value?.id ?? 0)

// “今天 / 昨天”、能否提醒未读都跟当前时间有关：每分钟重算一次
const wallNow = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  clock = setInterval(() => (wallNow.value = Date.now()), 60_000)
})
onBeforeUnmount(() => {
  if (clock) clearInterval(clock)
})

useAiStatus(false)
/** 群里 @AI 助手（ai.md）：能发言的群才有；还不知道能不能用时先不提示。 */
const groupAi = computed(() =>
  caps.value?.isGroup && caps.value.canSend && aiAppId.value !== undefined && (aiStatus.value || serverDown.value) ? { problem: aiProblem('chat'), mayUsePublic: groupMayUsePublic.value } : undefined,
)

/** 会话总结：看过的都算已读了，所以没有未读时换成“总结今天”。文件传输助手里没什么可总结的，从会话列表里仍能发起。 */
const canSummarize = computed(() => !serverDown.value && !!aiStatus.value && !!caps.value?.active && conv.value?.type !== 'self')
const summaryRange = computed(() => (hasUnread(convId.value) ? 'unread' : 'today'))
const summary = computed(() => summaryOf(convId.value))

function forwardSummary(): void {
  const s = summary.value
  if (!s || blockedOffline()) return
  forwarding.value = { msgIds: [], summaryTask: s.taskId, mode: 'each', title: '转发总结', brief: `${s.title}：${s.lines[0]}` }
}

const rows = computed<RowVM[]>(() => {
  const group = conv.value?.type === 'group'
  const ctx: RowContext = {
    meId: meId.value,
    nameOf: names.value.nameOf,
    roleOf: names.value.roleOf,
    caps: caps.value,
    convType: conv.value?.type,
    reads: activeReads.value,
    serverNow: im.serverNow() - Date.now() + wallNow.value, // 和 wallNow 同一时刻的
    wallNow: wallNow.value,
    recallWindowMs: recallWindowMs.value,
    originalText,
    direct: conv.value ? { convType: conv.value.type, connected: connected.value, on: directOn.value, since: directOn.value || resyncing.value ? downAt.value : 0 } : undefined,
    localImage: desktop ? localImageId : undefined,
    appSender,
    ai: group ? { appId: aiAppId.value, group, canAsk: () => false } : undefined,
  }
  const messages = activeMessages.value
  // 还没传完的文件接在末尾（传完后换成消息）
  return [...withAiTasks(buildRows(messages, ctx), messages, group ? aiTaskList.value.filter((t) => t.convId === convId.value) : [], ctx), ...uploadRows(uploadsOf(convId.value))]
})

function rowKey(row: (typeof rows.value)[number]): string {
  return row.key
}

function fileStateOf(row: RowVM) {
  if (row.kind !== 'message' || !row.file) return undefined
  return {
    direct: row.localFile && { ...row.localFile, receiving: receivingOf(convId.value, row.key) },
    instant: row.mine && wasInstant(row.key), downloaded: isDownloaded(row.file.id), interrupted: isInterrupted(row.file.id), saved: !!savedPathOf(row.file.id), stored: storedInOf(row.file.id) }
}

// ---- 滚动、定位、已读 ----

const { list, highlightKey, unseen, visible, targetKey, onReachTop, onShort, onReached, onBottom, onRange, scrollBottom } = useStream(conv, rows)

// 屏幕上的卡片：打开会话、滚动到时重新取一次最新内容
useFreshCards(() => ({
  convId: convId.value,
  online: connected.value,
  ids: rows.value.slice(visible.value[0], visible.value[1] + 1).flatMap((r) => (r.kind === 'message' && r.app?.kind === 'card' && r.seq !== undefined ? [r.key] : [])),
}), refreshCards)

// ---- 头部 ----

const peerId = computed(() => (conv.value?.type === 'direct' ? conv.value.peer_user?.id : undefined))
usePresence(() => (peerId.value !== undefined ? [peerId.value] : []))

/** 单聊对方的状态（原型 FileTransfer）；还没取到、服务器断开时没有。 */
const peerState = computed(() => {
  const id = peerId.value
  if (id === undefined) return undefined
  if (book.user(id)?.disabled) return { text: '已停用', tone: 's-neu' }
  const text = presenceText(id)
  return text ? { text, tone: presenceTone(id) } : undefined
})

/** 应用会话、AI 对话要经过服务器，降级时不能发。 */
const appOffline = computed(() => serverDown.value && conv.value?.type === 'app')
const canSend = computed(() => !!caps.value?.canSend && !appOffline.value)
const readonlyLabel = computed(() => (appOffline.value ? '服务器恢复后可用' : readonlyText(caps.value?.readonlyReason)))
/** 降级时单聊对方连不连得上。 */
const directPeer = computed(() => (directOn.value && conv.value?.type === 'direct' ? (userReachable(peerId.value) ? '局域网直连 · 对方在线' : '局域网直连 · 对方不在线，上线后自动送达') : ''))

/** 应用通知会话（AI 对话除外）。 */
const isApp = computed(() => conv.value?.type === 'app' && (conv.value.peer_app_id === undefined || conv.value.peer_app_id !== aiAppId.value))

const subtitle = computed(() => {
  const c = conv.value
  if (!c) return ''
  switch (c.type) {
    case 'group':
      // 已退出、被移出、已解散：人数没有意义（解散后是 0），只说明现状
      if (caps.value && !caps.value.active) return readonlyLabel.value ?? '群聊'
      return `${c.member_count ?? activeMembers.value.length} 人 · ${groupAi.value && !groupAi.value.problem ? '群里 @AI 助手 即可提问' : caps.value?.isDeptGroup ? '部门群' : '群聊'}`
    case 'direct': {
      const user = c.peer_user ? book.user(c.peer_user.id) : undefined
      const membership = user ? primaryMembership(user) : undefined
      return [peerState.value?.text, membership?.title, membership && book.dept(membership.dept_id)?.name].filter(Boolean).join(' · ')
    }
    case 'self':
      return '在本机和手机之间传文件'
    default:
      return isApp.value ? appInfo(c.peer_app_id)?.desc || '应用通知' : 'AI 助手'
  }
})

function faceShape(c: StoredConversation | undefined): 'person' | 'square' | 'ai' | 'file' {
  if (!c) return 'square'
  if (c.type === 'direct') return 'person'
  if (c.type === 'self') return 'file'
  if (c.type === 'app' && c.peer_app_id === aiAppId.value) return 'ai'
  return 'square'
}

const notice = computed(() => (conv.value?.notice ? (conv.value.notice as ConvNotice) : undefined))

// ---- 群信息栏、群设置 ----

/** 1K 以下的窗口默认收起群信息栏，点标题栏上的按钮可以打开；换会话、窗口档位变化时回到默认。 */
const infoByDefault = computed(() => tier.value !== 'narrow')
const showInfo = ref(infoByDefault.value)
watch(infoByDefault, (on) => (showInfo.value = on))

watch(
  () => conv.value?.id,
  () => {
    showInfo.value = infoByDefault.value
  },
)

/** 右侧栏：传输列表展开时盖过群信息栏。 */
const aside = computed<'transfers' | 'direct' | 'info' | 'app' | undefined>(() => {
  if (transferPanelOpen.value) return 'transfers'
  if (!showInfo.value) return undefined
  // 降级时和补传时，所有会话都显示“直连状态”（浏览器端不能直连，没有）
  if (desktop && (serverDown.value || resyncing.value)) return 'direct'
  return caps.value?.isGroup ? 'info' : isApp.value ? 'app' : undefined
})
// 应用改名、停用没有推送：打开应用信息、开着时换到另一个应用，都重新查一次
watch(() => (aside.value === 'app' ? conv.value?.peer_app_id : undefined), refreshApp, { immediate: true })
const infoName = computed(() => (desktop && (serverDown.value || resyncing.value) ? '直连状态' : isApp.value ? '应用信息' : '群信息'))
const infoOpen = computed(() => aside.value !== undefined && aside.value !== 'transfers')

function toggleInfo(): void {
  if (infoOpen.value) {
    showInfo.value = false
  } else {
    showInfo.value = true
    transferPanelOpen.value = false
  }
}

function openSettings(tab: 'members' | 'robots' | 'settings'): void {
  if (conv.value) emit('groupSettings', conv.value.id, tab)
}

// ---- 发送 ----

const composer = ref<{ reedit: (content: TextContent) => string | undefined; focus: () => void; pickFiles: () => void; closeWriting: () => void }>()
const { quoted: quoteMsg, take: takeQuote } = useQuote(convId, activeMessages)
const quoteVm = computed<MessageVM | null>(() => {
  const msg = quoteMsg.value
  if (!msg) return null
  const row = rows.value.find((r) => r.key === msg.id)
  return row?.kind === 'message' ? row : null
})

async function onSend(text: string, opts: { mentions: number[]; mentionAll: boolean; mentionAi: boolean }): Promise<void> {
  await sendText(text, { ...opts, quote: takeQuote() })
  scrollBottom()
}

function startQuote(vm: MessageVM): void {
  quoteMsg.value = activeMessages.value.find((m) => m.id === vm.key)
  composer.value?.focus()
}

function reedit(_text: string, msgId: string): void {
  const content = originalContent(msgId)
  if (!content || !composer.value) return
  const problem = composer.value.reedit(content)
  if (problem) return void toast(problem, 'warn')
  // 原来引用的也放回来；已经另外选了引用的不换
  quoteMsg.value ??= activeMessages.value.find((m) => m.id === content.quote?.msg_id && !m.recalled)
}

// ---- 文件：选择、粘贴、拖放、下载、看大图 ----

const maxFileText = ref('4 GB')
onMounted(() => {
  void uploads.policy().then((p) => {
    if (p?.max_file_size) maxFileText.value = formatFileSize(p.max_file_size)
  })
})

async function onFiles(files: File[]): Promise<void> {
  if (!convId.value) return
  await sendFiles(convId.value, files)
  scrollBottom()
}

/** 从通讯录点“发文件”进来：输入框出来后直接弹出选文件。浏览器只在刚点过之后才让弹，过了就说明去哪里点。 */
watch(
  [pickFilesIn, composer],
  () => {
    if (!pickFilesIn.value) return
    const ok = pickFilesIn.value === convId.value && canSend.value
    if (ok && !composer.value) return
    pickFilesIn.value = 0
    if (!ok) return
    if (!desktop && navigator.userActivation?.isActive === false) toast('点输入框下面的“发送文件”选择要发的文件')
    else composer.value?.pickFiles()
  },
  { immediate: true, flush: 'post' },
)

// ---- 桌面端：系统的选择文件对话框、拖进窗口的文件，都按本机路径上传（重启后能接着传） ----
const pane = ref<HTMLElement>()

async function onPaths(target: number, paths: string[]): Promise<void> {
  if (!paths.length || !target) return
  if (await sendPaths(target, paths)) scrollBottom()
}

async function onPickNative(): Promise<void> {
  const target = convId.value
  await onPaths(target, await pickFiles().catch(() => [] as string[]))
}

/** 截图只有桌面端有（Rust 截屏，遮罩窗口里框选标注）；浏览器里点了给个说明（待确认）。 */
function onCapture(): void {
  if (desktop) startCapture()
  else toast('截图只在桌面端提供')
}

useDesktopDrop({
  target: () => pane.value,
  canDrop: () => canSend.value,
  over: (v) => (dragging.value = v),
  drop: (paths) => void onPaths(convId.value, paths),
})

// ---- 收藏表情 ----

const stickerState = computed(() => ({
  items: stickers.value,
  loaded: stickersLoaded.value,
  failed: stickersFailed.value,
  adding: stickersAdding.value,
}))

/** 切到“收藏”页：取过且没过期时不再取；第一次失败后点“重试”马上再取。 */
function onNeedStickers(): void {
  if (stickersFailed.value) void loadStickers()
  else ensureStickers()
}

async function onSendSticker(s: (typeof stickers.value)[number]): Promise<void> {
  if (!convId.value) return
  await sendSticker(convId.value, s)
  scrollBottom()
}

/** 粘贴的截图或文件：确认后发送（原型没画，待确认）。 */
const pasted = shallowRef<{ files: File[]; names: string[]; preview?: string } | null>(null)

function onPasteFiles(files: File[]): void {
  const now = new Date()
  const names = files.map((f) => pastedName(f, now))
  const single = files.length === 1 && isImageFile(names[0]!, files[0]!.type)
  closePasted()
  pasted.value = { files, names, preview: single ? URL.createObjectURL(files[0]!) : undefined }
}

function closePasted(): void {
  if (pasted.value?.preview) URL.revokeObjectURL(pasted.value.preview)
  pasted.value = null
}

async function confirmPasted(): Promise<void> {
  const p = pasted.value
  closePasted()
  if (!p || !convId.value) return
  await sendFiles(convId.value, p.files, p.names)
  scrollBottom()
}

/** 拖放：拖着文件进入聊天区时盖一层提示，松开就发送；文件夹不能直接发。 */
const dragging = ref(false)
let dragDepth = 0

function hasFiles(e: DragEvent): boolean {
  return !!e.dataTransfer && Array.from(e.dataTransfer.types).includes('Files')
}

function onDragEnter(e: DragEvent): void {
  if (!hasFiles(e) || !canSend.value) return
  e.preventDefault()
  dragDepth++
  dragging.value = true
}

function onDragOver(e: DragEvent): void {
  if (!hasFiles(e)) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = canSend.value ? 'copy' : 'none'
}

function onDragLeave(e: DragEvent): void {
  if (!dragging.value) return
  e.preventDefault()
  dragDepth = Math.max(0, dragDepth - 1)
  if (!dragDepth) dragging.value = false
}

function onDrop(e: DragEvent): void {
  if (!hasFiles(e)) return
  e.preventDefault()
  dragDepth = 0
  dragging.value = false
  if (!canSend.value) return
  const items = Array.from(e.dataTransfer?.items ?? [])
  const folders = items.filter((it) => it.kind === 'file' && it.webkitGetAsEntry?.()?.isDirectory).length
  if (folders) toast('不能直接发送文件夹，请先压缩成一个文件再发送', 'warn', 4000)
  const files = items
    .filter((it) => it.kind === 'file' && !it.webkitGetAsEntry?.()?.isDirectory)
    .map((it) => it.getAsFile())
    .filter((f): f is File => !!f)
  if (files.length) void onFiles(files)
}

async function onDownload(vm: MessageVM): Promise<void> {
  // 服务器上还没有的：直接向对方取
  const msg = vm.localFile?.canReceive ? activeMessages.value.find((m) => m.id === vm.key) : undefined
  if (msg && vm.file) {
    // 发来的客户端不一定照策略查过
    if (await uploads.check(vm.file)) return void toast('管理员不允许接收这种文件', 'warn', 4000)
    if (msg.kind === 'image' && (await receiveImage(msg))) return
    // 接着收上次没收完的：位置早就选好了，没有地方可以换；和下载撞上时后存的那个会换名
    const saving = msg.p2p?.saving
    const path = saving ?? (await pickSavePath(vm.file.name))
    if (path && (saving || !savePathTaken(path))) await receiveFile(msg, path)
    return
  }
  if (blockedOffline()) return
  if (vm.file) void downloadFile(vm.file)
}

/** 桌面端：打开已下载文件所在的文件夹。 */
function onReveal(vm: MessageVM): void {
  const path = vm.localFile?.path ?? (vm.file ? savedPathOf(vm.file.id) : undefined)
  if (path) void revealFile(path)
}

/** 看大图：本会话里已加载的图片按消息顺序排，从点的那张开始。 */
const viewer = shallowRef<{ images: MessageFile[]; start: number } | null>(null)

function openImage(vm: MessageVM): void {
  const list = rows.value.filter((r): r is MessageVM => r.kind === 'message' && r.file?.kind === 'image' && !!r.file.id)
  const start = list.findIndex((r) => r.key === vm.key)
  if (start < 0) return
  viewer.value = { images: list.map((r) => r.file!), start }
}

/** 在线预览文件消息：标题下面写会话和发送人。 */
function onPreview(vm: MessageVM): void {
  if (vm.file && conv.value) openPreview({ file: vm.file, info: conversationTitle(conv.value) })
}

/** 打开的聊天记录。 */
const record = shallowRef<{ title: string; content: unknown }>()

function openRecord(vm: MessageVM): void {
  const msg = activeMessages.value.find((m) => m.id === vm.key)
  if (msg && vm.record) record.value = { title: vm.record.title, content: msg.content }
}

// ---- 转发、多选 ----

const forwarding = shallowRef<{ msgIds: string[]; summaryTask?: string; mode: 'each' | 'merged'; title: string; brief: string }>()

/** 转发一条：应用、机器人发的只能包成聊天记录，注明来源。 */
function forwardOne(vm: MessageVM): void {
  if (vm.forward === 'none' || blockedOffline()) return
  const merged = vm.forward === 'merged'
  const brief = `${vm.senderName}：${vm.text}`
  forwarding.value = { msgIds: [vm.key], mode: merged ? 'merged' : 'each', title: '转发', brief: merged ? `${brief}（以聊天记录的形式转发）` : brief }
}

const selection = useSelection(() => rows.value)
const { active: selecting, keys: selectedKeys, picked, mergedOnly } = selection

function toggleSelect(vm: MessageVM): void {
  if (!selection.toggle(vm.key)) toast(`一次最多选 ${ConvForwardMaxMsgs} 条`, 'warn')
}

function forwardPicked(mode: 'each' | 'merged'): void {
  const n = picked.value.length
  if (!n || blockedOffline()) return
  forwarding.value = {
    msgIds: picked.value.map((m) => m.key),
    mode,
    title: mode === 'each' ? '逐条转发' : '合并转发',
    brief: mode === 'each' ? `${n} 条消息，按原来的顺序逐条发出，发送者是你` : `${n} 条消息，合并成一条聊天记录`,
  }
}

/** Esc 退出多选；上面开着弹窗时归弹窗。 */
function onSelectKey(e: KeyboardEvent): void {
  if (e.key !== 'Escape' || forwarding.value || document.querySelector('[aria-modal="true"]')) return
  e.preventDefault()
  selection.stop()
}
watch(selecting, (on) => {
  if (on) document.addEventListener('keydown', onSelectKey)
  else document.removeEventListener('keydown', onSelectKey)
})
onBeforeUnmount(() => document.removeEventListener('keydown', onSelectKey))

/** 正在选存到文件库哪里的文件。 */
const saving = shallowRef<MessageFile>()

watch(convId, () => {
  // 输入区按会话重建：光标原来在输入框里的（例如点系统提醒换过来），换完还放在新的里面
  if (document.activeElement?.id === 'composer') void nextTick(() => composer.value?.focus())
  closePasted()
  saving.value = undefined
  viewer.value = null
  record.value = undefined
  forwarding.value = undefined
  selection.stop()
  composer.value?.closeWriting()
  dragging.value = false
  dragDepth = 0
})

onBeforeUnmount(closePasted)

function openTransferConv(id: number): void {
  if (id !== convId.value) void openConversation(id)
}

</script>

<template>
  <template v-if="conv">
    <main
      ref="pane"
      class="pane chat-pane"
      :inert="settingsOpen"
      @dragenter="onDragEnter"
      @dragover="onDragOver"
      @dragleave="onDragLeave"
      @drop="onDrop"
    >
      <header class="pnh">
        <ImFace
          :name="conversationTitle(conv)"
          :shape="faceShape(conv)"
          :icon="conv.type === 'app' ? appSender('app', conv.peer_app_id).icon : undefined"
          :size="40"
          :user="peerId !== undefined ? { id: peerId, avatar_ver: avatarOf(peerId) } : undefined"
        />
        <div class="tt">
          <h2>
            {{ conversationTitle(conv) }}
            <span
              v-if="isApp"
              class="tg"
            >应用</span>
            <ImIcon
              v-if="conv.muted"
              name="mute"
              :size="16"
              aria-label="已免打扰"
            />
          </h2>
          <p
            v-if="directPeer"
            class="onl"
          >
            <ImIcon
              name="direct"
              :size="14"
              :class="{ on: userReachable(peerId) }"
            />{{ directPeer }}
          </p>
          <p
            v-else
            class="num ell"
            :title="peerState && subtitle"
          >
            <i
              v-if="peerState"
              class="dot"
              :class="peerState.tone"
              aria-hidden="true"
            />{{ subtitle }}
          </p>
        </div>
        <div class="act cha">
          <button
            v-if="hasTransfers"
            type="button"
            class="ib"
            :aria-label="transferPanelOpen ? '收起传输列表' : '传输列表'"
            :title="transferPanelOpen ? '收起传输列表' : '传输列表'"
            :aria-pressed="transferPanelOpen"
            @click="transferPanelOpen = !transferPanelOpen"
          >
            <ImIcon
              name="transfer"
              :size="20"
            />
          </button>
          <template v-if="canSummarize">
            <span
              v-if="aiProblem('summary') || mayUsePublic('summary')"
              class="sumn ell"
              :title="aiProblem('summary') ?? PUBLIC_NOTE"
            >{{ aiProblem('summary') ?? PUBLIC_NOTE }}</span>
            <button
              v-if="!aiProblem('summary')"
              type="button"
              class="btn btn-ai"
              @click="summarize(convId, summaryRange)"
            >
              <ImIcon
                name="spark"
                :size="16"
              />
              {{ isStarting(convId) ? '正在总结…' : summaryRange === 'unread' ? '总结未读' : '总结今天' }}
            </button>
          </template>
          <button
            v-if="caps?.isGroup || isApp"
            type="button"
            class="ib"
            aria-label="搜索聊天记录"
            title="搜索聊天记录"
            @click="openSearch({ convId })"
          >
            <ImIcon
              name="search"
              :size="20"
            />
          </button>
          <button
            v-if="caps?.isGroup || isApp || infoName === '直连状态'"
            type="button"
            class="ib"
            :aria-label="`${infoOpen ? '收起' : '展开'}${infoName}`"
            :title="`${infoOpen ? '收起' : '展开'}${infoName}`"
            :aria-pressed="infoOpen"
            @click="toggleInfo"
          >
            <ImIcon
              name="info"
              :size="20"
            />
          </button>
          <button
            v-if="caps?.isGroup"
            type="button"
            class="ib"
            aria-label="更多"
            title="群设置"
            @click="openSettings('members')"
          >
            <ImIcon
              name="more"
              :size="20"
            />
          </button>
        </div>
      </header>

      <div
        v-if="notice?.text"
        class="ntc"
        :title="notice.text"
      >
        <ImIcon
          name="notice-horn"
          :size="16"
        />
        <span class="lb">群公告</span>
        <span class="ell">{{ notice.text }}</span>
      </div>

      <div
        v-if="conv.mute_all && caps?.canSend"
        class="ntc"
      >
        <ImIcon
          name="info"
          :size="16"
        />
        <span class="ell">全员禁言中，只有群主和群管理员可以发言</span>
      </div>

      <div class="cbody">
        <SummaryCard
          v-if="summary"
          :vm="summary"
          @stop="stopTask(summary.taskId)"
          @retry="summary.retry && summarize(convId, summary.retry.range)"
          @forward="forwardSummary"
          @close="closeSummary(convId)"
        />
        <VirtualList
          :key="conv.id"
          ref="list"
          :items="rows"
          :item-key="rowKey"
          :estimate="72"
          :target-key="targetKey"
          :floating="(row) => row.kind === 'date'"
          class="stream"
          @reach-top="onReachTop"
          @short="onShort"
          @range="onRange"
          @bottom="onBottom"
          @reached="onReached"
        >
          <template #default="{ item }">
            <MessageRow
              :vm="item"
              :avatar-of="avatarOf"
              :name-of="names.nameOf"
              :highlight="item.key === highlightKey"
              :now="wallNow"
              :file-state="fileStateOf(item)"
              :selecting="selecting"
              :selected="selecting && selectedKeys.has(item.key)"
              @person="togglePerson"
              @quote="startQuote"
              @recall="(vm) => recall(convId, vm.key)"
              @reedit="reedit"
              @resend="(vm) => resend(convId, vm.key)"
              @stop-ai="stopTask"
              @remind="(vm, ids) => remindUnread(vm.key, ids ?? vm.read?.unread)"
              @locate="(seq, msgId) => locateMessage(convId, seq, msgId)"
              @preview="onPreview"
              @store="(vm) => blockedOffline() || (saving = vm.file)"
              @open-link="openLink"
              @source="openSource"
              @select="(vm) => selection.start(vm.key)"
              @toggle="toggleSelect"
              @open-image="openImage"
              @open-record="openRecord"
              @forward="forwardOne"
              @download="onDownload"
              @reveal="onReveal"
              @pause-upload="pauseUpload"
              @resume-upload="resumeUpload"
              @cancel-upload="cancelUpload"
              @add-sticker="(vm) => addStickerFromMessage(vm.file?.id ?? 0)"
            />
          </template>
        </VirtualList>
        <button
          v-if="unseen"
          type="button"
          class="new-msgs num"
          @click="scrollBottom"
        >
          <ImIcon
            name="chevron-down"
            :size="16"
          />
          {{ unseen }} 条新消息
        </button>
      </div>

      <SelectBar
        v-if="selecting"
        :count="picked.length"
        :merged-only="mergedOnly"
        @each="forwardPicked('each')"
        @merged="forwardPicked('merged')"
        @cancel="selection.stop()"
      />
      <!-- 多选时只是藏起来，没发的草稿还在 -->
      <Composer
        v-if="canSend"
        v-show="!selecting"
        :key="convId"
        ref="composer"
        :conv-id="convId"
        :members="caps?.isGroup ? activeMembers : []"
        :name-of="names.nameOf"
        :avatar-of="avatarOf"
        :can-mention-all="!!caps?.canMentionAll"
        :ai="groupAi"
        :quote="quoteVm"
        :send-key="prefs.sendKey"
        :files-on="transferPanelOpen"
        :native-pick="desktop"
        :offline="serverDown ? (directOn ? 'direct' : 'queue') : undefined"
        :writing="aiStatus || serverDown ? { problem: aiProblem('writing') } : undefined"
        :max-file-text="maxFileText"
        :stickers="stickerState"
        @send="onSend"
        @cancel-quote="quoteMsg = undefined"
        @files="onFiles"
        @pick-native="onPickNative"
        @capture="onCapture"
        @history="openSearch({ convId })"
        @paste-files="onPasteFiles"
        @send-sticker="onSendSticker"
        @add-sticker="addStickerFromFile"
        @delete-sticker="deleteSticker"
        @move-sticker="moveSticker"
        @need-stickers="onNeedStickers"
      >
        <template #writing="{ close, ...panel }">
          <WritePanel
            :conv-id="convId"
            v-bind="panel"
            @close="close"
          />
        </template>
      </Composer>
      <div
        v-else
        v-show="!selecting"
        class="cmp"
      >
        <div
          class="cbox ro"
          role="status"
        >
          <ImIcon
            :name="caps?.isGroup ? 'lock' : 'info'"
            :size="16"
          />
          <span>{{ readonlyLabel || '这个会话不能发消息' }}</span>
        </div>
      </div>

      <div
        v-if="dragging"
        class="drop"
        aria-hidden="true"
      >
        <div class="dropb">
          <ImIcon
            name="send-file"
            :size="28"
          />
          <b>松开鼠标，发送给“{{ conversationTitle(conv) }}”</b>
          <span>单个文件最大 {{ maxFileText }}</span>
        </div>
      </div>

      <ImDialog
        v-if="pasted"
        :title="`发送给“${conversationTitle(conv)}”`"
        confirm-text="发送"
        @confirm="confirmPasted"
        @cancel="closePasted"
      >
        <figure
          v-if="pasted.preview"
          class="pv"
        >
          <img
            :src="pasted.preview"
            :alt="pasted.names[0]"
          >
          <figcaption class="num">
            {{ pasted.names[0] }} · {{ formatFileSize(pasted.files[0]!.size) }}
          </figcaption>
        </figure>
        <ul
          v-else
          class="pl"
        >
          <li
            v-for="(f, i) in pasted.files"
            :key="i"
          >
            <span class="ell">{{ pasted.names[i] }}</span>
            <span class="num">{{ formatFileSize(f.size) }}</span>
          </li>
        </ul>
      </ImDialog>
    </main>

    <TransferPanel
      v-if="aside === 'transfers'"
      :inert="settingsOpen"
      :uploads="uploadSnapshots"
      :downloads="downloadRecords"
      @close="transferPanelOpen = false"
      @open="openTransferConv"
      @resume="resumeDownload"
      @cancel="cancelDownload"
    />
    <DirectPanel
      v-else-if="aside === 'direct'"
      :inert="settingsOpen"
      @close="showInfo = false"
    />
    <AppInfoPanel
      v-else-if="aside === 'app'"
      :inert="settingsOpen"
      :name="conversationTitle(conv)"
      :icon="appSender('app', conv.peer_app_id).icon"
      :app="appInfo(conv.peer_app_id)"
      :muted="!!conv.muted"
      @close="showInfo = false"
      @update:muted="setMuted(convId, $event)"
    />
    <GroupInfoPanel
      v-else-if="aside === 'info' && caps"
      :inert="settingsOpen"
      :conv="conv"
      :caps="caps"
      :members="activeMembers"
      :me-id="meId"
      :name-of="names.nameOf"
      :avatar-of="avatarOf"
      @person="(user, anchor) => togglePerson(user.id, user.display_name, anchor)"
      @close="showInfo = false"
      @edit-notice="openSettings('settings')"
      @manage="openSettings('members')"
      @update:muted="setMuted(convId, $event)"
      @update:pinned="setPinned(convId, $event)"
    >
      <template #files>
        <GroupFiles
          v-if="caps.active"
          :conv-id="convId"
          :dept="caps.isDeptGroup"
          :owner="caps.isOwner"
          @settings="openSettings('settings')"
        />
      </template>
      <template #robots>
        <GroupRobots
          v-if="caps.active"
          :conv-id="convId"
          :online="connected"
          @manage="openSettings('robots')"
        />
      </template>
    </GroupInfoPanel>

    <SaveDialog
      v-if="saving"
      :file="saving"
      :conv="conv"
      @close="saving = undefined"
    />

    <ForwardDialog
      v-if="forwarding"
      :conv-id="convId"
      v-bind="forwarding"
      @sent="selection.stop()"
      @close="forwarding = undefined"
    />

    <RecordDialog
      v-if="record"
      :title="record.title"
      :content="record.content"
      :conv="conv"
      @close="record = undefined"
    />

    <ImageViewer
      v-if="viewer"
      :images="viewer.images"
      :start="viewer.start"
      @close="viewer = null"
      @download="downloadFile"
    />
  </template>
</template>

<style scoped>
.onl {
  display: flex;
  align-items: center;
  gap: 6px;
}
.onl svg.on {
  color: var(--ok-tx);
}
.num .dot {
  display: inline-block;
  margin-right: 6px;
  vertical-align: 2px;
}
.pnh h2 > :last-child {
  color: var(--ink3);
}
.cha {
  gap: 4px;
}
.cha .btn {
  margin-right: 8px;
}
.sumn {
  max-width: 260px;
  margin-right: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.ntc {
  flex: 0 0 40px;
  padding: 0 24px;
  border-bottom: 1px solid var(--hl);
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.ntc > :first-child {
  flex: none;
  color: var(--ink3);
}
.ntc .lb {
  margin-right: 4px;
}
.cbody {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
/* 消息流：顶部 16px 渐隐（原型 .stream） */
.cbody :deep(.vl) {
  padding: 16px 0;
  -webkit-mask-image: linear-gradient(180deg, transparent 0, #000 16px);
  mask-image: linear-gradient(180deg, transparent 0, #000 16px);
}
.new-msgs {
  position: absolute;
  left: 50%;
  bottom: 12px;
  transform: translateX(-50%);
  height: 28px;
  padding: 0 12px 0 8px;
  border: 1px solid var(--btn-ln);
  border-radius: var(--r-pill);
  background: var(--ovl);
  box-shadow: 0 0 0 1px var(--ovl-ln), var(--pop-sh);
  color: var(--link);
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
/* 不能发消息时的说明条：外形同输入框（.cbox 的样式在 Composer 里，管不到这里） */
.cmp {
  flex: none;
  padding: 4px 24px 20px;
}
.cbox.ro {
  padding: 12px 16px;
  border: 1px solid var(--cbox-ln);
  border-radius: var(--r-card);
  background: var(--cbox);
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
  cursor: not-allowed;
}
.cbox.ro > :first-child {
  color: var(--ink3);
}
.chat-pane {
  position: relative;
}
/* 拖放提示：盖住整个聊天区 */
.drop {
  position: absolute;
  inset: 0;
  z-index: 30;
  background: color-mix(in srgb, var(--sheet) 88%, transparent);
  display: flex;
  align-items: center;
  justify-content: center;
  pointer-events: none;
}
.drop::before {
  content: '';
  position: absolute;
  inset: 8px;
  border: 2px dashed var(--bl-ln);
  border-radius: var(--r-card);
}
.dropb {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  color: var(--ink3);
  font-size: 13px;
  line-height: 20px;
}
.dropb > :first-child {
  color: var(--link);
}
.dropb b {
  font-size: 16px;
  line-height: 24px;
  font-weight: 500;
  color: var(--ink);
}
/* 粘贴确认：图片预览或文件清单 */
.pv {
  margin: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
}
.pv img {
  max-width: 100%;
  max-height: 320px;
  border-radius: var(--r-ctl-sm);
  background: var(--gs);
}
.pv figcaption {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.pl {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 13px;
  line-height: 20px;
}
.pl li {
  display: flex;
  gap: 12px;
}
.pl li > :first-child {
  flex: 1;
  min-width: 0;
}
.pl .num {
  color: var(--ink3);
}
</style>
