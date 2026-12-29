/**
 * 应用级会话：把连接层（im）、同步引擎（engine）和通讯录簿（book）接到界面上。
 *
 * 这里只有编排，不放界面：界面读下面的响应式镜像，动作都从这里发。
 * - 上线：对账会话、同步通讯录、重新声明正在看的会话（conv.watch 断线后失效）；
 * - 会话列表：置顶 / 免打扰 / 从列表移除经 REST 修改，再用引擎的本地应用保持一致（多端同步靠推送）；
 * - 打开会话：conv.watch + 补齐消息 + 取成员列表与已读快照；向上翻历史走 REST；
 *   离开消息页（＝关闭聊天区）或页面隐藏时声明不再看任何会话，回来时重新声明（ws.md「conv.watch」）；
 * - 新消息提醒：当前没在看的会话才提醒，免打扰的会话 @我 / 群公告仍提醒；
 * - 空闲上报（org.md）：页面不可见或 10 分钟没有操作算空闲，只在变化时上报。
 */
import { computed, reactive, ref, shallowRef, toRaw, watch } from 'vue'
import type { ConvBrief, ConvMember, ConvMemberRead, FilePolicyResponse, Frame, OrgSetPresenceRequest, OrgUpdateMeRequest, SystemContent, TextContent } from '@im/protocol'
import {
  ApiError,
  OrgBook,
  RECALL_WINDOW_MS,
  SearchRunner,
  SyncEngine,
  conversationCaps,
  conversationPreview,
  conversationTitle,
  isConvActive,
  messageSummary,
  messageTime,
  parseAppLink,
  senderLabel,
  systemMessageText,
  type AskOptions,
  type ConvCaps,
  type ImState,
  type MemberRead,
  type RemindEvent,
  type StoredConversation,
  type StoredMessage,
  answersMe,
  isConnected,
} from '@im/core'
import { im } from '../client'
import { invoke, isDesktop } from '../desktop/bridge'
import { desktopStore } from '../desktop/local-store'
import { aiAppId, askKb, keepAiApp, resumeAi, startAi, stopAi } from './ai'
import { appSender, clearApps, keepApps, refreshApps } from './apps'
import { clearDrafts } from '../chat/drafts'
import { clearImages } from './images'
import { askMembers, blockedOffline, cachedMembers, directOn, rememberMembers, serverDown, startDirect, stopDirect, viewDirect } from './direct'
import { beep, pushNotice, toast, toastError, type MessageNotice } from './notify'
import { prefs, quietNow } from './prefs'
import { presence, putPresence } from './presence'
import { markStickersStale, resetStickers, stickersChanged } from './stickers'
import { systemNotify, type SystemNotice } from './system-notify'
import { desktopHooks, messageSender, networkRestored, policyStore, resetTransfers } from './transfers'

export type View = 'messages' | 'ai' | 'contacts' | 'workbench' | 'files' | 'notices' | 'settings' | 'search'

export const engine = new SyncEngine({ client: im, store: desktopStore, fetchConversation: (id) => im.convs.get(id), nameOf: (id) => nameOf(id), askKb, prefetch: !!desktopStore })
// 上传完成的文件、图片经发送队列发出（transfers.ts）
messageSender.send = (convId, kind, content) => engine.sendMessage(convId, kind, content)
const POLICY_KEY = 'files.policy'
policyStore.load = async () => (await engine.store.getMeta(POLICY_KEY)) as FilePolicyResponse | undefined
policyStore.save = (p) => engine.store.putMeta(POLICY_KEY, p)
export const book = new OrgBook()

const state = reactive({
  meId: 0,
  /** 会话列表（已按置顶 + 活跃排序，不含从列表移除的）。 */
  conversations: [] as StoredConversation[],
  /** 通讯录更新计数：界面里用到姓名的计算属性依赖它（OrgBook 本身不是响应式的）。 */
  bookTick: 0,
  /** 当前会话的成员 / 已读快照更新计数。 */
  metaTick: 0,
  orgReady: false,
  orgFailed: false,
})

/** 连接状态的响应式镜像（im.state 本身不是响应式的）。 */
const netState = ref<ImState>(im.state)
im.onStateChange((s) => (netState.value = s))

const meRef = shallowRef(im.user)
const isAdmin = ref(false)

export const view = ref<View>('messages')
export const activeConvId = ref(0)
/** 当前会话的消息（按显示顺序）；只在会话激活期间有意义。 */
export const activeMessages = shallowRef<StoredMessage[]>([])
/** 个人设置里选中的分类（地址栏 #/settings/appear）。 */
export const settingsSection = ref('profile')
/** 文件库页的位置（地址栏 #/files/ 后面的部分，见 files/route.ts）。 */
export const filesPath = ref('')
/** 公告页的位置：`#/notices/` 后面的部分，见 notices/route.ts。 */
export const noticesPath = ref('')
/** 当前会话的成员（含角色）与已读快照；单聊、群聊在会话中时才有。 */
const meta = reactive<{ members: ConvMember[]; reads: ConvMemberRead[]; hasMore: boolean }>({ members: [], reads: [], hasMore: true })
/** 本人发的文字消息原文，连同 @ 和引用：撤回后“重新编辑”用，只在本机内存里保留。 */
const ownTexts = new Map<string, TextContent>()
/** 通讯录里取不到、但会话里出现过的人（单聊对方、群成员、被隐藏的同群的人）。 */
const extraNames = new Map<number, string>()
/** 虚拟列表要滚到的消息（提醒未读、引用回复跳转）。 */
export const locateTarget = shallowRef<{ key: string; seq: number } | undefined>(undefined)

export const me = meRef
export const connection = netState
export const connectionLabel = computed(() => {
  switch (netState.value) {
    case 'online':
      return '已连接'
    case 'connecting':
      return '正在连接…'
    case 'reconnecting':
      return '正在重新连接…'
    case 'degraded':
      return directOn.value ? '直连模式' : '服务器连接中断'
    case 'resyncing':
      return '补传中'
    case 'replaced':
      return '已断开'
    case 'upgrade-required':
      return '版本过低'
    default:
      return '未连接'
  }
})
export const canOpenAdmin = isAdmin

function nameOf(id: number): string | undefined {
  return book.userName(id) ?? extraNames.get(id)
}

/** 姓名、群角色的查找。界面里通过 names.value.xxx 调用，通讯录或成员表更新后会重新计算。 */
export const names = computed(() => {
  void state.bookTick
  void state.metaTick
  // 每条消息都要查：先建好表，不逐个去读响应式的成员
  const roles = new Map(toRaw(meta).members.map((m) => [m.user.id, m.role]))
  return {
    nameOf,
    roleOf: (id: number): string | undefined => roles.get(id),
  }
})

// ---- 会话列表 ----

export interface ConvEntry {
  /** ai：折叠后的“AI 助手”入口（conv 是最近的一个 AI 对话；还没有对话时 id 是 0）。 */
  kind: 'conv' | 'ai'
  conv: StoredConversation
  unread: number
}

function lastTime(conv: StoredConversation): number {
  const last = conv.last_msg as StoredMessage | undefined
  return last ? messageTime(last) : 0
}

/** 是不是 AI 对话；还不知道 AI 助手的应用 ID 时按普通应用会话算。 */
function isAiConv(conv: StoredConversation): boolean {
  return conv.type === 'app' && aiAppId.value !== undefined && conv.peer_app_id === aiAppId.value
}

/** AI 对话，最近的在前。 */
export const aiConvs = computed(() => state.conversations.filter(isAiConv).sort((a, b) => lastTime(b) - lastTime(a)))

/** 展示用的会话列表：AI 对话折叠成一个“AI 助手”入口（ai.md：未读求和，摘要取最近一个）。 */
export const convEntries = computed<ConvEntry[]>(() => {
  const list = state.conversations.filter((c) => !isAiConv(c)).map((conv): ConvEntry => ({ kind: 'conv', conv, unread: (conv.unread ?? 0) + (conv.unread_local ?? 0) }))
  if (aiAppId.value === undefined) return list
  // AI 对话不分置顶，入口按最近一个的时间排在置顶的后面；还没提问过的人也有这个入口，在最后
  const conv = aiConvs.value[0] ?? { id: 0, type: 'app', peer_app_id: aiAppId.value, max_seq: 0 }
  const entry: ConvEntry = { kind: 'ai', conv, unread: aiConvs.value.reduce((sum, c) => sum + (c.unread ?? 0), 0) }
  const at = list.findIndex((e) => !e.conv.pinned && lastTime(e.conv) < lastTime(conv))
  list.splice(at < 0 ? list.length : at, 0, entry)
  return list
})

/** 本人在的群里，从列表移除了、会话列表里没有的：通讯录和搜索里仍要找得到（convs.md「从列表移除」）。 */
const groupBriefs = shallowRef<ConvBrief[]>([])
export const unlistedGroups = computed<StoredConversation[]>(() => {
  void state.bookTick
  const listed = new Set(state.conversations.map((c) => c.id))
  return groupBriefs.value
    .filter((g) => !listed.has(g.id))
    .map((g) => ({ id: g.id, type: 'group', name: g.name, member_count: g.member_count, dept_id: book.deptOfGroup(g.id)?.id, status: 'active', max_seq: 0 }))
})
/** 本人在的全部群：会话列表里的在前。 */
export const myGroups = computed(() => [...state.conversations.filter((c) => c.type === 'group' && isConvActive(c)), ...unlistedGroups.value])

/** 取本人在的全部群；没取到就先用上次的。 */
async function loadMyGroups(): Promise<void> {
  if (!connected || !state.meId) return
  const epoch = engine.epoch
  try {
    const res = await im.convs.commonGroups({ user_id: state.meId })
    if (epoch === engine.epoch) groupBriefs.value = res.items
  } catch {
    /* 会话列表里的群照样有 */
  }
}

export const totalUnread = computed(() => convEntries.value.reduce((sum, e) => sum + e.unread, 0))
export const meId = computed(() => state.meId)
/** 通讯录更新计数：直接读 book 的计算属性依赖它（OrgBook 本身不是响应式的）。 */
export const bookTick = computed(() => state.bookTick)
/** 通讯录是否已取到（第一次上线后同步；接口没就绪时失败，通讯录给出重试）。 */
export const orgReady = computed(() => state.orgReady)
export const orgFailed = computed(() => state.orgFailed)
export { aiAppId }
/** 某个人的头像版本；通讯录里看不到的人没有。 */
export function avatarOf(userId: number): number | undefined {
  void state.bookTick
  return book.user(userId)?.avatar_ver
}
/** 本人在通讯录里的完整资料（GET /org/me，不做字段可见范围过滤）。 */
export const meProfile = computed(() => {
  void state.bookTick
  return book.me
})

/** 一行会话的展示数据。 */
export function convDisplay(entry: ConvEntry): { title: string; preview: string; time: number; mention: boolean; failed: boolean; icon?: string } {
  const conv = entry.conv
  return {
    title: entry.kind === 'ai' ? 'AI 助手' : conversationTitle(conv),
    preview: conv.last_msg ? conversationPreview(conv, { meId: state.meId, nameOf }) : conv.id ? '' : '提问、写作、翻译',
    time: lastTime(conv),
    mention: entry.kind === 'conv' && (!!conv.mention_local || (conv.mention_seq ?? 0) > (conv.read_seq ?? 0)),
    failed: (conv.last_msg as StoredMessage | undefined)?.local?.status === 'failed',
    icon: conv.type === 'app' && entry.kind === 'conv' ? appSender('app', conv.peer_app_id).icon : undefined,
  }
}

const activeDetail = shallowRef<StoredConversation | undefined>()
/** 当前会话的最新资料：从列表移除、已退出的会话不在列表里，也要能打开看历史。 */
export const activeConversation = computed<StoredConversation | undefined>(() => {
  void state.metaTick
  const id = activeConvId.value
  return id ? (activeDetail.value?.id === id ? activeDetail.value : state.conversations.find((c) => c.id === id)) : undefined
})
export const activeCaps = computed<ConvCaps | undefined>(() =>
  activeConversation.value ? conversationCaps(activeConversation.value, state.meId) : undefined,
)
export const activeMembers = computed(() => {
  void state.metaTick
  return meta.members
})
export const activeReads = computed(() => {
  void state.metaTick
  return toRaw(meta).reads
})
export const hasOlder = computed(() => meta.hasMore)
/** 打开着的会话最近一页已经拉到（打开时拉的，或失败后由后台补上的）：之前屏幕上只有本机存着的那几条，不满一屏也不用往前取。 */
export const pageReady = ref(false)

// ---- 生命周期 ----

const offs: Array<() => void> = []
/** 每次打开会话递增；异步步骤回来时对不上就说明用户已经切走了。 */
let openToken = 0
/** 正在取通讯录的是第几次登录（engine.epoch）；没有在取是 undefined。 */
let orgLoading: number | undefined
/** 正在取的时候又要取：取完再取一次。 */
let orgAgain = false
let orgTimer: ReturnType<typeof setTimeout> | undefined
/** 没取到而连接还在：没有别的会再触发，隔这么久自己再取（同会话的对账）。 */
const ORG_RETRY_MS = [5_000, 10_000, 20_000, 40_000, 60_000]
let orgTries = 0
const seenSystemSeq = new Map<number, number>()

/** 登录成功或恢复会话后调用一次；重复调用无效。登出时 stop()。 */
export function start(): void {
  if (state.meId) return
  state.meId = im.user?.id ?? 0
  meRef.value = im.user
  book.clear()
  // 桌面端：打开本账号的本地加密库（首次登录时建库）；不用等，引擎的存储调用排在打开之后
  void desktopStore?.open(state.meId)
  engine.start()
  startDirect(engine, (id) => !!book.user(id)) // 停用的人不在通讯录里
  startAi((convId) => aiConvs.value.some((c) => c.id === convId))
  presence.clear()
  ownTexts.clear()
  extraNames.clear()
  seenSystemSeq.clear()

  if (desktopStore) {
    void restoreCached()
    void keepAiApp(() => engine.store.getMeta(AI_APP_KEY), (id) => void engine.store.putMeta(AI_APP_KEY, id))
    void keepApps(() => engine.store.getMeta(APPS_KEY), (data) => void engine.store.putMeta(APPS_KEY, data))
  }

  offs.push(
    im.onStateChange(onClientState),
    im.onPush(onPush),
    im.onRecallWindow((ms) => (recallWindowMs.value = ms)),
    engine.onConversations(() => void refreshConversations()),
    engine.onMessages((convId) => void onEngineMessages(convId)),
    engine.onRemind(onRemind),
    engine.onDirect(considerNotice),
    engine.onOrgChanged(scheduleOrgSync),
    engine.onStickersChanged(stickersChanged),
  )
  document.addEventListener('visibilitychange', onVisibility)
  for (const type of ACTIVITY_EVENTS) window.addEventListener(type, activityListener, { passive: true })
  window.addEventListener('online', networkRestored)
  // 桌面端隐藏后页面的定时器会变慢，Rust 每 25 秒叫一次（desktop/keepalive.ts）
  window.addEventListener('im-keepalive', checkIdle)
  idleChecker = setInterval(checkIdle, 30_000)
  loadAdmin()
  readHash()
  // 桌面端：上次没传完的文件接着传
  desktopHooks.loggedIn?.(state.meId)
  // 连接还没建立时等 onClientChange 在上线后再对账
  connected = isConnected(im.state)
  if (connected) onOnline()
}

let adminLoaded = false
function loadAdmin(): void {
  const epoch = engine.epoch
  isAdmin.value = hasAdminRole(im.roles) // 服务器不可达时启动：先按上次的角色
  void im.api
    .me()
    .then((res) => {
      if (epoch !== engine.epoch) return
      adminLoaded = true
      isAdmin.value = hasAdminRole(res.roles)
    })
    .catch(() => {})
}

function hasAdminRole(roles: ReadonlyArray<{ role: string }>): boolean {
  return roles.some((r) => r.role === 'sysadmin' || r.role === 'dept_admin')
}

const ORG_BOOK_KEY = 'org.book'
const APPS_KEY = 'apps'
const AI_APP_KEY = 'ai.app'

/** 桌面端：先显示本机缓存的会话和通讯录，不等服务器。 */
async function restoreCached(): Promise<void> {
  const meId = state.meId
  void refreshConversations()
  const saved = (await engine.store.getMeta(ORG_BOOK_KEY)) as ReturnType<OrgBook['dump']>
  if (!saved || meId !== state.meId || book.version !== undefined) return
  book.apply(saved.sync)
  book.setMe(saved.me)
  state.orgReady = true
  state.bookTick++
}

export function stop(): void {
  adminLoaded = false
  for (const off of offs.splice(0)) off()
  document.removeEventListener('visibilitychange', onVisibility)
  for (const type of ACTIVITY_EVENTS) window.removeEventListener(type, activityListener)
  window.removeEventListener('online', networkRestored)
  window.removeEventListener('im-keepalive', checkIdle)
  resetTransfers()
  desktopHooks.loggedOut?.()
  resetStickers()
  clearImages()
  clearApps()
  if (idleChecker) clearInterval(idleChecker)
  stopOrgTimer()
  groupBriefs.value = []
  idleChecker = undefined
  orgAgain = false
  clearDrafts()
  idleReported = false
  stopDirect()
  stopAi()
  engine.stop()
  openToken += 1 // 还在路上的成员名单、已读不再写进来
  book.clear()
  presence.clear()
  meta.members = []
  meta.reads = []
  meta.hasMore = true
  state.meId = 0
  state.conversations = []
  state.orgReady = false
  state.orgFailed = false
  activeDetail.value = undefined
  activeMessages.value = []
  activeConvId.value = 0
  watching = 0
  openedIn.clear()
  Object.assign(lastOpened, { messages: 0, ai: 0 })
  locateTarget.value = undefined
  isAdmin.value = false
  searcher.reset()
  searchConvId.value = 0
  searchKeyword.value = ''
  knownConvs.clear()
  state.bookTick++
  state.metaTick++
}

let connected = false
function onClientState(s: ImState): void {
  const was = connected
  connected = isConnected(s)
  // 恢复后先是 resyncing 再到 online，只算上线一次
  if (connected && !was) onOnline()
  else if (s === 'anonymous') stop()
  else if (!connected) stopOrgTimer() // 重新连上时会再同步
}

function onOnline(): void {
  void engine.reconcile().then(() => void refreshConversations())
  // 服务端在重新连上时把空闲清掉了：人还没回来的要再报一次
  idleReported = false
  checkIdle()
  // 断网时停下的上传接着传
  networkRestored()
  // 断线期间可能错过了 stickers_changed：下次打开表情面板时重新取
  markStickersStale()
  refreshApps()
  resumeAi()
  // 断线期间 conv.watch 失效：只在有聊天区的页面才重新声明，不把正在看通讯录或设置的人带回来
  if (chatting(view.value) && activeConvId.value) void activate(activeConvId.value)
  if (!adminLoaded) loadAdmin()
  // 断线期间的组织变更不会补推：每次连上都按上次的版本同步一次
  void loadOrg()
  void loadMyGroups()
}

/** 打开着的会话是单独取的一份：置顶、免打扰、从列表移除跟着本地库变，别的终端改了也一样。 */
async function followSettings(): Promise<void> {
  const open = activeDetail.value
  const now = open && (await engine.store.getConversation(open.id))
  if (!now || activeDetail.value !== open) return
  if (!now.pinned === !open.pinned && !now.muted === !open.muted && (now.hidden_seq || 0) === (open.hidden_seq || 0)) return
  activeDetail.value = { ...open, pinned: now.pinned, muted: now.muted, hidden_seq: now.hidden_seq }
}

async function refreshConversations(): Promise<void> {
  const list = await engine.listConversations()
  for (const c of list) {
    const peer = c.peer_user
    if (peer && !extraNames.has(peer.id)) extraNames.set(peer.id, peer.display_name)
  }
  state.conversations = list
  await followSettings()
  // 打开的会话不在列表里（已退出、从列表移除、还没消息的新单聊）：资料单独取
  if (activeConvId.value && !list.some((c) => c.id === activeConvId.value) && !activeDetail.value) void refreshConversation(activeConvId.value)
}

export async function refreshConversation(convId: number): Promise<void> {
  const [epoch, since] = [engine.epoch, engine.settingsMark]
  try {
    const conv = await im.convs.get(convId)
    if (epoch !== engine.epoch) return // 途中退出登录：不能写进下一个账号的数据里（下同）
    await engine.putConversation(conv, since)
    if (activeConvId.value === convId) activeDetail.value = conv
    state.metaTick++
    await refreshConversations()
  } catch {
    /* 取不到就沿用本地资料 */
  }
}

// ---- 通讯录 ----

function stopOrgTimer(): void {
  if (orgTimer) clearTimeout(orgTimer)
  orgTimer = undefined
  orgTries = 0
}

async function loadOrg(): Promise<void> {
  const epoch = engine.epoch
  if (orgLoading === epoch) {
    orgAgain = true
    return
  }
  orgLoading = epoch
  orgAgain = false
  if (orgTimer) clearTimeout(orgTimer)
  orgTimer = undefined
  try {
    const before = book.version
    const res = await im.org.sync(before)
    if (epoch !== engine.epoch) return
    book.apply(res)
    // 本人资料取不到时用同步结果里的
    const mine = await im.org.me().catch(() => undefined)
    if (epoch !== engine.epoch) return
    if (mine) book.setMe(mine)
    if (desktopStore && book.version !== before) void engine.store.putMeta(ORG_BOOK_KEY, book.dump())
    state.orgReady = true
    state.orgFailed = false
    orgTries = 0
  } catch {
    if (epoch === engine.epoch) {
      // 已经有的照样显示，不换成“还没有取到”
      state.orgFailed = book.version === undefined
      if (connected && !orgAgain && !orgTimer) {
        const wait = ORG_RETRY_MS[Math.min(orgTries++, ORG_RETRY_MS.length - 1)]! * (1 + Math.random() / 2)
        orgTimer = setTimeout(() => void loadOrg(), wait)
      }
    }
  } finally {
    state.bookTick++
    if (orgLoading === epoch) {
      orgLoading = undefined
      if (orgAgain) void loadOrg()
    }
  }
}

export function reloadOrg(): Promise<void> {
  return loadOrg()
}

/** 收到 org_changed 后等 0–10 秒的随机时间再同步（org.md，避免全员同时请求）。 */
function scheduleOrgSync(): void {
  if (orgTimer) clearTimeout(orgTimer)
  orgTimer = setTimeout(() => void loadOrg(), Math.floor(Math.random() * 10_000))
}

// ---- 打开会话 ----

/** 最近一次 activate 的进行中的 Promise；从别的页面打开会话时由 view 的 watcher 发起，openConversation 直接复用。 */
let activation: Promise<void> = Promise.resolve()
/** 打开着的会话最近一次补拉失败了：再点一次这个会话就重新拉。 */
let pullFailed = false

// ---- 有聊天区的两个页面：消息页、AI 助手页。各自记住离开时开着的会话，换页面时换回来 ----

type ChatView = 'messages' | 'ai'

function chatting(v: View): v is ChatView {
  return v === 'messages' || v === 'ai'
}

/** 还没有资料的会话按打开它的页面算。 */
const openedIn = new Map<number, ChatView>()
/** 两个页面各自最后开着的会话；AI 助手页的 0 是新对话。 */
const lastOpened: Record<ChatView, number> = { messages: 0, ai: 0 }
/** 声明了正在看的会话。 */
let watching = 0

/** 会话该在哪个页面打开；不知道时没有。 */
function pageOf(convId: number): ChatView | undefined {
  const conv = activeDetail.value?.id === convId ? activeDetail.value : state.conversations.find((c) => c.id === convId)
  if (!conv || (conv.type === 'app' && aiAppId.value === undefined)) return openedIn.get(convId)
  return isAiConv(conv) ? 'ai' : 'messages'
}

function stopWatching(): void {
  watching = 0
  void engine.closeConversation()
}

/** 切换当前会话：清掉上一个会话的消息、成员和已读快照（资料在 activate 里取）。 */
function switchTo(convId: number): void {
  if (activeConvId.value === convId) return
  const page = activeConvId.value ? pageOf(activeConvId.value) : undefined
  if (page) lastOpened[page] = activeConvId.value
  activeConvId.value = convId
  activeDetail.value = undefined
  activeMessages.value = []
  meta.members = []
  meta.reads = []
  meta.hasMore = true
  state.metaTick++
}

/**
 * 打开或重新声明会话：先显示本机消息 → conv.watch、补拉 → 取成员与已读位置。不改当前页面；只在有聊天区的页面上调用。
 * 补拉可能要等后台正在拉的那一次，也可能失败：都不耽误显示本机消息，失败了照样取成员和已读。
 */
function activate(convId: number): Promise<void> {
  const token = ++openToken
  pullFailed = pageReady.value = false
  watching = convId
  const show = async () => {
    const list = await engine.listMessages(convId)
    if (token !== openToken) return
    activeMessages.value = list
    if (chatting(view.value)) viewDirect(convId)
    rememberOwnTexts(list)
    seenSystemSeq.set(convId, newestSystemSeq(list))
  }
  activation = (async () => {
    switchTo(convId)
    activeDetail.value = await engine.store.getConversation(convId)
    if (!activeDetail.value) await refreshConversation(convId)
    if (token !== openToken) return
    await show()
    // 连接还没建立时不碰 socket：上线后 onOnline 会重新声明。已经去了别的页面的不再声明
    if (token === openToken && chatting(view.value) && isConnected(im.state)) {
      const error = await engine.openConversation(convId).then(() => undefined, (e: unknown) => e ?? true)
      await show()
      if (!error && token === openToken) pageReady.value = true
      // 断线的横幅上已经写了；连接还在的要说出来，不然空白的聊天区像是没有聊过
      if (error && token === openToken && isConnected(im.state)) {
        pullFailed = true
        // 已经去了别的页面的不说：那里没有“这个会话”，回到消息页会重新拉
        if (chatting(view.value)) toast(activeMessages.value.length ? '最新的消息没有取到，再点一次这个会话重试' : '消息没有取到，再点一次这个会话重试', 'bad', 4000)
      }
    }
    if (token !== openToken) return
    if (!pullFailed) void clearStaleMention(convId, token)
    const conv = activeDetail.value
    if (conv && isConvActive(conv)) void loadConversationMeta(convId, token)
    void refreshConversation(convId)
  })()
  return activation
}

/**
 * @本人的消息过了保留期已经删掉，剩下的只有入群、撤回这类提示时，屏幕上没有能报已读的消息，列表里的“[有人@我]”一直消不掉：
 * 确认整个会话里都没有普通消息了，就按最大序号报一次已读。
 */
async function clearStaleMention(convId: number, token: number): Promise<void> {
  const looking = () => token === openToken && chatting(view.value) && document.visibilityState === 'visible' && isConnected(im.state)
  const readable = (list: StoredMessage[]) => list.some((m) => m.seq !== undefined && m.kind !== 'system' && !m.recalled)
  const conv = await engine.getConversation(convId)
  if (!conv || !looking() || (conv.mention_seq ?? 0) <= (conv.read_seq ?? 0) || readable(activeMessages.value)) return
  try {
    // 从最大序号往前查：刚对过账的会话，新消息可能还没拉到，屏幕上看不到不等于没有
    const res = await im.convs.history(convId, { before_seq: conv.max_seq + 1, limit: 200 })
    if (!looking() || res.has_more || readable(res.items as StoredMessage[]) || readable(activeMessages.value)) return
    await engine.markReadNow(convId, conv.max_seq)
  } catch {
    // 没取到就不报：下次打开再看
  }
}

/** 重新取这些卡片的最新内容（一次最多 50 个）。 */
export function refreshCards(convId: number, msgIds: string[]): Promise<void> {
  return engine.refreshCards(convId, async () => (await im.convs.messagesByIds(convId, msgIds)) as StoredMessage[])
}

/** 打开会话；不在它的页面时切过去（AI 对话在 AI 助手页，其余在消息页）。已经开着、消息也取到了就不动（回到页面的重新声明见下面的 watcher）。 */
export async function openConversation(convId: number, page: ChatView = pageOf(convId) ?? 'messages'): Promise<void> {
  if (!convId || !im.user) return
  openedIn.set(convId, page)
  if (view.value === page && activeConvId.value === convId && !pullFailed) return
  if (view.value === page) return activate(convId)
  // 从别的页面过来：先换成要打开的会话，再切页面——view 的 watcher 声明的就是它，等它完成即可
  switchTo(convId)
  view.value = page
  return activation
}

/** AI 助手页的“新对话”：先不建立，第一次提问时再建。 */
export function newAiChat(): void {
  openToken += 1 // 还在路上的不再写进来
  if (activeConvId.value) switchTo(0)
  lastOpened.ai = 0
  if (view.value === 'ai') stopWatching()
  else view.value = 'ai'
}

// 离开有聊天区的页面＝关闭聊天区：声明不再看任何会话；回来时重新声明并重取已读位置（ws.md「conv.watch」）。
// sync：openConversation 切回消息页时靠这里完成声明，同一次打开不会声明两遍。
watch(
  view,
  (now, was) => {
    if (!chatting(now)) {
      if (chatting(was)) stopWatching()
      return
    }
    const page = activeConvId.value ? pageOf(activeConvId.value) : undefined
    if (!activeConvId.value || (page && page !== now)) switchTo(now === 'ai' && lastOpened.ai ? lastAiChat() : lastOpened[now])
    if (!activeConvId.value) {
      if (watching) stopWatching()
    } else if (watching !== activeConvId.value) void activate(activeConvId.value)
  },
  { flush: 'sync' },
)

/** 打开之后才知道它是不是 AI 对话（从搜索、通知、地址栏打开的）：换到它该在的页面。 */
watch([activeConversation, aiAppId], () => {
  const conv = activeConversation.value
  const page = conv && pageOf(conv.id)
  if (page && chatting(view.value)) view.value = page
})

async function loadConversationMeta(convId: number, token: number): Promise<void> {
  // 已退出、被移出、已解散：本人不再是成员，成员和已读接口会拒绝（403）。不再请求，
  // 并清掉之前取到的名单，免得群信息栏还显示在里面的人（含本人）。
  const current = await engine.store.getConversation(convId)
  if (token !== openToken) return
  if (current && !isConvActive(current)) {
    meta.members = []
    meta.reads = []
    state.metaTick++
    return
  }
  try {
    if (serverDown.value) throw new Error('服务器连接中断') // 不等请求超时，直接用存下的
    const ask = askMembers(current?.max_seq)
    const [members, reads] = await Promise.all([im.convs.members(convId), im.convs.reads(convId)])
    if (token !== openToken) return
    meta.members = members.items
    meta.reads = reads.items
    rememberMembers(convId, members, ask)
    for (const m of members.items) extraNames.set(m.user.id, m.user.display_name)
    state.metaTick++
  } catch {
    // 取不到（多半是服务器不可达）：用本机存下的成员名单，已读没有；浏览器端没有存，只显示消息
    const cached = await cachedMembers(convId)
    if (!cached || token !== openToken) return
    meta.members = cached.items
    state.metaTick++
  }
}

/** 从通讯录发起单聊：先取或建会话，加入列表后打开。 */
export async function openDirect(userId: number): Promise<void> {
  if (userId === state.meId) return openSelfConv() // 搜到自己：和自己的会话是文件传输助手
  if (serverDown.value) return openLocal((c) => c.peer_user?.id === userId, '还没有和对方聊过，服务器恢复后才能发起')
  const [epoch, since] = [engine.epoch, engine.settingsMark]
  try {
    const conv = await im.convs.direct({ user_id: userId })
    if (epoch !== engine.epoch) return
    if (conv.peer_user) extraNames.set(conv.peer_user.id, conv.peer_user.display_name)
    await engine.putConversation(conv, since)
    await openConversation(conv.id)
  } catch (e) {
    toastError(e, '无法发起单聊')
  }
}

/** 打开这个会话后马上弹出选文件（通讯录的“发文件”）：聊天区看到后处理并清零。 */
export const pickFilesIn = ref(0)

/** 通讯录的“发文件”：打开和这个人的单聊，再选文件。 */
export async function sendFilesTo(userId: number): Promise<void> {
  await openDirect(userId)
  const conv = activeConversation.value
  if (view.value === 'messages' && conv?.peer_user?.id === userId) pickFilesIn.value = conv.id
}

/** 降级时只能打开本机已有的会话。 */
async function openLocal(match: (c: StoredConversation) => boolean, missing: string): Promise<void> {
  const conv = (await engine.listConversations()).find(match)
  if (conv) await openConversation(conv.id)
  else toast(missing, 'warn')
}

export async function openSelfConv(): Promise<void> {
  if (serverDown.value) return openLocal((c) => c.type === 'self', '服务器恢复后才能打开文件传输助手')
  const [epoch, since] = [engine.epoch, engine.settingsMark]
  try {
    const conv = await im.convs.selfConv()
    if (epoch !== engine.epoch) return
    await engine.putConversation(conv, since)
    await openConversation(conv.id)
  } catch (e) {
    toastError(e, '打不开文件传输助手')
  }
}

/** 进入部门群：部门对象上的 group_conv_id；不是这个群的成员时部门对象不带它。 */
export function openDeptGroup(deptId: number): Promise<void> {
  const convId = book.dept(deptId)?.group_conv_id
  if (convId === undefined) {
    toast('你还不是这个部门群的成员', 'warn')
    return Promise.resolve()
  }
  return openConversation(convId)
}

/** 上次开着的 AI 对话；已经不在列表里（在别的终端删掉了）就是最近的一个，一个都没有是 0。 */
function lastAiChat(): number {
  const listed = (id: number) => aiConvs.value.some((c) => c.id === id)
  return [activeConvId.value, lastOpened.ai].find(listed) ?? aiConvs.value[0]?.id ?? 0
}

/** 点“AI 助手”入口：回到上次开着的对话，没有就打开最近的一个，一个都没有是新对话。 */
export function openAiEntry(): void {
  if (view.value === 'ai') return
  const open = lastAiChat()
  if (open) void openConversation(open, 'ai')
  else newAiChat()
}

// ---- 消息事件 ----

function newestSystemSeq(list: StoredMessage[]): number {
  return list.reduce((max, m) => (m.kind === 'system' && (m.seq ?? 0) > max ? m.seq! : max), 0)
}

async function onEngineMessages(convId: number): Promise<void> {
  if (convId !== activeConvId.value) return
  const token = openToken
  const [list, pushedReads] = await Promise.all([engine.listMessages(convId), engine.listMemberReads(convId)])
  if (token !== openToken) return
  activeMessages.value = list
  if (chatting(view.value)) viewDirect(convId)
  if (pushedReads.length) mergeReads(pushedReads)
  rememberOwnTexts(list)
  if (!pageReady.value) void checkPageReady(convId, token)
  // 新的 system 消息（成员、群资料变化）：重新取会话资料与成员列表
  const newest = newestSystemSeq(list)
  if (newest > (seenSystemSeq.get(convId) ?? 0)) {
    seenSystemSeq.set(convId, newest)
    // 先取到最新的会话状态再取成员：退群、被移出、解散也是 system 消息，这之后就不能再取成员了
    void (async () => {
      await refreshConversation(convId)
      if (token === openToken && meta.members.length) void loadConversationMeta(convId, token)
    })()
  }
}

/** 打开时补拉失败的，后台过几秒会再拉：本机已经有最新的一条了，就当打开时拉到了。 */
async function checkPageReady(convId: number, token: number): Promise<void> {
  const conv = await engine.store.getConversation(convId)
  const localMax = await engine.store.getLocalMaxSeq(convId)
  if (token !== openToken || !isConnected(im.state) || !conv || localMax === undefined || localMax < conv.max_seq) return
  pullFailed = false
  pageReady.value = true
}

/** read.push 里的成员已读位置并进快照（只增不减；joined_seq 沿用打开会话时取到的）。本机存下的不会删，名单里没有的是退出了的人。 */
function mergeReads(push: MemberRead[]): void {
  const byId = new Map(meta.reads.map((r) => [r.user_id, r]))
  for (const r of push) {
    const prev = byId.get(r.user_id)
    if (prev) byId.set(r.user_id, { ...prev, read_seq: Math.max(r.read_seq, prev.read_seq) })
  }
  meta.reads = [...byId.values()]
  state.metaTick++
}

function rememberOwnTexts(list: StoredMessage[]): void {
  for (const m of list) {
    if (m.kind !== 'text' || m.recalled || m.sender_kind !== 'user' || m.sender_id !== state.meId) continue
    const content = m.content as TextContent | undefined
    if (content?.text !== undefined && !ownTexts.has(m.id)) rememberOwnText(m.id, content)
  }
}

function onPush(frame: Frame): void {
  if (frame.t !== 'msg.push') return
  const msg = frame.d as StoredMessage
  if (msg.origin === 'p2p') void noticeResynced(msg)
  else considerNotice(msg)
}

/** 补传后服务端推给全体成员，也包括直连时已经收到的人：那时提醒过了，不再提醒。 */
async function noticeResynced(msg: StoredMessage): Promise<void> {
  if (!(await engine.hadDirect(msg))) considerNotice(msg)
}

/** 用户正在看聊天界面：页面可见且窗口在前台。 */
function looking(): boolean {
  return document.visibilityState === 'visible' && document.hasFocus()
}

/**
 * 当前没打开的会话来了新消息：提醒。免打扰的会话 @我 / @所有人 / 群公告仍提醒。
 * 用户在看聊天界面时弹页面内的小卡片；没在看时（窗口在后台、最小化或藏在托盘里）走页面外的提醒
 * （桌面端右下角提醒窗口，浏览器端浏览器通知，见 system-notify.ts），用不了再退回页面内的小卡片。
 */
function considerNotice(msg: StoredMessage): void {
  const visible = document.visibilityState === 'visible'
  // 打开着的会话：在看就不提醒；窗口在后台时有页面外的渠道才提醒
  if (msg.conv_id === activeConvId.value && chatting(view.value) && visible && (looking() || !systemNotify.current.available())) return
  const mine = msg.sender_kind === 'user' && msg.sender_id === state.meId
  if (mine || msg.recalled) return
  const content = (msg.content ?? {}) as { mentions?: number[]; mention_all?: boolean; event?: string }
  const groupNotice = msg.kind === 'system' && content.event === 'group_notice'
  if (msg.kind === 'system' && !groupNotice) return
  withConv(msg.conv_id, (conv) => notifyMessage(msg, conv, content, groupNotice))
}

/**
 * 提醒要用的会话资料：在列表里的马上用；从列表移除了的在本机库里，本机没有的（第一次发来单聊）向服务端取，
 * 都取不到时是 undefined。等的途中退出登录了就不提醒。
 */
function withConv(convId: number, then: (conv: StoredConversation | undefined) => void): void {
  const listed = state.conversations.find((c) => c.id === convId)
  if (listed) return then(listed)
  const epoch = engine.epoch
  void (async () => {
    const conv = (await engine.store.getConversation(convId)) ?? (serverDown.value ? undefined : await im.convs.get(convId).catch(() => undefined))
    if (epoch === engine.epoch) then(conv)
  })()
}

function notifyMessage(msg: StoredMessage, conv: StoredConversation | undefined, content: { mentions?: number[]; mention_all?: boolean }, groupNotice: boolean): void {
  const mention = (msg.kind === 'text' && (content.mention_all === true || !!content.mentions?.includes(state.meId))) || answersMe(msg, conv, state.meId)
  const dnd = quietNow()
  const strong = (mention && prefs.notify.mentionAlways) || groupNotice
  if (!strong && (conv?.muted || dnd)) return
  if (!looking()) systemNotify.current.attention?.()
  if (strong || prefs.notify.popup) {
    const title = conv ? conversationTitle(conv) : '新消息'
    const who = senderLabel(msg, nameOf)
    const group = conv?.type !== 'direct'
    const body = groupNotice
      ? systemMessageText(content as SystemContent, { meId: state.meId, nameOf })
      : group
        ? `${who}：${messageSummary(msg)}`
        : messageSummary(msg)
    notify(
      { convId: msg.conv_id, seq: msg.seq, msgId: msg.id, title, body, strong },
      { key: msg.id, avatarName: title, group, reply: !group && msg.kind !== 'system' },
    )
  }
  if (prefs.notify.sound && !dnd) beep() // 不看弹窗开关：可以只响不弹
}

function notify(notice: Omit<MessageNotice, 'id'>, extra: Pick<SystemNotice, 'key' | 'avatarName' | 'group' | 'reply'>): void {
  const open = () => void locateMessage(notice.convId, notice.seq, notice.msgId)
  if (!looking() && systemNotify.current.show({ ...notice, ...extra }, open)) return
  pushNotice(notice)
}

function onRemind(evt: RemindEvent): void {
  withConv(evt.convId, (conv) => {
    const title = conv ? conversationTitle(conv) : '提醒'
    if (!looking()) systemNotify.current.attention?.()
    notify(
      { convId: evt.convId, seq: evt.seq, msgId: evt.msgId, title, body: `${evt.sender.display_name} 提醒你查看：${evt.summary}`, strong: true },
      { key: `remind:${evt.msgId}`, avatarName: evt.sender.display_name, group: false, reply: false },
    )
    if (prefs.notify.sound && !quietNow()) beep() // 和 @我、群公告一样：一定弹，响不响看本人的设置
  })
}

// ---- 会话操作 ----

async function patchSettings(convId: number, req: { pinned?: boolean; muted?: boolean; hidden?: boolean }): Promise<void> {
  if (blockedOffline()) return
  const epoch = engine.epoch
  const res = await im.convs.settings(convId, req).catch((e: unknown) => {
    if (epoch === engine.epoch) throw e
  })
  if (!res || epoch !== engine.epoch) return // 途中退出登录：不能写进下一个账号的数据里，提示也不弹给下一个人（下同）
  engine.applyLocalConvSettings(convId, { pinned: res.pinned, muted: res.muted, hidden_seq: res.hidden_seq }, req.hidden)
  await refreshConversations()
  if (activeConvId.value === convId) activeDetail.value = await engine.store.getConversation(convId)
}

export async function setPinned(convId: number, pinned: boolean): Promise<void> {
  try {
    await patchSettings(convId, { pinned })
  } catch (e) {
    toastError(e)
  }
}

export async function setMuted(convId: number, muted: boolean): Promise<void> {
  try {
    await patchSettings(convId, { muted })
  } catch (e) {
    toastError(e)
  }
}

/** 从列表移除：只影响本人；有新消息时会话自动重新出现。其他终端由服务端推送同步。 */
export async function hideConversation(convId: number): Promise<void> {
  try {
    await patchSettings(convId, { hidden: true })
    void loadMyGroups()
  } catch (e) {
    toastError(e, '移除失败')
  }
}

// ---- 群管理（权限判断在界面的 conversationCaps，服务端仍逐个接口校验）----

async function mutateConversation(convId: number, run: () => Promise<unknown>, fallback: string): Promise<boolean> {
  if (blockedOffline()) return false
  const epoch = engine.epoch
  try {
    await run()
    if (epoch !== engine.epoch) return false
    await refreshConversation(convId)
    if (activeConvId.value === convId) void loadConversationMeta(convId, openToken)
    return true
  } catch (e) {
    if (epoch !== engine.epoch) return false
    if (!groupFull(e)) toastError(e, fallback)
    return false
  }
}

/** 超过群人数上限：上限由后台设置，说出是多少。 */
function groupFull(e: unknown): boolean {
  const max = e instanceof ApiError && e.code === 'group_full' ? e.details?.max_members : undefined
  if (typeof max !== 'number') return false
  toast(`单个群最多 ${max} 人`, 'bad', 4000)
  return true
}

export function renameGroup(convId: number, name: string): Promise<boolean> {
  return mutateConversation(convId, () => im.convs.update(convId, { name }), '群名称没有保存')
}

/** 群公告传空字符串表示清空（convs.md：修改后通知全体成员）。 */
export function editNotice(convId: number, notice: string): Promise<boolean> {
  return mutateConversation(convId, () => im.convs.update(convId, { notice }), '群公告没有保存')
}

export function setMuteAll(convId: number, muteAll: boolean): Promise<boolean> {
  return mutateConversation(convId, () => im.convs.update(convId, { mute_all: muteAll }), '设置没有保存')
}

export function addMembers(convId: number, userIds: number[]): Promise<boolean> {
  return mutateConversation(convId, () => im.convs.addMembers(convId, { user_ids: userIds }), '添加成员失败')
}

export function removeMember(convId: number, userId: number): Promise<boolean> {
  return mutateConversation(convId, () => im.convs.removeMember(convId, userId), '移出成员失败')
}

export function setAdminRole(convId: number, userId: number, admin: boolean): Promise<boolean> {
  return mutateConversation(convId, () => (admin ? im.convs.setAdmin(convId, userId) : im.convs.unsetAdmin(convId, userId)), '设置没有保存')
}

export function transferOwner(convId: number, userId: number): Promise<boolean> {
  return mutateConversation(convId, () => im.convs.transferOwner(convId, { user_id: userId }), '转让群主失败')
}

export function leaveGroup(convId: number): Promise<boolean> {
  return mutateConversation(convId, () => im.convs.leave(convId), '退出群聊失败')
}

export function dissolveGroup(convId: number): Promise<boolean> {
  return mutateConversation(convId, () => im.convs.dissolve(convId), '解散群聊失败')
}

// ---- 个人设置 ----

/** 改本人的个性签名、分机；保存后通讯录里的本人资料以返回值为准。 */
export async function saveProfile(req: OrgUpdateMeRequest): Promise<boolean> {
  const epoch = engine.epoch
  try {
    const contact = await im.org.updateMe(req)
    if (epoch !== engine.epoch) return false
    book.setMe(contact)
    state.bookTick++
    toast('已保存', 'ok')
    return true
  } catch (e) {
    if (epoch !== engine.epoch) return false
    toastError(e, '没有保存')
    return false
  }
}

/** 换头像（图片已裁好，见 im/avatar.ts）；成功后本人资料里的头像版本以返回值为准，其他终端随 org_changed 更新。 */
export async function uploadMyAvatar(image: Blob): Promise<boolean> {
  const epoch = engine.epoch
  try {
    const res = await im.org.uploadAvatar(image)
    if (epoch !== engine.epoch) return false
    const me = book.me
    if (me) book.setMe({ ...me, avatar_ver: res.avatar_ver })
    state.bookTick++
    toast('头像已更换', 'ok')
    return true
  } catch (e) {
    if (epoch !== engine.epoch) return false
    if (e instanceof ApiError && e.code === 'payload_too_large') toast('头像图片太大，换一张试试', 'bad', 4000)
    else if (e instanceof ApiError && e.code === 'invalid_request') toast('这张图片不能做头像，换一张试试', 'bad', 4000)
    else if (e instanceof ApiError && e.code === 'rate_limited') toast('更换太频繁，请稍后再试', 'bad', 4000)
    else toastError(e, '头像没有更换')
    return false
  }
}

export async function changePassword(oldPassword: string, newPassword: string): Promise<boolean> {
  try {
    await im.changePassword(oldPassword, newPassword)
    toast('密码已修改', 'ok')
    return true
  } catch (e) {
    toastError(e, '密码没有修改')
    return false
  }
}

/** 设置本人状态：busy、away，或 online（清除手动状态、恢复自动）。返回有没有设成功。 */
export async function setMyPresence(req: OrgSetPresenceRequest): Promise<boolean> {
  try {
    putPresence(await im.org.setPresence(req))
    return true
  } catch (e) {
    toastError(e, '状态没有设置')
    return false
  }
}

/** 退出登录：连接层马上回到 anonymous，会话随之停止；服务端的吊销由连接层在后台做，连不上时稍后补。 */
export async function logout(): Promise<void> {
  // 先取消未完成的上传（退出后令牌失效，就删不掉服务端的上传会话了）
  resetTransfers()
  await im.logout()
}

export async function createGroup(name: string | undefined, userIds: number[]): Promise<StoredConversation | undefined> {
  const epoch = engine.epoch
  try {
    const conv = await im.convs.createGroup({ name: name?.trim() || undefined, user_ids: userIds })
    if (epoch !== engine.epoch) return undefined
    await refreshConversations()
    await openConversation(conv.id)
    return conv
  } catch (e) {
    if (!groupFull(e)) toastError(e, '建群失败')
    return undefined
  }
}

export function originalText(msgId: string): string | undefined {
  return ownTexts.get(msgId)?.text
}

/** 撤回以前的内容：文字、@ 到的人、引用的那条。 */
export function originalContent(msgId: string): TextContent | undefined {
  return ownTexts.get(msgId)
}

export function rememberOwnText(msgId: string, content: TextContent): void {
  if (ownTexts.size > 2000) ownTexts.delete(ownTexts.keys().next().value as string)
  ownTexts.set(msgId, content)
}

/** 发文字消息：经发送队列（断线排队、超时重发、失败可手动重发）。 */
export async function sendText(text: string, opts: { mentions?: number[]; mentionAll?: boolean; mentionAi?: boolean; quote?: StoredMessage } = {}): Promise<void> {
  const convId = activeConvId.value
  if (!convId) return
  const content: TextContent = { text }
  // 只有群里能 @，别的会话带了服务端会拒绝
  if (activeConversation.value?.type === 'group') {
    if (opts.mentions?.length) content.mentions = [...new Set(opts.mentions)]
    if (opts.mentionAll) content.mention_all = true
    if (opts.mentionAi && aiAppId.value) content.mention_apps = [aiAppId.value]
  }
  if (opts.quote?.id) content.quote = { msg_id: opts.quote.id }
  const id = await engine.sendMessage(convId, 'text', content)
  rememberOwnText(id, content)
}

/** 给某个会话发文字（右下角提醒里的快速回复）：不用先打开这个会话。 */
export async function sendTextTo(convId: number, text: string): Promise<void> {
  const id = await engine.sendMessage(convId, 'text', { text })
  rememberOwnText(id, { text })
}

export function resend(convId: number, msgId: string, ask?: AskOptions): void {
  engine.resend(convId, msgId, ask)
}

/** 撤回时限（毫秒）：后台能改，连上时和改了以后由服务端告诉。 */
export const recallWindowMs = ref(RECALL_WINDOW_MS)

export async function recall(convId: number, msgId: string): Promise<void> {
  if (blockedOffline()) return
  try {
    await engine.recallMessage(convId, msgId)
  } catch (e) {
    toastError(e, '撤回失败')
  }
}

/** 向上翻历史：取比本地最早一条更早的消息；翻到加入位置或保留期截止处为止。返回是否取到了（没连上、没取到时还能再翻）。 */
export async function loadOlder(): Promise<boolean> {
  const convId = activeConvId.value
  if (!convId || !meta.hasMore || !isConnected(im.state)) return false
  const epoch = engine.epoch
  const { seq, since } = await engine.oldestHere(convId)
  const conv = await engine.store.getConversation(convId)
  const here = () => epoch === engine.epoch && activeConvId.value === convId && engine.stillSince(since)
  if (!here()) return false
  const before = seq ?? (conv?.max_seq ?? 0) + 1
  if (before - 1 <= (conv?.joined_seq ?? 0)) {
    meta.hasMore = false
    return true
  }
  try {
    const res = await im.convs.history(convId, { before_seq: before, limit: 50 })
    if (epoch !== engine.epoch || !engine.stillSince(since)) return false
    await engine.putHistory(res.items as StoredMessage[], since)
    const list = await engine.listMessages(convId)
    if (!here()) return false
    meta.hasMore = res.has_more && res.items.length > 0
    activeMessages.value = list
    return true
  } catch {
    return false
  }
}

/** 清理本机的聊天记录缓存（桌面端设置）。打开着的会话跟着变，原来翻到头了的也能重新往前翻。返回删了几条。 */
export async function clearMessageCache(): Promise<number | undefined> {
  try {
    return await engine.clearSynced()
  } finally {
    // 中途失败的，前面的会话已经清掉了
    meta.hasMore = true
    state.metaTick++
    if (activeConvId.value) await onEngineMessages(activeConvId.value)
  }
}

export async function remindUnread(msgId: string, userIds?: number[]): Promise<void> {
  const convId = activeConvId.value
  if (!convId || blockedOffline()) return
  try {
    const res = await im.convs.remind(convId, msgId, userIds?.length ? { user_ids: userIds } : {})
    toast(res.user_ids.length ? `已提醒 ${res.user_ids.length} 人，其中 ${res.online_count} 人当时在线` : '没有需要提醒的人', 'ok')
  } catch (e) {
    toastError(e)
  }
}

/** 第几次跳转：只有最后点的那一次能动画面、弹提示。 */
let locating = 0

/** 跳到某条消息（搜索结果、提醒未读、引用回复）：不在本地时把从它到已有消息之间的历史取回来，中间不留缺口。 */
export async function locateMessage(convId: number, seq?: number, msgId?: string): Promise<void> {
  const epoch = engine.epoch
  const mine = ++locating
  await openConversation(convId)
  if (!msgId && seq === undefined) return
  const here = () => mine === locating && epoch === engine.epoch && activeConvId.value === convId && chatting(view.value)
  // 刚推送来的可能已经入库、还没显示：按本机存着的找
  const jump = async () => {
    const list = await engine.listMessages(convId)
    const found = list.find((m) => (msgId ? m.id === msgId : m.seq === seq))
    if (!found || !here()) return false
    activeMessages.value = list
    locateTarget.value = { key: found.id, seq: seq ?? 0 }
    return true
  }
  if (await jump()) return
  if (here()) await activation // 会话已经开着、还在加载：等它取完再找
  if (!here() || (await jump()) || !here()) return
  const stop = seq === undefined ? 'end' : await loadUntil(convId, seq, here)
  if (!here() || (await jump()) || !here()) return
  locateTarget.value = undefined
  if (!isConnected(im.state)) toast('正在连接服务器，恢复后再试', 'warn')
  else if (pullFailed) return // 打开会话时已经提示过
  else if (stop === 'failed') toast('这条消息没有取到，请再试一次', 'bad')
  else if (stop === 'far') toast('这条消息比较早，还没有翻到，再点一次继续找', 'warn')
  else toast('没有找到这条消息', 'warn')
}

/**
 * 打开的会话只有最近一页时，把比本地最早一条更早、直到 seq 的历史取回来（每次一页 200 条，最多 10 页）；
 * 比本机拉到的还新（断线期间来的，对账还没成功）时先补拉。here 为 false 说明用户切走了、又点了别的，停下。
 * 返回停下的原因：end 已经取到 seq、没有更早的了，或停下了；failed 没取到；far 取满 10 页还没到。
 */
async function loadUntil(convId: number, seq: number, here: () => boolean): Promise<'end' | 'failed' | 'far'> {
  const epoch = engine.epoch
  if (isConnected(im.state) && seq > ((await engine.store.getLocalMaxSeq(convId)) ?? 0)) {
    try {
      await engine.catchUp(convId)
    } catch {
      return 'failed'
    }
    if (here()) {
      pullFailed = false
      pageReady.value = true
    }
    return 'end'
  }
  if (!here()) return 'end'
  for (let page = 0; page < 10; page++) {
    const { seq: before, since } = await engine.oldestHere(convId)
    if (!here() || before === undefined || before <= seq) return 'end'
    try {
      const res = await im.convs.history(convId, { before_seq: before, limit: 200 })
      if (epoch !== engine.epoch || !engine.stillSince(since) || !res.items.length) return 'end'
      await engine.putHistory(res.items as StoredMessage[], since)
      const list = await engine.listMessages(convId)
      if (!here() || !engine.stillSince(since)) return 'end'
      activeMessages.value = list
      meta.hasMore = res.has_more
      if (!res.has_more) return 'end'
    } catch {
      return 'failed'
    }
  }
  return ((await engine.oldestHere(convId)).seq ?? 0) <= seq ? 'end' : 'far'
}

// ---- 搜索（搜索界面交付项）----

/** 搜索调度：界面给出条件、从这里收快照；停顿、限频、丢弃过期结果都在里面。 */
export const searcher = new SearchRunner(im.search, { local: desktopStore })
/** 搜索页的关键词输入框；地址栏 #/search?q=… 可以直接带着关键词打开。 */
export const searchKeyword = ref('')
/** 会话内搜索限定的会话；0 表示全部会话。 */
export const searchConvId = ref(0)
let searchReturn: View = 'messages'

/** 打开搜索：不带条件是全局搜索（Ctrl K、标题栏的搜索框）；带 convId 是在这个会话里搜（聊天区的“搜索聊天记录”）。 */
export function openSearch(opts: { keyword?: string; convId?: number } = {}): void {
  if (view.value !== 'search') searchReturn = view.value
  searchConvId.value = opts.convId ?? 0
  searchKeyword.value = opts.keyword ?? ''
  view.value = 'search'
}

/** 取消搜索：回到打开搜索之前的那一页。 */
export function closeSearch(): void {
  searcher.cancel()
  view.value = searchReturn
}

/** 会话内搜索时“发送人”能选的人：这个会话里的成员（单聊是对方）。已退出、被移出的群没有可选的人。 */
export async function conversationPeople(convId: number): Promise<Array<{ id: number; name: string }>> {
  const conv = (await engine.store.getConversation(convId)) ?? (await im.convs.get(convId))
  if (conv.type === 'direct' && conv.peer_user) return [{ id: conv.peer_user.id, name: conv.peer_user.display_name }]
  if (conv.type !== 'group' || !isConvActive(conv)) return []
  const res = await im.convs.members(convId)
  return res.items.filter((m) => !m.disabled).map((m) => ({ id: m.user.id, name: m.user.display_name }))
}

/** 搜索结果里出现、但不在会话列表里的会话（已从列表移除的等）：资料取一次记在这里。 */
const knownConvs = reactive(new Map<number, StoredConversation>())

/** 会话资料：搜索结果、聊天文件结果只带会话 ID，标题、类型、对方从这里取。 */
export function conversationOf(convId: number): StoredConversation | undefined {
  return convEntries.value.find((e) => e.conv.id === convId)?.conv ?? knownConvs.get(convId)
}

/** 手边没有资料的会话取一次记下；取不到就算了（结果行按“会话”显示）。 */
export async function ensureConversation(convId: number): Promise<void> {
  if (!convId || conversationOf(convId)) return
  const local = await engine.store.getConversation(convId)
  if (local) {
    knownConvs.set(convId, local)
    return
  }
  try {
    knownConvs.set(convId, await im.convs.get(convId))
  } catch {
    /* 取不到资料时结果行只有消息本身 */
  }
}

/**
 * 搜索结果右侧“命中消息前后的聊天”用的一页消息：从服务端取 seq 前后各 radius 条，不经过本地消息库
 * （浏览器端不保存消息）。按 seq 升序；本人看不到的不在其中，所以可能不足。降级时只有本机的，本机没有的也不在其中。
 */
export async function loadMessageContext(convId: number, seq: number, radius = 2): Promise<StoredMessage[]> {
  if (serverDown.value) {
    const local = await engine.listMessages(convId)
    return local.filter((m) => m.seq !== undefined && Math.abs(m.seq - seq) <= radius).sort((a, b) => a.seq! - b.seq!)
  }
  const res = await im.convs.history(convId, { before_seq: seq + radius + 1, limit: radius * 2 + 1 })
  return res.items
}

// ---- 空闲上报（org.md：浏览器端是页面不可见或 10 分钟没有操作；桌面端是整台电脑 10 分钟没有键盘鼠标操作，或锁屏） ----

const IDLE_MS = 10 * 60_000
const ACTIVITY_EVENTS = ['mousemove', 'keydown', 'pointerdown', 'wheel'] as const
let idleChecker: ReturnType<typeof setInterval> | undefined
let lastActive = Date.now()
let idleReported = false
let lastThrottle = 0

function setIdle(idle: boolean): void {
  if (idle === idleReported || !isConnected(im.state)) return
  idleReported = idle
  void im.org.idle({ idle }).catch(() => {})
}

/** 鼠标键盘活动节流：5 秒内只算一次。 */
function activityListener(): void {
  const now = Date.now()
  if (now - lastThrottle < 5000) return
  lastThrottle = now
  lastActive = now
  setIdle(false)
}

function checkIdle(): void {
  if (isDesktop()) void checkSystemIdle()
  else checkPageIdle()
}

function checkPageIdle(): void {
  if (document.visibilityState === 'hidden' || Date.now() - lastActive >= IDLE_MS) setIdle(true)
}

async function checkSystemIdle(): Promise<void> {
  const mine = idleChecker
  const system = await invoke<{ idle_ms: number; locked: boolean }>('system_idle').catch(() => undefined)
  if (mine !== idleChecker) return // 等的时候退出登录了
  if (system) setIdle(system.locked || system.idle_ms >= IDLE_MS)
  else checkPageIdle()
}

/** 页面隐藏：不再看任何会话（conv.watch 0）并补报已读；回到前台重新声明。桌面端隐藏了窗口人可能还在，不算空闲。 */
function onVisibility(): void {
  if (document.visibilityState === 'hidden') {
    if (!isDesktop()) setIdle(true)
    void engine.closeConversation()
  } else {
    lastActive = Date.now()
    setIdle(false)
    if (chatting(view.value) && activeConvId.value) void activate(activeConvId.value)
  }
}

// ---- 地址栏（#/messages/1024、#/ai/3120、#/contacts、#/files/3/880、#/settings/appear、#/search/1024?q=评审）：刷新后回到原处，也能直接点链接 ----

/** 直接用浏览器打开文件库或公告的链接（https://<服务器>/spaces/3/entries/901、/notices/88）：换成页面内的地址，登录后停在那里。 */
function takeAppLink(): void {
  const link = parseAppLink(location.pathname, location.origin)
  if (link?.kind === 'space') history.replaceState(null, '', `/#/files/${link.spaceId}/entry/${link.entryId}`)
  else if (link) history.replaceState(null, '', `/#/notices/${link.noticeId}`)
}

takeAppLink()

/** 上一次自己写下或从地址栏读到的 hash：地址栏被别人改了（还没等到 hashchange）时不去覆盖它。 */
let knownHash = location.hash

function readHash(): void {
  knownHash = location.hash
  const [path = '', query = ''] = location.hash.replace(/^#\/?/, '').split('?')
  const parts = path.split('/').filter(Boolean)
  const id = Number(parts[1])
  if (parts[0] === 'messages' || parts[0] === 'ai') {
    // 带会话 ID 时由 openConversation 负责切换页面，免得先把上一个会话声明一遍
    if (id) void openConversation(id, pageOf(id) ?? parts[0])
    else view.value = parts[0]
  } else if (parts[0] === 'files') {
    filesPath.value = parts.slice(1).join('/')
    view.value = 'files'
  } else if (parts[0] === 'notices') {
    noticesPath.value = parts.slice(1).join('/')
    view.value = 'notices'
  } else if (parts[0] === 'contacts' || parts[0] === 'workbench' || parts[0] === 'settings') view.value = parts[0]
  else if (parts[0] === 'search') {
    searchConvId.value = id || 0
    searchKeyword.value = new URLSearchParams(query).get('q') ?? ''
    view.value = 'search'
  }
  if (view.value === 'settings' && parts[1]) settingsSection.value = parts[1]
}

function writeHash(): void {
  let sub = chatting(view.value) ? String(activeConvId.value || '') : view.value === 'settings' ? settingsSection.value : ''
  if (view.value === 'files') sub = filesPath.value
  if (view.value === 'notices') sub = noticesPath.value
  if (view.value === 'search') sub = searchConvId.value ? String(searchConvId.value) : ''
  const q = view.value === 'search' && searchKeyword.value ? `?q=${encodeURIComponent(searchKeyword.value)}` : ''
  const hash = `#/${view.value}${sub ? `/${sub}` : ''}${q}`
  if (location.hash === hash) {
    knownHash = hash
    return
  }
  if (location.hash !== knownHash) return
  history.replaceState(null, '', hash)
  knownHash = hash
}

watch(view, (v) => {
  if (v === 'contacts' || v === 'search') void loadMyGroups()
})
watch([view, activeConvId, settingsSection, filesPath, noticesPath, searchConvId, searchKeyword], writeHash)
window.addEventListener('hashchange', readHash)
view.value = 'messages'
readHash()
