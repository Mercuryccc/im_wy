/**
 * 开发用假后端：只在 `VITE_IM_MOCK=1` 的开发构建里启用（main.ts 判断），生产构建不会打包进来。
 *
 * 用途：本机没有 Go、起不了 `make stub` 时也能把界面跑起来看效果、和原型比对。
 * 行为照 docs/api/stub.md 与 http/convs.md、http/org.md 的草案，数据在内存里：
 * 登录与令牌、WebSocket（auth、ping、sync.convs、sync.msgs、msg.send、msg.push、read.mark、conv.watch）、
 * 会话与群管理、通讯录同步、在线状态、搜索消息和公告（search.md；文件搜索总是空）、
 * 文件上传下载与图片缩略图、收藏表情（mock-files.ts）、上传头像。
 * AI 助手的对话（回答是固定的示例，见 answerByAi）、会话总结和写作辅助；这里没有文件库，问文件库都答没有找到。
 * 不模拟：限流、system 消息的完整推送范围、AI 的知识库、卡片更新、公告（只能打开发布页）。
 *
 * 启动：web 目录 `VITE_IM_MOCK=1 pnpm dev:client`，用 IT0021 / Test1234 登录（其他示例账号见 mock-data.ts）。
 */
import type { AIDelta, AIForwardRequest, AIMessageMeta, AITask, AIWritingRequest, Conv, ConvMemberRead, Message, OrgContact, SystemContent, TextContent } from '@im/protocol'
import { APPROVAL_CARD, DEPT_GROUP_MEMBERS, GROUP_NOTICE, TODO_CARD, sampleText, textContent } from './mock-data'
import { MOCK_DEPTS, mockUsers } from './mock-data'
import type { MockUser } from './mock-data'
import { fillFileContent, handleFileRequest, handleStickerRequest } from './mock-files'
import { handleNoticeRequest } from './mock-notices'

type Frame = { t: string; id?: number; d?: unknown; ok?: boolean; err?: { code: string; msg: string; details?: Record<string, unknown> } }

interface MemberState {
  role: 'owner' | 'admin' | 'member'
  status: 'active' | 'left' | 'removed' | 'dissolved'
  joined_seq: number
  left_seq?: number
  read_seq: number
  pinned: boolean
  muted: boolean
  hidden_seq?: number
}

interface MockConv {
  id: number
  type: 'direct' | 'group' | 'app' | 'self'
  name?: string
  title?: string
  peer_app_id?: number
  dept_id?: number
  owner_id?: number
  notice?: Conv['notice']
  mute_all?: boolean
  created_at: string
  seq: number
  members: Map<number, MemberState>
}

/** 只在群里同群、通讯录里被隐藏的人（org.md：limited）。 */
const HIDDEN_USERS = /*#__PURE__*/ new Set([54, 55])
/** 接口桩：张伟不在线时自动回复。 */
const AUTO_REPLY_PEER = 17
const AI_APP_ID = 1
/** 撤回时限（秒）。 */
const RECALL_SECONDS = 120

const users = /*#__PURE__*/ new Map<number, MockUser>()
const convs = /*#__PURE__*/ new Map<number, MockConv>()
const messages = /*#__PURE__*/ new Map<number, Message[]>()
const sockets = /*#__PURE__*/ new Set<MockSocket>()
const attempts = /*#__PURE__*/ new Map<string, number>()
/** 本次打开页面后上传的头像（示例数据里的 avatar_ver 没有图片，取头像返回 404，显示姓氏首字）。 */
const avatars = /*#__PURE__*/ new Map<number, Blob>()
let nextConvId = 9000

function msgId(convId: number, seq: number): string {
  return `0193f2c4-${convId.toString(16).padStart(4, '0')}-7000-8000-${seq.toString(16).padStart(12, '0')}`
}

function hlc(ms: number, counter = 1): string {
  return String((BigInt(Math.trunc(ms)) << 16n) | BigInt(counter))
}

function makeConv(def: Pick<MockConv, 'type'> & Partial<MockConv>, memberIds: number[], roles: Record<number, MemberState['role']> = {}): MockConv {
  // 调用方都给了 id；这里按 MockConv 看待
  const conv = { created_at: new Date().toISOString(), seq: 0, ...def, members: new Map() } as MockConv
  for (const id of memberIds) {
    conv.members.set(id, { role: roles[id] ?? (def.owner_id === id ? 'owner' : 'member'), status: 'active', joined_seq: 0, read_seq: 0, pinned: false, muted: false })
  }
  convs.set(conv.id, conv)
  messages.set(conv.id, [])
  return conv
}

function addMessage(conv: MockConv, msg: Omit<Message, 'conv_id' | 'seq' | 'id'> & Partial<Pick<Message, 'id'>>): Message {
  const full: Message = { conv_id: conv.id, seq: conv.seq + 1, id: msg.id ?? msgId(conv.id, conv.seq + 1), ...msg }
  conv.seq = full.seq
  messages.get(conv.id)!.push(full)
  return full
}

function userMessage(conv: MockConv, senderId: number, content: unknown, at: Date, extra: Partial<Message> = {}): Message {
  return addMessage(conv, { sender_kind: 'user', sender_id: senderId, kind: 'text', content, hlc: hlc(at.getTime()), created_at: at.toISOString(), origin: 'online', ...extra })
}

function systemMessage(conv: MockConv, content: SystemContent, at = new Date()): Message {
  return addMessage(conv, { sender_kind: 'system', sender_id: 0, kind: 'system', content, hlc: hlc(at.getTime()), created_at: at.toISOString(), origin: 'online' })
}

function at(h: number, min: number, dayOffset = 0): Date {
  const d = new Date()
  d.setDate(d.getDate() - dayOffset)
  d.setHours(h, min, 0, 0)
  return d
}

/** 建示例数据：会话照 stub.md 的示例会话，1024 的最后几条照原型「聊天主界面」。 */
function seed(): void {
  for (const u of mockUsers()) users.set(u.id, u)
  const itDept = makeConv({ id: 1024, type: 'group', dept_id: 3, name: '信息技术部', notice: { text: GROUP_NOTICE, updated_by: { id: 21, display_name: '李娜' }, updated_at: at(10, 0, 3).toISOString() }, created_at: at(9, 0, 17).toISOString() }, DEPT_GROUP_MEMBERS)
  const earlier = at(17, 48, 1)
  for (let seq = 1; seq <= 344; seq++) {
    const time = new Date(earlier.getTime() - (345 - seq) * 9 * 60_000)
    const sender = DEPT_GROUP_MEMBERS[(seq * 7) % 17]!
    const content = seq === 340 ? textContent(`@王强 ${sampleText(seq)}`, { mentions: [9] }) : textContent(sampleText(seq))
    userMessage(itDept, sender, content, time)
  }
  userMessage(itDept, 15, textContent('上周反馈的打印机驱动问题已经处理好了，三楼和四楼的共享打印机都重装了驱动，今天起可以正常打印，有问题再找我。'), earlier)
  userMessage(itDept, 12, textContent('今天下午两点做机房 UPS 巡检，期间三楼网络可能闪断 5 分钟左右。'), at(9, 31))
  userMessage(itDept, 31, textContent('收到，我先通知各科室，提醒大家提前保存文档。', { quote: { msg_id: msgId(1024, 346) } }), at(9, 36))
  userMessage(itDept, 9, textContent('巡检结束后麻烦在群里同步一下结果。'), at(10, 2))
  userMessage(itDept, 17, { file: { id: 87301, name: 'V1 技术设计.docx', size: 2516582, mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document' } }, at(10, 2, 0), { kind: 'file' })
  userMessage(itDept, 17, textContent('技术方案初稿已经放到部门空间了，大家有空看一下。'), at(10, 2, 0))
  userMessage(itDept, 21, textContent('@王强 降级模式那部分你帮忙看一下，重点是群聊补传。', { mentions: [9] }), at(10, 15))
  addMessage(itDept, { sender_kind: 'app', sender_id: 7, kind: 'card', content: TODO_CARD, hlc: hlc(at(10, 21).getTime()), created_at: at(10, 21).toISOString(), origin: 'online' })
  userMessage(itDept, 9, textContent('收到，我下午看完给意见。'), at(10, 30))
  const recalledMsg = userMessage(itDept, 21, textContent('大家先把各自的试点名单报一下。'), at(10, 35))
  messages.get(1024)![messages.get(1024)!.indexOf(recalledMsg)] = { ...recalledMsg, content: undefined, recalled: { by: 21, at: at(10, 36).toISOString() } }
  userMessage(itDept, 21, textContent('明天上午十点评审，地点三楼 301，记得带电脑。'), at(10, 42))

  const weekly = makeConv({ id: 1101, type: 'group', name: '项目周会', owner_id: 9, created_at: at(9, 0, 20).toISOString() }, [9, 21, 17, 31, 32], { 21: 'admin' })
  for (let i = 1; i <= 12; i++) userMessage(weekly, [9, 21, 17, 31, 32][i % 5]!, textContent(sampleText(i + 3)), new Date(Date.now() - (12 - i) * 47 * 60_000))
  const review = makeConv({ id: 1102, type: 'group', name: '降级模式评审', owner_id: 21, mute_all: true, created_at: at(9, 0, 9).toISOString() }, [21, 9, 17], { 21: 'owner' })
  for (let i = 1; i <= 5; i++) userMessage(review, i === 2 ? 17 : 21, textContent(sampleText(i)), new Date(Date.now() - (5 - i) * 3_600_000))
  const alert = makeConv({ id: 1103, type: 'group', name: '监控告警群', owner_id: 9, created_at: at(9, 0, 30).toISOString() }, [9, 17, 15])
  addMessage(alert, { sender_kind: 'robot', sender_id: 3, kind: 'text', content: textContent('[已恢复] 数据库主机磁盘使用率'), hlc: hlc(at(9, 58).getTime()), created_at: at(9, 58).toISOString(), origin: 'online' })
  const office = makeConv({ id: 1104, type: 'group', name: '综合办公室通知群', owner_id: 43, mute_all: true, created_at: at(9, 0, 60).toISOString() }, [43, 9, 12, 21, 17, 15, 23, 31, 32, 41, 42])
  userMessage(office, 43, textContent('【重要公告】元旦假期安排'), at(15, 20, 1))
  const chat = (id: number, a: number, b: number) => makeConv({ id, type: 'direct', created_at: at(9, 0, 14).toISOString() }, [a, b])
  chat(2048, 9, 17)
  for (let i = 1; i <= 88; i++) userMessage(convs.get(2048)!, i % 3 === 0 ? 9 : 17, textContent(sampleText(i)), new Date(Date.now() - (88 - i) * 23 * 60_000))
  chat(2049, 21, 9)
  for (let i = 1; i <= 3; i++) userMessage(convs.get(2049)!, i === 1 ? 9 : 21, textContent(sampleText(i + 6)), new Date(Date.now() - (3 - i) * 12 * 60_000))
  makeConv({ id: 2101, type: 'self', created_at: at(9, 0, 10).toISOString() }, [9])
  for (let i = 1; i <= 6; i++) userMessage(convs.get(2101)!, 9, i === 5 ? { file: { id: 87302, name: '内网根证书导入说明.pdf', size: 412_000, mime: 'application/pdf' } } : textContent(sampleText(i)), new Date(Date.now() - (6 - i) * 1_800_000), i === 5 ? { kind: 'file' } : {})
  const approval = makeConv({ id: 3001, type: 'app', peer_app_id: 5, created_at: at(9, 0, 10).toISOString() }, [9])
  addMessage(approval, { sender_kind: 'app', sender_id: 5, kind: 'card', content: APPROVAL_CARD, hlc: hlc(at(10, 15).getTime()), created_at: at(10, 15).toISOString(), origin: 'online' })
  const attendance = makeConv({ id: 3002, type: 'app', peer_app_id: 6, created_at: at(9, 0, 12).toISOString() }, [9])
  addMessage(attendance, { sender_kind: 'app', sender_id: 6, kind: 'text', content: textContent('上周考勤已同步：正常 5 天，无异常'), hlc: hlc(at(17, 30, 3).getTime()), created_at: at(17, 30, 3).toISOString(), origin: 'online' })
  makeConv({ id: 2051, type: 'app', peer_app_id: AI_APP_ID, title: '差旅住宿费按什么标准报销', created_at: at(10, 10).toISOString() }, [9])
  addMessage(convs.get(2051)!, { sender_kind: 'app', sender_id: AI_APP_ID, kind: 'markdown', content: { title: '差旅住宿费报销标准', text: '按职级和出差城市分档报销，超出标准的部分由个人承担。' }, hlc: hlc(at(10, 30).getTime()), created_at: at(10, 30).toISOString(), origin: 'online' })

  // 王强的个人设置（stub.md：1101 置顶，1102 免打扰）
  convs.get(1101)!.members.get(9)!.pinned = true
  convs.get(1102)!.members.get(9)!.muted = true
  for (const c of convs.values()) {
    for (const [userId, ms] of c.members) ms.read_seq = userId === 9 && c.id === 1024 ? 352 : c.seq
  }
}

function deptAdminOf(conv: MockConv, userId: number): boolean {
  if (conv.dept_id === undefined) return false
  const user = users.get(userId)
  return !!user?.roles.includes('dept_admin') && !!user.depts?.some((d) => d.dept_id === conv.dept_id)
}

function roleOf(conv: MockConv, userId: number): MemberState['role'] {
  if (conv.dept_id !== undefined) return deptAdminOf(conv, userId) ? 'admin' : 'member'
  return conv.members.get(userId)?.role ?? 'member'
}

function view(c: MockConv, userId: number): Conv {
  const ms = c.members.get(userId)!
  const role = roleOf(c, userId)
  const maxSeq = ms.status === 'active' ? c.seq : (ms.left_seq ?? c.seq)
  const visible = (messages.get(c.id) ?? []).filter((m) => m.seq > ms.joined_seq && m.seq <= maxSeq)
  const unread = visible.filter((m) => !m.recalled && m.sender_kind !== 'system' && !(m.sender_kind === 'user' && m.sender_id === userId) && m.seq > ms.read_seq)
  const mention = [...visible].reverse().find((m) => {
    const content = m.content as TextContent | undefined
    return m.seq > ms.read_seq && (content?.mention_all || content?.mentions?.includes(userId) || (c.type === 'group' && m.ai?.reply_to?.sender_id === userId))
  })
  const activeCount = [...c.members.values()].filter((s) => s.status === 'active').length
  const peerId = c.type === 'direct' ? [...c.members.keys()].find((id) => id !== userId) : undefined
  const peer = peerId === undefined ? undefined : users.get(peerId)
  const out: Conv = {
    id: c.id,
    type: c.type,
    member_count: c.type === 'group' ? activeCount : c.type === 'direct' ? 2 : 1,
    created_at: c.created_at,
    max_seq: maxSeq,
    role,
    status: ms.status,
    joined_seq: ms.joined_seq,
    read_seq: ms.read_seq,
    unread: unread.length,
    pinned: ms.pinned,
    muted: ms.muted,
  }
  if (c.name) out.name = c.name
  if (c.title) out.title = c.title
  if (peer) out.peer_user = { id: peer.id, display_name: peer.display_name }
  if (c.peer_app_id !== undefined) out.peer_app_id = c.peer_app_id
  if (c.dept_id === undefined && c.owner_id !== undefined) out.owner_id = c.owner_id
  if (c.dept_id !== undefined) out.dept_id = c.dept_id
  if (c.notice) out.notice = c.notice
  if (c.mute_all) out.mute_all = true
  if (ms.left_seq !== undefined) out.left_seq = ms.left_seq
  if (mention) out.mention_seq = mention.seq
  if (ms.hidden_seq) out.hidden_seq = ms.hidden_seq
  if (visible.length) out.last_msg = visible.at(-1)
  const reason = readonlyReason(c, role, ms.status, peer)
  if (reason) out.readonly_reason = reason
  return out
}

function readonlyReason(c: MockConv, role: string, status: string, peer?: MockUser): string | undefined {
  if (status === 'left' || status === 'removed' || status === 'dissolved') return status
  if (c.type === 'app' && c.peer_app_id !== AI_APP_ID) return 'app_notice'
  if (c.type === 'direct' && peer?.disabled) return 'peer_disabled'
  if (c.mute_all && role === 'member') return 'conv_muted'
  return undefined
}

function mustMember(convId: number, userId: number): MockConv {
  const conv = convs.get(convId)
  if (!conv || !conv.members.has(userId)) throw { status: 404, code: 'not_found', msg: '会话不存在，或你从没加入过' }
  return conv
}

function mustActive(conv: MockConv, userId: number): MemberState {
  const ms = conv.members.get(userId)!
  if (ms.status !== 'active') throw { status: 403, code: 'not_member', msg: '你已不在会话中', details: { status: ms.status } }
  return ms
}

function publicUser(u: MockUser): OrgContact {
  const { password: _password, roles: _roles, ...rest } = u
  return rest
}

/** 本人手动设的状态。 */
let manualPresence: { status: string; note?: string } | undefined

function presenceOf(id: number, self = false): { user_id: number; status: string; note?: string; manual?: boolean } {
  if (self) return { user_id: id, status: 'online', ...manualPresence, manual: !!manualPresence }
  if (id === 31) return { user_id: id, status: 'busy', note: '会议中' }
  const table = ['online', 'offline', 'away', 'online', 'offline', 'online', 'offline', 'online', 'offline', 'online']
  return { user_id: id, status: table[id % 10]! }
}

const AI_MODEL = { name: '示例模型', provider: '单位大模型平台', is_public: false }
/** 任务现在的样子（GET /ai/tasks/{id}），和停止它的办法。 */
const aiRunning = new Map<string, { task: AITask; stop: () => void }>()
let aiTaskNo = 0

/** 照 ai.delta 的顺序：（排队）、开始帧、分几次推文字、结束帧。demo 里带“排队”“失败”的，演示这两种。done 返回结束帧要带的。 */
function runAi(task: AITask, text: string, demo: string, start: Partial<AIDelta>, push: (d: AIDelta) => void, done: (state: 'done' | 'stopped' | 'error') => Partial<AIDelta>): AITask {
  const { task_id, feature, conv_id, action } = task
  const delta = (d: Partial<AIDelta>) => push({ task_id, feature, conv_id, action, msg_id: task.msg_id, state: task.state, chunk_no: task.chunk_no, ...d })
  const queue = demo.includes('排队') ? [3, 2, 1] : []
  let ticks = 0
  const end = (state: 'done' | 'stopped' | 'error') => {
    clearInterval(timer)
    task.state = state
    task.queue_pos = undefined
    if (state === 'error') task.err = { code: 'ai_unavailable', msg: 'AI 服务暂时不可用，请稍后再试' }
    const more = done(state)
    delta({ quota_used_pct: 13, err: task.err, ...more })
  }
  const step = () => {
    // 每个排队位置停 3 秒
    const pos = queue[Math.floor(ticks++ / 20)]
    if (pos) {
      if (task.queue_pos !== pos) delta({ state: (task.state = 'queued'), queue_pos: (task.queue_pos = pos), reply_to: task.reply_to })
      return
    }
    if (!task.model) {
      Object.assign(task, { ...start, state: 'streaming', queue_pos: undefined, model: AI_MODEL })
      return delta({ reply_to: task.reply_to, model: AI_MODEL })
    }
    const more = text.slice(task.text.length, task.text.length + 12)
    task.text += more
    task.chunk_no += 1
    delta({ text: more })
    if (demo.includes('失败') && task.chunk_no > 5) end('error')
    else if (task.text.length >= text.length) end('done')
  }
  const timer = setInterval(step, 150)
  step()
  aiRunning.set(task_id, { task, stop: () => end('stopped') })
  return task
}

const newAiTask = (fields: Partial<AITask> & { feature: string }): AITask => ({ task_id: `ait_mock_${++aiTaskNo}`, state: 'streaming', chunk_no: 0, text: '', created_at: new Date().toISOString(), ...fields })

/** 不写入会话的任务（总结、写作）：只推给本人，结果在结束帧里。 */
function runAlone(me: MockUser, fields: Partial<AITask> & { feature: string }, text: string, demo: string, meta: Partial<AIMessageMeta> = {}): Response {
  const task = newAiTask(fields)
  const send = (d: AIDelta) => sockets.forEach((s) => s.userId === me.id && s.push({ t: 'ai.delta', d }))
  runAi(task, text, demo, {}, send, (state) => {
    task.ai = { task_id: task.task_id, feature: task.feature, model: AI_MODEL, finish: state, ...meta }
    return state === 'error' ? {} : { result: { text: task.text, ai: task.ai } }
  })
  return json({ task_id: task.task_id, state: task.state, queue_pos: task.queue_pos }, 200)
}

function summarizeByAi(conv: MockConv, me: MockUser, range: string): Response {
  const from = range === 'unread' ? (conv.members.get(me.id)?.read_seq ?? 0) : 0
  const today = new Date().toDateString()
  const list = messages.get(conv.id)!.filter((m) => m.sender_kind !== 'system' && !m.recalled && m.seq > from && (range !== 'unread' || m.sender_id !== me.id) && (range !== 'today' || new Date(m.created_at).toDateString() === today))
  if (!list.length) throw { status: 400, code: 'ai_no_content', msg: '这段时间没有可总结的消息' }
  const lines = list.slice(-6).map((m) => ((m.content as TextContent | undefined)?.text ?? `[${m.kind}]`).slice(0, 60))
  return runAlone(me, { feature: 'summary', conv_id: conv.id }, lines.join('\n'), lines.join(), { summary: { range, conv_id: conv.id, msg_count: list.length } })
}

const WRITING: Record<string, string> = { rewrite: '改写', polish: '润色', shorten: '缩写', expand: '扩写', translate: '翻译', reply: '回复建议', draft: '起草' }
function writeByAi(me: MockUser, req: AIWritingRequest): Response {
  const about = req.text ?? req.instruction ?? ''
  const text = req.action === 'reply' ? `收到，我看过以后回复。${about}` : `（示例${WRITING[req.action]}${req.target_lang ? `，目标语言 ${req.target_lang}` : ''}）${about}`
  return runAlone(me, { feature: 'writing', action: req.action }, text, about)
}

function forwardAi(me: MockUser, req: AIForwardRequest): Response {
  const task = aiRunning.get(req.task_id ?? '')?.task
  if (!task?.ai) throw { status: 404, code: 'not_found', msg: '总结不存在或已过保留时间' }
  const items = req.targets.map(({ conv_id, msg_id }) => {
    const conv = mustMember(conv_id, me.id)
    const msg = messages.get(conv_id)!.find((m) => m.id === msg_id) ?? userMessage(conv, me.id, { text: task.text }, new Date(), { id: msg_id, ai: { ...task.ai!, forwarded: true } })
    for (const s of sockets) if (conv.members.get(s.userId)?.status === 'active') s.push({ t: 'msg.push', d: msg })
    return msg
  })
  return json({ items })
}

/** 对话的回答：最后写成一条正式消息。问题里带“详细”的给一段长的。 */
function answerByAi(conv: MockConv, question: Message, feature = 'chat'): AITask {
  const asked = ((question.content as TextContent | undefined)?.text ?? '').replace('@AI 助手', '').trim()
  const lines = '1. 先确认时间、地点和负责人。\n2. 需要依据制度的，到文件库里查原文。'
  const text = feature === 'kb' ? '文件库里没有找到相关内容' : `关于“${asked.slice(0, 30)}”，这是示例回答，不是模型的输出：\n\n${asked.includes('详细') ? `${lines}\n\n`.repeat(12) : lines}`
  if (conv.type === 'app' && !conv.title) conv.title = asked.slice(0, 20)
  const reply_to = { msg_id: question.id, seq: question.seq, sender_id: question.sender_id }
  const task = newAiTask({ feature, conv_id: conv.id, reply_to })
  const push = (frame: Frame, only?: number) => {
    for (const s of sockets) if (conv.members.get(s.userId)?.status === 'active' && (only ?? s.userId) === s.userId) s.push(frame)
  }
  const send = (d: AIDelta) => push({ t: 'ai.delta', d }, d.state === 'error' ? question.sender_id : undefined)
  return runAi(task, text, asked, { msg_id: msgId(conv.id, 900_000 + aiTaskNo) }, send, (state) => {
    if (state === 'error' || !task.text) return {}
    const now = new Date()
    const ai = { task_id: task.task_id, feature, model: AI_MODEL, finish: state, reply_to, ...(feature === 'kb' && { kb: { space_count: 4, no_answer: true } }), ...(conv.type === 'group' && { context_msg_count: 20 }) }
    const msg = addMessage(conv, { id: task.msg_id, sender_kind: 'app', sender_id: AI_APP_ID, kind: 'markdown', content: { text: task.text }, hlc: hlc(now.getTime(), 3), created_at: now.toISOString(), origin: 'online', ai })
    queueMicrotask(() => push({ t: 'msg.push', d: msg })) // 在结束帧之后
    return {}
  })
}

function handleAiRequest(path: string, method: string, init: RequestInit | undefined, me: MockUser): Response | undefined {
  const body = () => JSON.parse(String(init?.body ?? '{}')) as Record<string, string>
  if (path === '/api/v1/ai/chats' && method === 'POST') return json(view(makeConv({ id: nextConvId++, type: 'app', peer_app_id: AI_APP_ID }, [me.id]), me.id), 201)
  if (path === '/api/v1/ai/summary') return summarizeByAi(mustMember(Number(body().conv_id), me.id), me, body().range!)
  if (path === '/api/v1/ai/writing') return writeByAi(me, body() as unknown as AIWritingRequest)
  if (path === '/api/v1/ai/forward') return forwardAi(me, body() as unknown as AIForwardRequest)
  if (path === '/api/v1/ai/kb/ask' && body().conv_id) {
    const [conv, now] = [mustMember(Number(body().conv_id), me.id), new Date()]
    const question = messages.get(conv.id)?.find((m) => m.id === body().msg_id) ?? userMessage(conv, me.id, { text: body().question! }, now, { id: body().msg_id })
    const { task_id, state, queue_pos } = answerByAi(conv, question, 'kb')
    return json({ task_id, state, queue_pos, question })
  }
  if (path === '/api/v1/ai/chat/regenerate') {
    for (const conv of convs.values()) {
      const question = conv.members.has(me.id) && messages.get(conv.id)!.find((m) => m.id === body().msg_id)
      if (question) {
        const { task_id, state, queue_pos } = answerByAi(conv, question, body().feature)
        return json({ task_id, state, queue_pos }, 202)
      }
    }
  }
  const [, taskId, stopping] = /^\/api\/v1\/ai\/tasks\/(\w+)(\/stop)?$/.exec(path) ?? []
  const running = aiRunning.get(taskId ?? '')
  if (running) {
    if (stopping && (running.task.state === 'queued' || running.task.state === 'streaming')) running.stop()
    return json(running.task)
  }
  const conv = convs.get(Number(/^\/api\/v1\/ai\/chats\/(\d+)$/.exec(path)?.[1]))
  const mine = conv?.members.get(me.id)
  if (!conv || !mine) return undefined
  if (method === 'PATCH') conv.title = body().title
  else mine.hidden_seq = conv.seq
  return method === 'PATCH' ? json(view(conv, me.id)) : new Response(null, { status: 204 })
}

export class MockSocket {
  readyState = 0
  onopen?: () => void
  onmessage?: (event: { data: string }) => void
  onclose?: (event: { code: number }) => void
  onerror?: () => void
  userId = 0
  watching = 0

  constructor(public readonly url: string) {}

  send(data: string): void {
    const frame = JSON.parse(data) as Frame
    if (frame.t === 'ping') return this.push({ t: 'pong' })
    if (typeof frame.id !== 'number') return
    void this.handle(frame)
  }

  close(code = 1000): void {
    if (this.readyState === 3) return
    this.readyState = 3
    sockets.delete(this)
    this.onclose?.({ code })
  }

  push(frame: Frame): void {
    if (this.readyState === 1) this.onmessage?.({ data: JSON.stringify(frame) })
  }

  reply(id: number, ok: boolean, d?: unknown, err?: Frame['err']): void {
    this.push({ t: 'res', id, ok, ...(d === undefined ? {} : { d }), ...(err ? { err } : {}) })
  }

  /** 推给在会话中的成员的全部“在线终端”（exclude 用来排除发出消息的那条连接）。 */
  broadcast(conv: MockConv, frame: Frame, exclude?: MockSocket): void {
    for (const s of sockets) {
      if (s === exclude || s.readyState !== 1) continue
      const ms = conv.members.get(s.userId)
      if (ms?.status === 'active') s.push(frame)
    }
  }

  private async handle(frame: Frame): Promise<void> {
    const d = (frame.d ?? {}) as Record<string, unknown>
    const fail = (e: unknown) => {
      const err = e as { status?: number; code?: string; msg?: string; details?: Record<string, unknown> }
      this.reply(frame.id!, false, undefined, { code: err.code ?? 'internal', msg: err.msg ?? '内部错误', details: err.details })
    }
    try {
      if (frame.t === 'auth') {
        const user = typeof d.token === 'string' ? tokenOwner.get(d.token) : undefined
        if (!user) return this.reply(frame.id!, false, undefined, { code: 'unauthorized', msg: '令牌无效', details: {} })
        this.userId = user.id
        return this.reply(frame.id!, true, { user_id: user.id, server_time: new Date().toISOString(), ping_interval: 25, idle_timeout: 60, recall_window: RECALL_SECONDS })
      }
      const me = users.get(this.userId)
      if (!me) return fail({ code: 'unauthorized', msg: '未认证' })
      switch (frame.t) {
        case 'sync.convs': {
          const items = [...convs.values()].filter((c) => c.members.has(me.id)).map((c) => view(c, me.id)).filter((c) => c.hidden_seq === undefined || c.max_seq > c.hidden_seq)
          items.sort((a, b) => Number(b.pinned) - Number(a.pinned) || b.max_seq - a.max_seq)
          return this.reply(frame.id!, true, { items })
        }
        case 'conv.watch': {
          const id = d.conv_id as number
          if (id !== 0) mustActive(mustMember(id, me.id), me.id)
          this.watching = id
          return this.reply(frame.id!, true, {})
        }
        case 'sync.msgs': {
          const conv = mustMember(d.conv_id as number, me.id)
          const ms = conv.members.get(me.id)!
          const after = Number(d.after_seq ?? 0)
          const limit = Math.min(Number(d.limit ?? 200), 200)
          const maxSeq = ms.status === 'active' ? conv.seq : (ms.left_seq ?? conv.seq)
          const items = (messages.get(conv.id) ?? []).filter((m) => m.seq > after && m.seq > ms.joined_seq && m.seq <= maxSeq).slice(0, limit)
          return this.reply(frame.id!, true, { items, has_more: items.length === limit && items.at(-1)!.seq < maxSeq })
        }
        case 'msg.send': {
          const conv = mustMember(d.conv_id as number, me.id)
          mustActive(conv, me.id)
          if (conv.mute_all && roleOf(conv, me.id) === 'member') return fail({ code: 'conv_muted', msg: '全员禁言中，只有群主和群管理员可以发言' })
          const content = fillFileContent(String(d.kind), d.content) as TextContent
          if (conv.type === 'app' && conv.peer_app_id !== AI_APP_ID) return fail({ code: 'forbidden', msg: '这是应用通知会话，不能直接回复' })
          const id = d.id as string
          const dup = (messages.get(conv.id) ?? []).find((m) => m.id === id)
          if (dup) return this.reply(frame.id!, true, { seq: dup.seq, hlc: dup.hlc, created_at: dup.created_at, content: dup.content })
          if (content.mentions?.some((uid) => conv.members.get(uid)?.status !== 'active')) return fail({ code: 'invalid_request', msg: '@ 的人不在会话里' })
          const now = new Date()
          const msg = addMessage(conv, { id, sender_kind: 'user', sender_id: me.id, kind: String(d.kind), content, hlc: hlc(now.getTime(), 2), created_at: now.toISOString(), origin: 'online' })
          this.reply(frame.id!, true, { seq: msg.seq, hlc: msg.hlc, created_at: msg.created_at, content: msg.content })
          this.broadcast(conv, { t: 'msg.push', d: msg }, this)
          if (msg.kind === 'text' && (conv.type === 'app' || content.mention_apps?.includes(AI_APP_ID))) answerByAi(conv, msg)
          if (conv.type === 'direct' && [...conv.members.keys()].includes(AUTO_REPLY_PEER) && typeof content.text === 'string') {
            const reply = `（接口桩自动回复）收到：${content.text.slice(0, 30)}`
            setTimeout(() => {
              const auto = userMessage(conv, AUTO_REPLY_PEER, textContent(reply), new Date())
              this.push({ t: 'msg.push', d: auto })
            }, 1200)
          }
          return
        }
        case 'read.mark': {
          const conv = mustMember(d.conv_id as number, me.id)
          const ms = conv.members.get(me.id)!
          const maxSeq = ms.status === 'active' ? conv.seq : (ms.left_seq ?? conv.seq)
          ms.read_seq = Math.min(maxSeq, Math.max(ms.read_seq, Number(d.read_seq ?? 0)))
          const v = view(conv, me.id)
          return this.reply(frame.id!, true, { read_seq: ms.read_seq, unread: v.unread, max_seq: v.max_seq })
        }
        case 'msg.recall': {
          const conv = mustMember(d.conv_id as number, me.id)
          mustActive(conv, me.id)
          const msg = (messages.get(conv.id) ?? []).find((m) => m.id === d.msg_id)
          if (!msg || msg.recalled || msg.kind === 'system') return fail({ code: 'not_found', msg: '消息不存在' })
          const role = roleOf(conv, me.id)
          const own = msg.sender_kind === 'user' && msg.sender_id === me.id
          if (!own && role === 'member') return fail({ code: 'forbidden', msg: '不是你发的，你也不是群主或群管理员' })
          if (own && Date.now() - Date.parse(msg.created_at) > RECALL_SECONDS * 1000) return fail({ code: 'recall_expired', msg: `已超过 ${RECALL_SECONDS / 60} 分钟，不能撤回`, details: { limit_seconds: RECALL_SECONDS } })
          const list = messages.get(conv.id)!
          list[list.indexOf(msg)] = { ...msg, content: undefined, recalled: { by: me.id, at: new Date().toISOString() } }
          systemMessage(conv, { event: 'recall', actor_kind: 'user', actor_id: me.id, msg_id: msg.id, msg_sender_kind: msg.sender_kind, msg_sender_id: msg.sender_id })
          return this.reply(frame.id!, true, { recalled: { by: me.id, at: new Date().toISOString() } })
        }
        default:
          return fail({ code: 'invalid_request', msg: `接口桩不认识的帧：${frame.t}` })
      }
    } catch (e) {
      fail(e)
    }
  }
}

const tokenOwner = /*#__PURE__*/ new Map<string, MockUser>()

function json(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } })
}

/** 在“登录设备”里下线了的。 */
const loggedOut = new Set<string>()

async function handleFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), location.origin)
  const method = (init?.method ?? 'GET').toUpperCase()
  const path = url.pathname
  // 分块上传的请求体是字节，不是 JSON
  const body = typeof init?.body === 'string' ? (JSON.parse(init.body) as Record<string, unknown>) : {}
  const fail = (status: number, code: string, msg: string, details?: Record<string, unknown>) => json({ err: { code, msg, details } }, status)
  const bearer = /Bearer (.+)/.exec(String(init?.headers instanceof Headers ? init.headers.get('Authorization') ?? '' : (init?.headers as Record<string, string> | undefined)?.Authorization ?? ''))?.[1]
  const me = bearer ? tokenOwner.get(bearer) : undefined

  if (path === '/api/v1/auth/login' && method === 'POST') {
    const username = String(body.username ?? '')
    const user = mockUsers().find((u) => u.username.toLowerCase() === username.toLowerCase())
    if (!user || user.password !== body.password) {
      const n = (attempts.get(username) ?? 0) + 1
      attempts.set(username, n)
      if (n >= 5) return fail(401, 'account_locked', '连续输错 5 次，账号锁定 15 分钟', { retry_after: 900 })
      return fail(401, 'wrong_password', `密码错误，还可尝试 ${4 - n} 次`, { remaining_attempts: 4 - n })
    }
    attempts.delete(username)
    const token = `at_mock_${user.id}_${Date.now()}`
    tokenOwner.set(token, user)
    return json({ access_token: token, access_expires_in: 7200, refresh_token: 'rt_mock', refresh_expires_in: 2592000, device_id: `dv_mock_${user.id}`, must_change_password: user.id === 31, user: { id: user.id, username: user.username, display_name: user.display_name } })
  }
  if (path === '/api/v1/auth/refresh' && method === 'POST') {
    return json({ access_token: 'at_mock_9_refreshed', access_expires_in: 7200, refresh_expires_in: 2592000 })
  }
  if (path === '/api/v1/auth/logout') return new Response(null, { status: 204 })
  if (path === '/api/v1/auth/password-policy') return json({ min_length: 8, rules: ['upper_lower', 'digit', 'not_username'] })
  if (path === '/api/v1/auth/password' && method === 'POST') return new Response(null, { status: 204 })
  if (path === '/api/v1/ai/status') {
    const features = ['chat', 'summary', 'writing', 'kb'].map((feature) => ({ feature, available: true, model: AI_MODEL, may_use_public: feature === 'chat' }))
    return json({ available: true, app_id: AI_APP_ID, features, quota: { daily_limit: 100, used: 12, used_pct: 12, resets_at: at(0, 0, -1).toISOString() }, kb_space_count: 4, context_rounds: 20 })
  }
  if (path === '/api/v1/ai/models') return json({ items: [{ feature: 'chat', models: [{ model_id: '1:qwen', ...AI_MODEL, default: true, available: true }, { model_id: '2:demo', name: '示例公网模型', provider: '第三方', is_public: true, default: false, available: true }] }] })
  if (path === '/api/v1/auth/me') {
    if (!me) return fail(401, 'unauthorized', '未登录')
    return json({ id: me.id, username: me.username, display_name: me.display_name, must_change_password: false, roles: me.roles.map((role) => ({ role })) })
  }
  if (!me) return fail(401, 'unauthorized', '未登录')
  if (path === '/api/v1/auth/devices') {
    const items = [
      { id: `dv_mock_${me.id}`, platform: 'web', name: 'Edge', ip: '10.10.3.21', logged_in_at: at(8, 31).toISOString(), online: true, current: true },
      { id: 'dv_mock_pc', platform: 'windows', name: 'IT-WQ-PC', ip: '10.10.5.17', logged_in_at: at(16, 2, 1).toISOString(), online: false, current: false },
    ]
    return json({ items: items.filter((d) => !loggedOut.has(d.id)), limits: ['windows', 'web', 'mobile'].map((c) => ({ class: c, max: 1 })), on_exceed: 'kick_oldest' })
  }
  if (path === '/api/v1/auth/logout-others' || /^\/api\/v1\/auth\/devices\/[^/]+\/logout$/.test(path)) {
    loggedOut.add('dv_mock_pc')
    return new Response(null, { status: 204 })
  }
  if (path === '/api/v1/apps/lookup') {
    const ids = (key: string) => url.searchParams.getAll(key).map(Number)
    const app = (id: number) => ({ id, name: ['AI 助手', '公告助手', '系统通知', '', '审批助手', '考勤助手', '待办助手'][id - 1] ?? '应用', desc: '示例应用', builtin: id < 4, can_do: ['给你发通知和卡片消息'], cannot_do: ['看不到你和别人的聊天', '收不到你的回复'], status: 'active' })
    return json({ apps: ids('app_ids').map(app), robots: ids('robot_ids').map((id) => ({ id, conv_id: 1103, name: '告警机器人', desc: '巡检脚本', format: 'wecom', status: 'active' })) })
  }
  if (path === '/api/v1/notices/compose-options' && me.roles.includes('sysadmin')) return json({ can_publish_all: true, scope_depts: [], publish_depts: [], all_user_count: 186 })
  const noticeRes = handleNoticeRequest(url, method, me.id)
  if (noticeRes) return noticeRes
  const aiRes = handleAiRequest(path, method, init, me)
  if (aiRes) return aiRes
  const fileRes = await handleFileRequest(path, method, init, me)
  if (fileRes) return fileRes
  const pushToMe = (d: Record<string, unknown>) => {
    for (const s of sockets) if (s.userId === me.id) s.push({ t: 'event.push', d })
  }
  const stickerRes = await handleStickerRequest(path, method, init, me, () => pushToMe({ kind: 'stickers_changed' }))
  if (stickerRes) return stickerRes
  // 头像（org.md）：只存在内存里；换了以后推 org_changed
  if (path === '/api/v1/org/me/avatar' && (method === 'PUT' || method === 'DELETE')) {
    if (method === 'PUT') {
      const image = init?.body instanceof Blob ? init.body : new Blob([init?.body as BlobPart])
      if (image.size > 512 * 1024) return fail(413, 'payload_too_large', '头像超过 512 KB')
      avatars.set(me.id, image)
      me.avatar_ver = (me.avatar_ver ?? 0) + 1
    } else {
      avatars.delete(me.id)
      me.avatar_ver = 0
    }
    for (const s of sockets) s.push({ t: 'event.push', d: { kind: 'org_changed' } })
    return json({ avatar_ver: me.avatar_ver })
  }
  const avatarOf = /^\/api\/v1\/org\/users\/(\d+)\/avatar$/.exec(path)
  if (avatarOf) {
    const image = avatars.get(Number(avatarOf[1]))
    return image ? new Response(image, { headers: { 'Content-Type': image.type || 'image/png' } }) : fail(404, 'not_found', '没有头像')
  }
  if (path === '/api/v1/org/contacts/sync') {
    return json({ mode: 'full', version: 'mock-1', depts: MOCK_DEPTS, users: mockUsers().filter((u) => !HIDDEN_USERS.has(u.id)).map(publicUser), removed_dept_ids: [], removed_user_ids: [] })
  }
  if (path === '/api/v1/org/me' && method === 'GET') return json(publicUser(me))
  if (path === '/api/v1/org/me' && method === 'PATCH') {
    if ('signature' in body) me.signature = String(body.signature)
    if ('extension' in body) me.extension = String(body.extension)
    return json(publicUser(me))
  }
  if (path === '/api/v1/org/presence') {
    const ids = String(url.searchParams.get('user_ids') ?? '').split(',').filter(Boolean).map(Number)
    return json({ items: ids.filter((id) => !HIDDEN_USERS.has(id)).map((id) => presenceOf(id, id === me.id)) })
  }
  if (path === '/api/v1/org/presence/me' && method === 'PUT') {
    manualPresence = body.status === 'online' ? undefined : { status: String(body.status), note: body.note as string | undefined }
    return json(presenceOf(me.id, true))
  }
  if (path === '/api/v1/org/presence/idle') return new Response(null, { status: 204 })
  // 搜索（search.md）：只搜本人参与的会话里的文字消息，不区分大小写，片段里用标记标出第一处命中；
  // 按时间从近到远，游标是偏移量。不模拟：结果过多、服务不可用、频率限制、数量上限。
  if (path === '/api/v1/search/messages' || path === '/api/v1/search/files') {
    const q = (url.searchParams.get('q') ?? '').trim().toLowerCase()
    const convId = Number(url.searchParams.get('conv_id') ?? 0)
    const senderId = Number(url.searchParams.get('sender_id') ?? 0)
    const from = Date.parse(url.searchParams.get('from') ?? '')
    const to = Date.parse(url.searchParams.get('to') ?? '')
    if (!q) return fail(422, 'invalid_param', '关键词不能为空')
    if (path.endsWith('/files')) return json({ items: [], next_cursor: '', total: 0, total_capped: false })
    const inTime = (iso?: string): boolean => {
      const t = Date.parse(iso ?? '')
      return (Number.isNaN(from) || t >= from) && (Number.isNaN(to) || t < to)
    }
    const hits: Array<{ message: Message; highlight: string }> = []
    for (const conv of convs.values()) {
      const ms = conv.members.get(me.id)
      // 已退出、被移出的只能搜到离开前的消息
      if (!ms || (convId && conv.id !== convId)) continue
      for (const m of messages.get(conv.id) ?? []) {
        if (m.recalled || m.sender_kind === 'system' || m.kind !== 'text') continue
        if (m.seq > (ms.left_seq ?? conv.seq) || (senderId && m.sender_id !== senderId) || !inTime(m.created_at)) continue
        const text = String((m.content as TextContent).text ?? '')
        const at = text.toLowerCase().indexOf(q)
        if (at < 0) continue
        const start = Math.max(0, at - 20)
        const end = Math.min(text.length, at + q.length + 30)
        const snippet = (start > 0 ? '…' : '') + text.slice(start, at) + '\uE000' + text.slice(at, at + q.length) + '\uE001' + text.slice(at + q.length, end) + (end < text.length ? '…' : '')
        hits.push({ message: m, highlight: snippet })
      }
    }
    const byNewest = (a: { message: Message }, b: { message: Message }): number => (BigInt(b.message.hlc) > BigInt(a.message.hlc) ? 1 : -1)
    hits.sort(byNewest)
    const limit = Math.min(Number(url.searchParams.get('limit') ?? 50), 50)
    const offset = Number(url.searchParams.get('cursor') ?? 0)
    return json({
      items: hits.slice(offset, offset + limit),
      next_cursor: offset + limit < hits.length ? String(offset + limit) : '',
      total: hits.length,
      total_capped: false,
      degraded: false,
      scanned: 0,
    })
  }
  let match = /^\/api\/v1\/org\/users\/(\d+)$/.exec(path)
  if (match) {
    const user = users.get(Number(match[1]))
    if (!user) return fail(404, 'not_found', '用户不存在')
    return json(HIDDEN_USERS.has(user.id) ? { id: user.id, display_name: user.display_name, limited: true } : publicUser(user))
  }
  match = /^\/api\/v1\/org\/depts\/(\d+)\/members$/.exec(path)
  if (match) {
    const deptId = Number(match[1])
    const direct = url.searchParams.get('direct_only') === 'true'
    const items = mockUsers().filter((u) => !u.disabled && !HIDDEN_USERS.has(u.id) && u.depts?.some((d) => d.dept_id === deptId || (!direct && [...descendants(deptId)].includes(d.dept_id)))).map(publicUser)
    return json({ items, next_cursor: '' })
  }
  if (path === '/api/v1/convs/common-groups') {
    const other = Number(url.searchParams.get('user_id'))
    const items = [...convs.values()].filter((c) => c.type === 'group' && c.members.get(me.id)?.status === 'active' && c.members.get(other)?.status === 'active').map((c) => ({ id: c.id, name: c.name ?? '', member_count: view(c, me.id).member_count }))
    return json({ items })
  }
  if (path === '/api/v1/convs/self' && method === 'POST') {
    let conv = [...convs.values()].find((c) => c.type === 'self' && c.members.has(me.id))
    if (!conv) conv = makeConv({ id: nextConvId++, type: 'self' }, [me.id])
    return json(view(conv, me.id), conv.seq === 0 ? 201 : 200)
  }
  if (path === '/api/v1/convs/direct' && method === 'POST') {
    const other = Number(body.user_id)
    if (other === me.id) return fail(400, 'invalid_request', '不能和自己建立单聊', { fields: { user_id: 'invalid' } })
    const target = users.get(other)
    if (!target || target.disabled || HIDDEN_USERS.has(other)) return fail(404, 'not_found', '用户不存在、已停用，或你在通讯录里看不到他')
    let conv = [...convs.values()].find((c) => c.type === 'direct' && c.members.has(me.id) && c.members.has(other))
    if (!conv) conv = makeConv({ id: nextConvId++, type: 'direct' }, [me.id, other])
    return json(view(conv, me.id), conv.seq === 0 ? 201 : 200)
  }
  if (path === '/api/v1/convs/groups' && method === 'POST') {
    const ids = (body.user_ids as number[]).filter((id) => id !== me.id && users.has(id) && !users.get(id)!.disabled && !HIDDEN_USERS.has(id))
    if (!ids.length) return fail(400, 'invalid_request', 'user_ids 不能为空')
    const conv = makeConv({ id: nextConvId++, type: 'group', name: body.name as string | undefined, owner_id: me.id, created_at: new Date().toISOString() }, [me.id, ...ids])
    systemMessage(conv, { event: 'group_created', actor_id: me.id, user_ids: ids })
    return json(view(conv, me.id), 201)
  }

  match = /^\/api\/v1\/convs\/(\d+)(?:\/(.*))?$/.exec(path)
  if (!match) return fail(404, 'not_found', `假后端没有这个接口：${method} ${path}`)
  const convId = Number(match[1])
  const rest = match[2] ?? ''
  try {
    const conv = mustMember(convId, me.id)
    if (rest === '' && method === 'GET') return json(view(conv, me.id))
    if (rest === '' && method === 'PATCH') {
      const role = roleOf(conv, me.id)
      if (role === 'member') return fail(403, 'forbidden', '你不是群主或群管理员')
      if ('name' in body && conv.dept_id === undefined && body.name !== conv.name) {
        conv.name = String(body.name)
        systemMessage(conv, { event: 'group_renamed', actor_id: me.id, name: conv.name })
      }
      if ('notice' in body) {
        const text = String(body.notice)
        if (text) conv.notice = { text, updated_by: { id: me.id, display_name: me.display_name }, updated_at: new Date().toISOString() }
        else delete conv.notice
        systemMessage(conv, { event: 'group_notice', actor_id: me.id, text })
      }
      if ('mute_all' in body && !!body.mute_all !== !!conv.mute_all) {
        conv.mute_all = !!body.mute_all
        systemMessage(conv, { event: 'group_mute_all', actor_id: me.id, mute_all: conv.mute_all })
      }
      return json(view(conv, me.id))
    }
    if (rest === 'members' && method === 'GET') {
      const order = { owner: 0, admin: 1, member: 2 }
      const items = [...conv.members.entries()]
        .filter(([, s]) => s.status === 'active')
        .map(([id, s]) => ({ id, role: roleOf(conv, id), s }))
        .sort((a, b) => order[a.role] - order[b.role] || [...conv.members.keys()].indexOf(a.id) - [...conv.members.keys()].indexOf(b.id))
        .map(({ id, role }) => ({ user: { id, display_name: users.get(id)!.display_name }, role, ...(users.get(id)!.disabled ? { disabled: true } : {}) }))
      return json({ items })
    }
    if (rest === 'robots' && method === 'GET') return json({ items: [], can_manage: false, max_robots: 10 })
    if (rest === 'members' && method === 'POST') {
      mustActive(conv, me.id)
      if (conv.dept_id !== undefined) return fail(403, 'forbidden', '这是部门群')
      const added = (body.user_ids as number[]).filter((id) => users.has(id) && !users.get(id)!.disabled && !HIDDEN_USERS.has(id))
      const fresh = added.filter((id) => conv.members.get(id)?.status !== 'active')
      for (const id of added) conv.members.set(id, { ...(conv.members.get(id) ?? { role: 'member', pinned: false, muted: false }), status: 'active', joined_seq: conv.seq, read_seq: conv.seq })
      if (fresh.length) systemMessage(conv, { event: 'members_added', actor_id: me.id, user_ids: fresh })
      return json(view(conv, me.id))
    }
    let sub = /^members\/(\d+)$/.exec(rest)
    if (sub && method === 'DELETE') {
      const target = Number(sub[1])
      const role = roleOf(conv, me.id)
      const targetRole = roleOf(conv, target)
      if (conv.dept_id !== undefined || target === me.id || targetRole === 'owner' || (role === 'admin' && targetRole === 'admin') || role === 'member') return fail(403, 'forbidden', '你没有权限移出这名成员')
      const ms = conv.members.get(target)
      if (ms?.status === 'active') {
        ms.status = 'removed'
        ms.left_seq = conv.seq + 1
        systemMessage(conv, { event: 'member_removed', actor_id: me.id, user_ids: [target] })
      }
      return new Response(null, { status: 204 })
    }
    sub = /^admins\/(\d+)$/.exec(rest)
    if (sub && (method === 'PUT' || method === 'DELETE')) {
      if (roleOf(conv, me.id) !== 'owner' || conv.dept_id !== undefined) return fail(403, 'forbidden', method === 'PUT' ? '你不是群主；这是部门群' : '你不是群主；这是部门群')
      const ms = conv.members.get(Number(sub[1]))
      if (!ms || ms.status !== 'active') return fail(400, 'invalid_request', '对方不在群里')
      if (ms.role !== 'owner') ms.role = method === 'PUT' ? 'admin' : 'member'
      systemMessage(conv, { event: method === 'PUT' ? 'admins_added' : 'admins_removed', actor_id: me.id, user_ids: [Number(sub[1])] })
      return new Response(null, { status: 204 })
    }
    if (rest === 'transfer-owner' && method === 'POST') {
      if (roleOf(conv, me.id) !== 'owner' || conv.dept_id !== undefined) return fail(403, 'forbidden', '你不是群主；这是部门群')
      const target = Number(body.user_id)
      const ms = conv.members.get(target)
      if (!ms || ms.status !== 'active' || target === me.id) return fail(400, 'invalid_request', '对方不在群里')
      conv.members.get(me.id)!.role = 'member'
      ms.role = 'owner'
      conv.owner_id = target
      systemMessage(conv, { event: 'owner_transferred', actor_id: me.id, user_ids: [target] })
      return new Response(null, { status: 204 })
    }
    if (rest === 'leave' && method === 'POST') {
      const ms = mustActive(conv, me.id)
      if (conv.dept_id !== undefined) return fail(403, 'forbidden', '这是部门群')
      if (roleOf(conv, me.id) === 'owner') return fail(409, 'owner_must_transfer', '群主要先转让群主')
      systemMessage(conv, { event: 'member_left', actor_id: me.id })
      ms.status = 'left'
      ms.left_seq = conv.seq
      return new Response(null, { status: 204 })
    }
    if (rest === 'dissolve' && method === 'POST') {
      mustActive(conv, me.id)
      if (roleOf(conv, me.id) !== 'owner' || conv.dept_id !== undefined) return fail(403, 'forbidden', '你不是群主；这是部门群')
      systemMessage(conv, { event: 'group_dissolved', actor_id: me.id })
      for (const s of conv.members.values()) if (s.status === 'active') {
        s.status = 'dissolved'
        s.left_seq = conv.seq
      }
      return new Response(null, { status: 204 })
    }
    if (rest === 'settings' && method === 'PATCH') {
      const ms = conv.members.get(me.id)!
      if ('pinned' in body) ms.pinned = !!body.pinned
      if ('muted' in body) ms.muted = !!body.muted
      if ('hidden' in body) ms.hidden_seq = body.hidden ? view(conv, me.id).max_seq : undefined
      const result = { pinned: ms.pinned, muted: ms.muted, hidden_seq: ms.hidden_seq ?? 0 }
      for (const s of sockets) if (s.userId === me.id) s.push({ t: 'event.push', d: { kind: 'conv_settings', conv_id: conv.id, ...result } })
      return json(result)
    }
    if (rest === 'reads') {
      const items: ConvMemberRead[] = [...conv.members.entries()].filter(([, s]) => s.status === 'active').map(([user_id, s]) => ({ user_id, read_seq: s.read_seq, joined_seq: s.joined_seq }))
      return json({ items })
    }
    if (rest === 'messages') {
      const before = Number(url.searchParams.get('before_seq') ?? conv.seq + 1)
      const limit = Math.min(Number(url.searchParams.get('limit') ?? 50), 200)
      const ms = conv.members.get(me.id)!
      const list = (messages.get(conv.id) ?? []).filter((m) => m.seq < before && m.seq > ms.joined_seq && m.seq <= (ms.left_seq ?? conv.seq))
      const items = list.slice(-limit)
      return json({ items, has_more: list.length > limit })
    }
    sub = /^messages\/([^/]+)\/remind$/.exec(rest)
    if (sub && method === 'POST') {
      const msg = (messages.get(conv.id) ?? []).find((m) => m.id === sub![1])
      if (!msg || msg.sender_id !== me.id) return fail(403, 'forbidden', '这条消息不是你发的')
      const unread = [...conv.members.entries()].filter(([id, s]) => s.status === 'active' && id !== me.id && s.joined_seq < msg.seq && s.read_seq < msg.seq).map(([id]) => id)
      const targets = (body.user_ids as number[] | undefined)?.length ? unread.filter((id) => (body.user_ids as number[]).includes(id)) : unread
      for (const id of targets) {
        for (const s of sockets) if (s.userId === id) s.push({ t: 'event.push', d: { kind: 'msg_remind', conv_id: conv.id, msg_id: msg.id, seq: msg.seq, sender: { id: me.id, display_name: me.display_name }, summary: String((msg.content as TextContent).text).slice(0, 50) } })
      }
      return json({ user_ids: targets, online_count: targets.length })
    }
    if (rest === 'forward' && method === 'POST') {
      const wanted = new Set(body.msg_ids as string[])
      const picked = (messages.get(conv.id) ?? []).filter((m) => wanted.has(m.id))
      const merged = body.mode === 'merged'
      const bad = picked.filter((m) => m.recalled || m.sender_kind === 'system' || (!merged && ['markdown', 'link', 'card'].includes(m.kind)))
      if (bad.length) return fail(400, 'invalid_request', '有消息不能转发', { msg_ids: bad.map((m) => m.id) })
      const bare = (m: Message): object => ({ ...(m.content as object), mentions: undefined, mention_all: undefined, quote: undefined })
      const record = {
        title: `${conv.name ?? '聊天'}的聊天记录`,
        items: picked.map((m) => ({
          sender_kind: m.sender_kind,
          sender_name: m.sender_kind === 'user' ? (users.get(m.sender_id)?.display_name ?? '') : '应用',
          kind: m.kind,
          content: m.kind === 'chat_record' ? { title: (m.content as { title: string }).title } : bare(m),
          sent_at: m.created_at,
        })),
      }
      const items = (body.target_conv_ids as number[]).map((targetId) => {
        const target = convs.get(targetId)
        if (target?.members.get(me.id)?.status !== 'active') return { conv_id: targetId, err: { code: 'not_member', msg: '你已不在这个会话里' } }
        if (target.type === 'app') return { conv_id: targetId, err: { code: 'forbidden', msg: '不能转发到应用会话' } }
        if (target.mute_all && roleOf(target, me.id) === 'member') return { conv_id: targetId, err: { code: 'conv_muted', msg: '全员禁言中，只有群主和群管理员可以发言' } }
        const add = (kind: string, content: unknown, i: number): string =>
          addMessage(target, { sender_kind: 'user', sender_id: me.id, kind, content, hlc: hlc(Date.now(), i), created_at: new Date().toISOString(), origin: 'online' }).id
        return { conv_id: targetId, msg_ids: merged ? [add('chat_record', record, 0)] : picked.map((m, i) => add(m.kind, bare(m), i)) }
      })
      return json({ items })
    }
    return fail(404, 'not_found', `假后端没有这个接口：${method} ${path}`)
  } catch (e) {
    const err = e as { status?: number; code?: string; msg?: string; details?: Record<string, unknown> }
    return fail(err.status ?? 500, err.code ?? 'internal', err.msg ?? '内部错误', err.details)
  }
}

function* descendants(deptId: number): Generator<number> {
  for (const d of MOCK_DEPTS) {
    if (d.parent_id === deptId) {
      yield d.id
      yield* descendants(d.id)
    }
  }
}

let down = false
/** 演示服务器连不上和恢复：在控制台里 `(await import('/src/dev/mock-backend.ts')).setMockDown(true)`。 */
export function setMockDown(value: boolean): void {
  down = value
  if (down) for (const s of [...sockets]) s.close(1006)
}

/** 装上假后端：返回给 createClient 的 fetch 与 WebSocket 工厂。 */
export function installMockBackend(): { fetcher: typeof fetch; socketFactory: (url: string) => WebSocket } {
  seed()
  return {
    fetcher: (input, init) => (down ? Promise.reject(new TypeError('Failed to fetch')) : handleFetch(input, init)),
    socketFactory: (url) => {
      const socket = new MockSocket(url)
      sockets.add(socket)
      setTimeout(() => {
        if (down) return socket.close(1006)
        socket.readyState = 1
        socket.onopen?.()
      }, 50)
      return socket as unknown as WebSocket
    },
  }
}
