/**
 * 降级直连在界面上的状态（docs/design/降级状态机.md）：规则在 @im/core 的 DirectEngine，这里只是接线和响应式镜像。
 *
 * - serverDown：服务器不可达满 30 秒；浏览器端和没有直连通道的桌面端也会进入，只是不能直连收发；
 * - directOn：现在能直连收发（只有桌面端）；resync：恢复后正在补传。
 * 桌面端在启动时填上 directHooks（desktop/p2p.ts）。本模块不引用 session.ts，免得互相引用。
 */
import { computed, reactive, ref, shallowRef } from 'vue'
import {
  DirectEngine,
  isConnected,
  uuid7,
  type DirectInbox,
  type DirectLink,
  type DirectReceiving,
  type MembersAsk,
  type ReachCount,
  type StoredMessage,
  type SyncEngine,
  type UploadSource,
} from '@im/core'
import type { ConvMembersResponse } from '@im/protocol'
import { im } from '../client'
import { toast } from './notify'
import { localImageId, localImages } from './images'
import { directSender, uploads, type DirectFileInput } from './transfers'

export interface DirectHooks {
  link?: DirectLink
  /** 收到的图片、没有本机路径的截图存在哪里（本账号的数据目录里）。 */
  inboxPath?: (name: string) => Promise<string>
  /** 把内容加密写进 inboxPath 给的位置，返回路径。 */
  stash?: (name: string, data: Blob) => Promise<string>
  /** 删掉 inboxPath 所在目录里 before（毫秒时间）之前的消息的文件。 */
  prune?: (before: number) => Promise<unknown>
  /** inboxPath 所在目录的大小、磁盘剩余，和删掉里面的一个文件。 */
  inbox?: DirectInbox
  /** 按路径打开本机文件；找不到时返回 undefined。 */
  source?: (path: string) => Promise<UploadSource | undefined>
}

export const directHooks: DirectHooks = {}

const net = ref(im.state)
/** 进入降级的时间、最近一次连着服务器的时间；没有为 0。 */
export const downAt = ref(0)
export const lastOnlineAt = ref(0)
export const retries = ref(0)
/** 本机在监听直连端口，也有局域网地址。 */
const listening = ref(false)
const tick = ref(0)
const engine = shallowRef<DirectEngine>()
let meId = 0

im.onStateChange((s) => {
  if (isConnected(net.value) && !isConnected(s)) lastOnlineAt.value = Date.now()
  if (s === 'degraded' && net.value !== 'degraded') downAt.value = Date.now()
  if (s === 'online' || s === 'anonymous') downAt.value = 0
  net.value = s
  retries.value = im.retries
  if (s === 'reconnecting') void bindLink()
})
// 降级中每次重试状态都不变，次数单独更新
im.onRetry((n) => {
  retries.value = n
})

export const serverDown = computed(() => net.value === 'degraded')
export const resyncing = computed(() => net.value === 'resyncing')
export const connected = computed(() => isConnected(net.value))
export const directOn = computed(() => {
  void tick.value
  return serverDown.value && !!engine.value?.active()
})
/** 降级了又不能直连的原因；浏览器端本来就不能，没有。 */
export const directProblem = computed(() => {
  void tick.value
  if (!serverDown.value || directOn.value || !engine.value) return ''
  const why = engine.value.unreachable
  if (why === 'not_listening') return '这台电脑没有局域网地址，或直连端口被别的程序占用'
  return why ? '上次连接服务器时没有报上这台电脑的局域网地址，恢复后才能直连' : '这台电脑没有可用的直连证书'
})
export const reachCount = computed<ReachCount>(() => {
  void tick.value
  return (directOn.value ? engine.value?.reach.count(meId) : undefined) ?? { total: 0, lan: 0, other: 0 }
})
export const resync = computed(() => {
  void tick.value
  return resyncing.value ? engine.value?.resync.progress : undefined
})
/** 还没补传到服务器的消息和文件数。 */
export const backlog = shallowRef({ messages: 0, files: 0 })
/** 单聊里对方还没收到的消息数。 */
export const waiting = shallowRef(new Map<number, number>())
/** 群里直连得上的人数（含本人）和总人数。 */
const groupReach = reactive(new Map<number, { online: number; total: number }>())

export function userReachable(userId: number | undefined): boolean {
  void tick.value
  return userId !== undefined && directOn.value && !!engine.value?.reach.user(userId)
}

/** 会话列表里群的“N / M 人在线”；没有人连得上时没有。 */
export function groupOnline(convId: number): { online: number; total: number } | undefined {
  const g = directOn.value ? groupReach.get(convId) : undefined
  return g && g.online > 1 ? g : undefined
}

export function receivingOf(convId: number, msgId: string): DirectReceiving | undefined {
  void tick.value
  const r = engine.value?.files.receiving(convId, msgId)
  return r && { ...r }
}

/** 开始监听并把本机地址告诉连接层：认证时报给服务器，别人才连得到。重连时地址可能变了，再取一次。 */
async function bindLink(): Promise<void> {
  if (!directHooks.link) return
  try {
    const lan = await directHooks.link.bind()
    im.setLan(lan)
    listening.value = !!lan
  } catch (e) {
    listening.value = false
    console.error('直连端口没有开始监听', e)
  }
  engine.value?.setListening(listening.value)
}

/** 桌面端启动时、连接服务器之前调用。 */
export async function installDirect(hooks: Required<DirectHooks>): Promise<void> {
  Object.assign(directHooks, hooks)
  localImages.read = async (path) => {
    const src = await hooks.source(path)
    if (!src) throw new Error('图片已移动或删除')
    return new Blob([await src.slice(0, src.size)])
  }
  im.onRetry(() => void bindLink()) // 开机时网卡可能晚一会才连上，换网络后地址也会变
  await bindLink()
}

let refreshTimer: ReturnType<typeof setTimeout> | undefined
let syncRef: SyncEngine | undefined
let offRetention: (() => void) | undefined

/** 有变化时最多每 200 毫秒刷新一次（收文件时进度很密）。 */
function scheduleRefresh(): void {
  refreshTimer ??= setTimeout(() => {
    refreshTimer = undefined
    tick.value++
    retries.value = im.retries
    void refreshCounts()
  }, 200)
}

async function refreshCounts(): Promise<void> {
  const direct = engine.value
  if (!direct || !syncRef || (!serverDown.value && !resyncing.value)) return
  const list = await syncRef.store.listPending()
  backlog.value = { messages: list.length, files: list.filter((m) => m.p2p?.path).length }
  waiting.value = await direct.waiting()
  for (const conv of await syncRef.listConversations()) {
    if (conv.type !== 'group') continue
    const members = (await direct.trust.membersOf(conv.id))?.items
    if (members) groupReach.set(conv.id, { total: members.length, online: members.filter((m) => m.id === meId || direct.reach.user(m.id)).length })
  }
}

/** 登录后调用（同步引擎启动之后）。 */
export function startDirect(sync: SyncEngine, isContact: (userId: number) => boolean): void {
  const link = directHooks.link
  if (!link || engine.value) return
  meId = im.user?.id ?? 0
  syncRef = sync
  const direct = new DirectEngine({
    client: im,
    sync,
    link,
    isContact,
    upload: uploadDirect,
    imagePath: async (msg) => {
      const file = (msg.content as { file?: { name: string; size: number } }).file
      return file && file.size <= MAX_AUTO_IMAGE ? directHooks.inboxPath?.(`${msg.id}-${msg.conv_id}${extname(file.name)}`) : undefined
    },
    inbox: directHooks.inbox,
  })
  direct.onChange(scheduleRefresh)
  direct.setListening(listening.value)
  engine.value = direct
  const started = direct.start()
  void uploads.policy() // 存一份在本机，降级时发文件照它检查
  offRetention = sync.onRetention(({ files_before }) => {
    if (files_before) void started.then(() => directHooks.prune?.(Date.parse(files_before))).catch(() => undefined)
  })
}

export function stopDirect(): void {
  void engine.value?.stop()
  engine.value = undefined
  syncRef = undefined
  offRetention?.()
  offRetention = undefined
  uploadTasks.clear()
  backlog.value = { messages: 0, files: 0 }
  waiting.value = new Map()
  groupReach.clear()
}

/** 自动接收的图片最大多少。 */
const MAX_AUTO_IMAGE = 30 * 1024 * 1024

function extname(name: string): string {
  return /\.[0-9A-Za-z]{1,10}$/.exec(name)?.[0].toLowerCase() ?? ''
}

/** 会话开着：把看过的直连消息记下来，有了序号再上报已读。窗口藏着、最小化时不算看过，回到前台再算。 */
export function viewDirect(convId: number): void {
  if (document.visibilityState === 'visible') void engine.value?.view(convId)
}

/** 群成员：取之前调用一次，回来时交给 rememberMembers，晚回来的旧名单不会盖掉新的。maxSeq 是这时会话的 max_seq。 */
export function askMembers(maxSeq?: number): MembersAsk | undefined {
  return engine.value?.trust.askMembers(maxSeq)
}

/** 群成员：取到最新的就存一份，降级时用存下的。 */
export function rememberMembers(convId: number, res: ConvMembersResponse, ask?: MembersAsk): void {
  void engine.value?.trust.putMembers(convId, res, ask)
}

export async function cachedMembers(convId: number): Promise<ConvMembersResponse | undefined> {
  const list = await engine.value?.trust.membersOf(convId)
  return list && { items: list.items.map((m) => ({ user: { id: m.id, display_name: m.name }, role: m.role })) }
}

/** 直连发文件：没有本机路径的（粘贴的截图）先存到本机，对方要从这里取。返回 false 时照常排队上传，恢复后再传。 */
async function sendDirectFile(convId: number, f: DirectFileInput): Promise<boolean> {
  const direct = engine.value
  if (!direct?.active() || (await direct.problem(convId))) return false
  const { source, sha256, width, height } = f
  const path = source.path ?? (source.blob && (await directHooks.stash?.(`${uuid7()}${extname(source.name)}`, source.blob).catch(() => undefined)))
  if (!path) return false
  const file = { name: source.name, size: source.size, mime: source.type || 'application/octet-stream', sha256, path, sealed: source.path ? undefined : true }
  return !!(await direct.sendFile(convId, width && height ? 'image' : 'file', width && height ? { file, width, height } : { file }))
}
directSender.active = () => directOn.value
directSender.send = sendDirectFile

/** 直连图片点“接收”：存在本账号的数据目录里，不用选位置；太大的返回 false，要选位置保存。 */
export async function receiveImage(msg: StoredMessage): Promise<boolean> {
  return !!(await engine.value?.files.fetchImage(msg))
}

/** 点“接收”：path 是选好的保存位置。 */
export async function receiveFile(msg: StoredMessage, path: string): Promise<void> {
  if (!(await engine.value?.files.fetch(msg, path))) toast('对方恢复连接后会上传这个文件，到时再下载', 'warn', 4000)
}

const uploadTasks = new Map<string, ReturnType<typeof uploads.add>>()

/** 补传前上传文件：走普通的上传（有秒传）；文件不在了、服务器不收时返回 undefined，断网时抛错。 */
async function uploadDirect(msg: StoredMessage): Promise<number | undefined> {
  const path = msg.p2p?.path
  const source = path && (await directHooks.source?.(path))
  const want = (msg.content as { file?: { name: string; size: number } }).file
  if (!source || !want || source.size !== want.size) return undefined
  // 上次断网时停下的接着传，不另开一个
  const key = `${msg.conv_id}:${msg.id}`
  const task = uploadTasks.get(key) ?? uploads.add({ ...source, name: want.name }, { purpose: 'chat', conv_id: msg.conv_id })
  uploadTasks.set(key, task)
  if (task.phase === 'interrupted') task.resume()
  if (task.phase === 'done') return task.snapshot.file?.id
  return new Promise((resolve, reject) => {
    const off = uploads.onChange((s) => {
      if (s.id !== task.id) return
      if (s.phase !== 'done' && s.phase !== 'failed' && s.phase !== 'canceled' && s.phase !== 'interrupted') return
      off()
      if (s.phase === 'interrupted') return reject(new Error('网络中断'))
      uploadTasks.delete(key)
      resolve(s.phase === 'done' ? s.file?.id : undefined)
    })
  })
}

export { localImageId }

// ---- 暂不可用的说明（§9） ----

export function needsServer(name: string): string {
  return `${name}需要服务器，恢复后可用`
}

/** 要改服务器上的东西：降级时说明不能操作，返回 true 就不用往下做了。 */
export function blockedOffline(text = '服务器连接中断，暂不能操作'): boolean {
  if (!serverDown.value) return false
  toast(text, 'warn')
  return true
}

/** “6 条消息、1 个文件”；没有文件时只写消息。 */
export function backlogText(b: { messages: number; files: number }): string {
  return b.files ? `${b.messages} 条消息、${b.files} 个文件` : `${b.messages} 条消息`
}
