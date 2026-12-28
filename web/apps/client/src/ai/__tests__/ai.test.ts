// @vitest-environment node
/** AI 助手页的接线：和消息页之间切换、新对话、提问、重新生成、删除、可用状态。 */
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, shallowRef } from 'vue' // 在下面垫 document 之前加载
import { ApiError, WsRequestError, type StoredConversation, type StoredMessage } from '@im/core'
import type { RowVM } from '../../chat/rows'

const h = vi.hoisted(() => {
  const on: Record<string, Array<(v: never) => void>> = {}
  /** 没有列出来的接口：on 开头的登记回调，其余一直不返回（像断了网）。 */
  const deep = (name: string): unknown =>
    new Proxy(() => undefined, {
      get: (_, key) => (typeof key === 'string' && key !== 'then' ? deep(`${name}.${key}`) : undefined),
      apply: (_, __, args: never[]) => {
        if (/\.on[A-Z]/.test(name)) {
          const list = (on[name.slice(3)] ??= [])
          list.push(args[0] as never)
          return () => list.splice(list.indexOf(args[0] as never), 1)
        }
        return /\.(set|now|serverNow)/.test(name) ? undefined : new Promise(() => undefined)
      },
    })
  const ws = vi.fn<(t: string, d: Record<string, unknown>) => Promise<unknown>>()
  const ai = { status: vi.fn(), models: vi.fn(), createChat: vi.fn(), renameChat: vi.fn(), removeChat: vi.fn(), regenerate: vi.fn(), askKb: vi.fn(), summary: vi.fn(), writing: vi.fn(), task: vi.fn(), stop: vi.fn() }
  const spaces = { list: vi.fn() }
  const own: Record<string, unknown> = { state: 'online', user: { id: 9, username: '', display_name: '林晓' }, deviceId: '90', retries: 0, roles: [], ai, spaces, wsRequest: ws }
  const im = new Proxy(own, { get: (t, key) => (key in t ? t[key as string] : deep(`im.${String(key)}`)) })
  const emit = (name: string, v: unknown) => [...(on[name] ?? [])].forEach((cb) => cb(v as never))
  return { im, own, ws, ai, spaces, emit }
})
vi.mock('../../client', () => ({ im: h.im, APP_VERSION: '0', MOCK_ENABLED: false }))
vi.mock('@im/ui', () => ({ avatarColorVar: () => '', avatarInitial: () => '' }))

const target = { addEventListener: () => undefined, removeEventListener: () => undefined }
vi.stubGlobal('document', { ...target, visibilityState: 'visible', hasFocus: () => true })
vi.stubGlobal('window', { ...target })
vi.stubGlobal('location', { hash: '', href: 'http://localhost/' })
vi.stubGlobal('history', { replaceState: (_: unknown, __: unknown, url: string) => (location.hash = url), pushState: () => undefined })

const session = await import('../../im/session')
const ai = await import('../../im/ai')
const mode = await import('../../im/ai-mode')
const chats = await import('../chats')
const { closeSummary, hasUnread, summarize, summaryOf } = await import('../summary')
const { translateTo, useWriting } = await import('../writing')
const { useStream } = await import('../../chat/stream')
const { dismissToast, toasts } = await import('../../im/notify')

const { view, activeConvId, openConversation } = session
const settle = () => new Promise((r) => setTimeout(r, 30))
const toasted = () => toasts.value.map((t) => t.text)

const status = (more = {}) => ({ available: true, app_id: 1, features: [{ feature: 'chat', available: true, may_use_public: false }], quota: { daily_limit: 100, used: 12, used_pct: 12, resets_at: '' }, kb_space_count: 4, context_rounds: 20, ...more })
const last = (id: string, at: string, extra: Partial<StoredMessage> = {}) => ({ id, conv_id: 0, kind: 'text', content: { text: id }, sender_kind: 'user', sender_id: 9, hlc: '1', created_at: at, ...extra })
const conv = (id: number, extra: Partial<StoredConversation>): StoredConversation => ({ id, type: 'app', peer_app_id: 1, max_seq: 2, read_seq: 2, status: 'active', ...extra })
const CONVS = [
  conv(8, { type: 'group', name: '机房', peer_app_id: undefined }),
  conv(3120, { title: '差旅', last_msg: last('a', '2026-12-24T01:00:00Z') }),
  conv(3121, { title: '纪要', last_msg: last('b', '2026-12-23T01:00:00Z') }),
  conv(77, { peer_app_id: 5, last_msg: last('c', '2026-12-22T01:00:00Z') }),
]
/** 每次声明在看的会话（0 是不看了）。 */
const watched = () => h.ws.mock.calls.filter(([t]) => t === 'conv.watch').map(([, d]) => d.conv_id)

/** 发出去的提问和带的模型。 */
const asked = () => h.ws.mock.calls.filter(([t]) => t === 'msg.send').map(([, d]) => [(d.content as { text: string }).text, d.model_id])

let sendError: Error | undefined
beforeAll(async () => {
  h.ws.mockImplementation(async (t, d) => {
    if (t === 'sync.convs') return { items: CONVS }
    if (t === 'read.mark') return { read_seq: d.read_seq, unread: 0, max_seq: d.read_seq }
    if (t === 'sync.msgs') return { items: [], has_more: false }
    if (t !== 'msg.send') return {}
    if (sendError) throw sendError
    return { seq: 3, hlc: '117942505439232100', created_at: '2026-12-24T01:00:00Z', content: d.content }
  })
  h.ai.status.mockResolvedValue(status())
  h.ai.models.mockResolvedValue({ items: [] })
  session.start()
  await settle()
})
beforeEach(() => {
  vi.clearAllMocks()
  h.spaces.list.mockResolvedValue({ items: [{ id: 3 }, { id: 15 }] })
  sendError = undefined
  for (const t of [...toasts.value]) dismissToast(t.id)
})
afterAll(async () => {
  session.stop()
  await settle()
  vi.unstubAllGlobals()
})

describe('消息页和 AI 助手页', () => {
  it('AI 对话在 AI 助手页打开，其余在消息页；来回切换时各自回到上次开着的，不重复声明', async () => {
    expect(session.aiConvs.value.map((c) => c.id)).toEqual([3120, 3121])
    await openConversation(8)
    session.openAiEntry()
    expect([view.value, activeConvId.value]).toEqual(['ai', 3120]) // 最近的一个
    await settle()
    await openConversation(3121)
    await settle()
    expect(location.hash).toBe('#/ai/3121')
    view.value = 'messages'
    expect(activeConvId.value).toBe(8)
    await settle()
    view.value = 'contacts'
    session.openAiEntry()
    expect([view.value, activeConvId.value]).toEqual(['ai', 3121])
    await settle()
    expect(watched()).toEqual([8, 3120, 3121, 8, 0, 3121])
  })

  it('打开之后才知道是 AI 对话：换到 AI 助手页，只声明一次', async () => {
    await openConversation(8)
    vi.clearAllMocks()
    void openConversation(3120, 'messages')
    await settle()
    expect([view.value, activeConvId.value, watched()]).toEqual(['ai', 3120, [3120]])
  })

  it('普通应用的会话留在消息页', async () => {
    await openConversation(77)
    await settle()
    expect(view.value).toBe('messages')
  })
})

describe('提问', () => {
  it('新对话第一次提问时才建立，带着选的模型', async () => {
    session.newAiChat()
    expect([view.value, activeConvId.value, h.ai.createChat.mock.calls.length]).toEqual(['ai', 0, 0])
    h.ai.createChat.mockResolvedValue(conv(3200, { max_seq: 0, read_seq: 0 }))
    ai.pickedModel.value = '3:deepseek-chat'
    expect(await chats.ask('怎么报销')).toBe(true)
    await settle()
    expect(activeConvId.value).toBe(3200)
    expect(h.ws.mock.calls.find(([t]) => t === 'msg.send')![1]).toMatchObject({ conv_id: 3200, kind: 'text', content: { text: '怎么报销' }, model_id: '3:deepseek-chat' })
    ai.pickedModel.value = undefined
  })

  it('等着新建时去看了别的对话：照样提问，不把人拉回来；没建成的把问题还回去', async () => {
    session.newAiChat()
    let created!: (c: StoredConversation) => void
    h.ai.createChat.mockReturnValueOnce(new Promise((r) => (created = r)))
    const asked = chats.ask('问题')
    await openConversation(3121)
    created(conv(3201, { max_seq: 0, read_seq: 0 }))
    expect([await asked, activeConvId.value]).toEqual([true, 3121])
    session.newAiChat()
    h.ai.createChat.mockRejectedValueOnce(new ApiError(429, 'rate_limited', '新建太频繁'))
    expect([await chats.ask('问题'), toasted()]).toEqual([false, ['新建太频繁']])
  })

  it('问文件库：带着检索范围和这种模式选的模型；没被接受的重发仍问文件库；重新生成在原来的空间里找', async () => {
    await openConversation(3120)
    ai.pickedModel.value = '3:deepseek-chat' // 对话模式选的，不带过去
    mode.aiMode.value = 'kb'
    mode.kbSpaces.value = [3]
    ai.pickedModel.value = '1:kb'
    const asked = () => h.ai.askKb.mock.calls.map(([req]) => req)
    const accept = (req: { msg_id: string; question: string }) => ({ task_id: 'k1', state: 'streaming', question: { id: req.msg_id, seq: 9, hlc: '117942505439232900', sender_id: 9, created_at: '2026-12-24T01:00:00Z', content: { text: req.question } } })
    h.ai.askKb.mockRejectedValueOnce(new ApiError(429, 'ai_queue_full', '排队的人太多')).mockImplementation(async (req) => accept(req))
    await chats.ask('怎么报销')
    await settle()
    const sent = session.activeMessages.value.at(-1)!
    expect(sent.local).toMatchObject({ status: 'failed', error: '排队的人太多' })
    mode.aiMode.value = 'chat' // 重发以前换了模式
    mode.kbSpaces.value = []
    chats.resendAsk(sent.id)
    await settle()
    const req = { question: '怎么报销', conv_id: 3120, msg_id: sent.id, space_ids: [3], model_id: '1:kb' }
    expect([asked(), h.ws.mock.calls.filter(([t]) => t === 'msg.send')]).toEqual([[req, req], []])
    expect(ai.aiTasks.get('k1')).toMatchObject({ feature: 'kb', convId: 3120, spaceIds: [3], replyTo: { msg_id: sent.id, seq: 9 } })
    ai.aiTasks.clear()
    h.ai.regenerate.mockResolvedValueOnce({ task_id: 'k2', state: 'streaming' })
    await chats.regenerate({ msgId: sent.id, feature: 'kb', spaceIds: [3] })
    expect(h.ai.regenerate).toHaveBeenLastCalledWith({ msg_id: sent.id, feature: 'kb', space_ids: [3], model_id: '1:kb' })
    ai.aiTasks.clear()
    ai.pickedModel.value = undefined
    mode.aiMode.value = 'kb'
    ai.pickedModel.value = undefined
    expect(ai.askOptions()).toEqual({ kb: {} })
    mode.aiMode.value = 'chat'
  })

  it('指定的空间后来没有权限了：重发、重新生成、接着问都去掉它；一个都不剩时说明，不改成在全部空间里找', async () => {
    await openConversation(3120)
    const spaces = () => [...h.ai.askKb.mock.calls, ...h.ai.regenerate.mock.calls].map(([req]) => req.space_ids)
    const refuse = new ApiError(404, 'not_found', '指定的空间不存在，或你没有权限')
    h.ai.askKb.mockRejectedValue(refuse)
    h.ai.regenerate.mockRejectedValue(refuse)
    mode.aiMode.value = 'kb'
    mode.kbSpaces.value = [3, 15]
    await chats.ask('怎么报销')
    await settle()
    const id = session.activeMessages.value.at(-1)!.id
    h.spaces.list.mockResolvedValue({ items: [{ id: 3 }] })
    await chats.regenerate({ msgId: 'old', feature: 'kb', spaceIds: [3, 15] }) // 被拒绝后重新取空间列表
    await settle()
    await chats.regenerate({ msgId: 'old', feature: 'kb', spaceIds: [3, 15] })
    await chats.resendAsk(id)
    await settle()
    expect(spaces()).toEqual([[3, 15], [3], [3, 15], [3]])
    vi.clearAllMocks()
    for (const t of [...toasts.value]) dismissToast(t.id)
    mode.kbSpaces.value = [15]
    expect(await chats.ask('再问')).toBe(false) // 问题留在输入框里
    await chats.regenerate({ msgId: 'old', feature: 'kb', spaceIds: [15] })
    expect([spaces(), mode.kbSpaces.value, new Set(toasted())]).toEqual([[], [15], new Set(['原来指定的空间已经没有权限，请选好检索范围再问一次'])])
    // 照提示另选了范围：重发、重新生成用现在选的
    mode.kbSpaces.value = [3]
    await chats.regenerate({ msgId: 'old', feature: 'kb', spaceIds: [15] })
    session.engine.resend(3120, id, { kb: { space_ids: [15] } })
    await settle()
    vi.clearAllMocks()
    await chats.resendAsk(id)
    await settle()
    expect(spaces()).toEqual([[3]])
    // 选“全部有权限的空间”也是另选；只是一直没选的不算，不悄悄放宽
    for (const picked of [true, false]) {
      vi.clearAllMocks()
      mode.resetAiModes()
      mode.aiMode.value = 'kb'
      if (picked) mode.kbSpaces.value = []
      session.engine.resend(3120, id, { kb: { space_ids: [15] } })
      await settle()
      vi.clearAllMocks()
      await chats.resendAsk(id)
      await chats.regenerate({ msgId: 'old', feature: 'kb', spaceIds: [15] })
      await settle()
      expect(spaces()).toEqual(picked ? [undefined, undefined] : [])
    }
    // 只管选了以后的下一次提问；换到别的对话不带着
    mode.resetAiModes()
    mode.openAiChat(3120)
    mode.aiMode.value = 'kb'
    mode.kbSpaces.value = []
    expect(mode.pickedAll.value).toBe(true)
    for (const other of [0, 3121]) {
      mode.openAiChat(other)
      mode.aiMode.value = 'kb'
      expect(mode.pickedAll.value).toBe(false)
    }
    mode.openAiChat(3120)
    expect(mode.pickedAll.value).toBe(true)
    await chats.ask('年假几天')
    await settle()
    expect(mode.pickedAll.value).toBe(false)
    vi.clearAllMocks()
    mode.kbSpaces.value = [15]
    // 点了发送、正在核对权限时改选“全部”：照新选的问
    const late = chats.ask('年假几天')
    mode.kbSpaces.value = []
    await late
    await settle()
    expect([spaces(), mode.kbSpaces.value]).toEqual([[undefined], []])
    vi.clearAllMocks()
    mode.kbSpaces.value = [15]
    // 空间列表取不到：照原样带上，由接口判断
    h.spaces.list.mockRejectedValue(new Error('断网'))
    await chats.regenerate({ msgId: 'old', feature: 'kb', spaceIds: [15] })
    expect(spaces()).toEqual([[15]])
    mode.kbSpaces.value = []
    mode.aiMode.value = 'chat'
    h.ai.askKb.mockReset()
    h.ai.regenerate.mockReset()
  })

  it('刷新以前发起的没答成：不知道指定了哪些空间，重新生成用对话现在的范围', async () => {
    await openConversation(3120)
    mode.aiMode.value = 'kb'
    mode.kbSpaces.value = [3]
    h.emit('onPush', { t: 'ai.delta', d: { task_id: 'old', feature: 'kb', conv_id: 3120, state: 'error', chunk_no: 0, err: { code: 'internal', msg: '出错' } } })
    h.ai.regenerate.mockResolvedValueOnce({ task_id: 'new', state: 'queued', queue_pos: 1 })
    h.ai.task.mockRejectedValueOnce(new ApiError(404, 'not_found', '任务不存在'))
    await chats.regenerate({ msgId: 'q', feature: 'kb' }, 'old')
    expect(h.ai.regenerate.mock.lastCall![0].space_ids).toEqual([3])
    // 本机发起的、当时没指定：还是全部
    ai.aiTasks.clear()
    ai.aiTasks.track({ task_id: 'n2', state: 'queued' }, { feature: 'kb', convId: 3120 })
    h.ai.regenerate.mockResolvedValueOnce({ task_id: 'n3', state: 'queued', queue_pos: 1 })
    await chats.regenerate({ msgId: 'q', feature: 'kb' }, 'n2')
    expect(h.ai.regenerate.mock.lastCall![0].space_ids).toBeUndefined()
    ai.aiTasks.clear()
    mode.kbSpaces.value = []
    mode.aiMode.value = 'chat'
  })

  it('收到撤回提问的事件：正在生成的收掉', async () => {
    const reply_to = { msg_id: 'asked', seq: 1, sender_id: 9 }
    h.emit('onPush', { t: 'ai.delta', d: { task_id: 'r1', feature: 'chat', conv_id: 8, state: 'streaming', chunk_no: 0, reply_to } })
    expect(ai.aiTaskList.value).toHaveLength(1)
    h.emit('onPush', { t: 'msg.push', d: { id: 'rc', conv_id: 999, seq: 1, kind: 'system', sender_kind: 'system', sender_id: 0, content: { event: 'recall', msg_id: 'asked' } } })
    expect(ai.aiTaskList.value).toEqual([])
    await settle()
  })

  it('没被接受：马上标失败，写明原因', async () => {
    await openConversation(3120)
    sendError = new WsRequestError('ai_quota_exceeded', '今天的 AI 额度已用完，明天 0 点恢复。')
    await chats.ask('再问一个')
    await settle()
    expect(session.activeMessages.value.at(-1)?.local).toMatchObject({ status: 'failed', error: '今天的 AI 额度已用完，明天 0 点恢复。' })
  })

  it('没被接受的重发：用现在选的模型，不带已经不能选的；消息页发别的会话不受影响', async () => {
    await openConversation(3120)
    ai.pickedModel.value = 'gone'
    sendError = new WsRequestError('ai_model_not_allowed', '这个模型不能用')
    await chats.ask('换个模型')
    await settle()
    ai.pickedModel.value = undefined
    sendError = undefined
    ai.aiModels.value = [{ model_id: 'a' }] as never
    chats.resendAsk(session.activeMessages.value.at(-1)!.id)
    await settle()
    expect(asked()).toEqual([['换个模型', 'gone'], ['换个模型', undefined]])
  })

  it('重发时没另选模型：原来的还能选、或可选的还没取到，就仍用原来的；另选了就用选的', async () => {
    await openConversation(3120)
    ai.aiModels.value = [{ model_id: 'a' }, { model_id: 'inner' }] as never
    ai.pickedModel.value = 'inner'
    sendError = new WsRequestError('ai_queue_full', '排队的人太多')
    await chats.ask('用内网的')
    await settle()
    const id = session.activeMessages.value.at(-1)!.id
    const again = async (picked?: string) => {
      ai.pickedModel.value = picked
      chats.resendAsk(id)
      await settle()
    }
    await again() // 重启以后没有选过
    ai.aiModels.value = []
    await again()
    ai.aiModels.value = [{ model_id: 'a' }, { model_id: 'inner' }] as never
    await again('a')
    ai.pickedModel.value = undefined
    ai.aiModels.value = []
    expect(asked().map(([, m]) => m)).toEqual(['inner', 'inner', 'inner', 'a'])
  })

  it('新对话的第一个提问就没被接受：删除后马上从列表里消失，晚到的推送不带回来', async () => {
    session.newAiChat()
    h.ai.createChat.mockResolvedValue(conv(3300, { max_seq: 0, read_seq: 0 }))
    h.ai.removeChat.mockResolvedValue(undefined)
    sendError = new WsRequestError('ai_queue_full', '排队的人太多')
    await chats.ask('问题')
    await settle()
    const chat = session.aiConvs.value.find((c) => c.id === 3300)!
    expect(await chats.removeChat(chat)).toBe(true)
    h.emit('onPush', { t: 'event.push', d: { kind: 'conv_settings', conv_id: 3300, pinned: false, muted: false, hidden_seq: 0 } })
    await settle()
    expect([session.aiConvs.value.some((c) => c.id === 3300), await session.engine.listMessages(3300), activeConvId.value]).toEqual([false, [], 0])
  })

  it('“@AI 助手”只在群里带上', async () => {
    for (const id of [8, 77]) {
      await openConversation(id)
      await settle()
      await session.sendText('@AI 助手 在吗', { mentionAi: true })
    }
    await settle()
    expect(h.ws.mock.calls.filter(([t]) => t === 'msg.send').map(([, d]) => (d.content as { mention_apps?: number[] }).mention_apps)).toEqual([[1], undefined])
  })

  it('重新生成：马上显示出来，没生成成的那次由它代替；说用不了时重新取状态', async () => {
    await openConversation(3120)
    h.emit('onPush', { t: 'ai.delta', d: { task_id: 'old', feature: 'chat', conv_id: 3120, state: 'error', chunk_no: 0, err: { code: 'internal', msg: '出错' } } })
    h.ai.regenerate.mockResolvedValueOnce({ task_id: 'new', state: 'queued', queue_pos: 2 })
    await chats.regenerate({ msgId: 'q', feature: 'chat' }, 'old')
    expect(h.ai.regenerate).toHaveBeenCalledWith({ msg_id: 'q', feature: 'chat' })
    expect(ai.aiTaskList.value).toMatchObject([{ id: 'new', state: 'queued', queuePos: 2, convId: 3120 }])
    // 还没生成完，连点不再发；请求在路上时也一样
    await chats.regenerate({ msgId: 'q', feature: 'chat' })
    expect(h.ai.regenerate).toHaveBeenCalledTimes(1)
    let refuse!: (e: Error) => void
    h.ai.regenerate.mockReturnValueOnce(new Promise((_, r) => (refuse = r)))
    const first = chats.regenerate({ msgId: 'q2', feature: 'chat' })
    void chats.regenerate({ msgId: 'q2', feature: 'chat' })
    expect([[...chats.busyQuestions()].sort(), h.ai.regenerate.mock.calls.length]).toEqual([['q', 'q2'], 2])
    refuse(new ApiError(503, 'ai_unavailable', 'AI 服务暂时不可用'))
    await first
    expect([...chats.busyQuestions()]).toEqual(['q'])
    expect([toasted(), h.ai.status.mock.calls.length, h.ai.models.mock.calls.length]).toEqual([['AI 服务暂时不可用'], 1, 1])
  })
})

describe('刷新以前问文件库没答成：重新生成', () => {
  const again = async (id: string, back: object | Error) => {
    h.emit('onPush', { t: 'ai.delta', d: { task_id: id, feature: 'kb', conv_id: 3120, state: 'error', chunk_no: 0, reply_to: { msg_id: 'old', seq: 1, sender_id: 9 }, err: { code: 'ai_unavailable', msg: '出错' } } })
    if (back instanceof Error) h.ai.task.mockRejectedValue(back)
    else h.ai.task.mockResolvedValue({ task_id: id, feature: 'kb', conv_id: 3120, state: 'error', chunk_no: 0, text: '', created_at: '', ...back })
    h.ai.regenerate.mockResolvedValue({ task_id: `${id}-2`, state: 'queued' })
    await chats.regenerate({ msgId: 'old', feature: 'kb' }, id)
    await settle()
    const sent = h.ai.regenerate.mock.calls.map(([req]) => req.space_ids)
    ai.aiTasks.clear()
    vi.clearAllMocks()
    return sent
  }

  it('照任务里指定的空间；没有权限的去掉；没有指定的是全部；都不知道才用现在选的', async () => {
    await openConversation(3120)
    mode.resetAiModes()
    mode.openAiChat(3120)
    mode.aiMode.value = 'kb'
    h.spaces.list.mockResolvedValue({ items: [{ id: 3 }, { id: 4 }] })
    mode.kbSpaces.value = [4]
    expect(await again('lost1', { space_ids: [3, 15] })).toEqual([[3]])
    expect(await again('lost2', { space_ids: [] })).toEqual([undefined])
    expect(await again('lost3', {})).toEqual([[4]])
    expect(await again('lost4', new ApiError(404, 'not_found', '任务不存在'))).toEqual([[4]])
    // 没取到：不猜，说明没能重新生成
    for (const t of [...toasts.value]) dismissToast(t.id)
    expect(await again('lost5', new TypeError('断网'))).toEqual([])
    expect(toasted()).toEqual(['没能重新生成，请再试一次'])
    // 原来指定的都没有权限了，又没有另选：说明原因
    mode.resetAiModes()
    mode.openAiChat(3120)
    mode.aiMode.value = 'kb'
    for (const t of [...toasts.value]) dismissToast(t.id)
    expect(await again('lost6', { space_ids: [15] })).toEqual([])
    expect(toasted()).toEqual(['原来指定的空间已经没有权限，请选好检索范围再问一次'])
    // 等的时候换到了选过“全部”的对话：那边选的不算
    mode.openAiChat(3121)
    mode.aiMode.value = 'kb'
    mode.kbSpaces.value = []
    mode.openAiChat(3120)
    let release = (_: unknown): void => undefined
    h.spaces.list.mockReturnValueOnce(new Promise((r) => (release = r)))
    const waiting = again('lost7', { space_ids: [15] })
    await openConversation(3121)
    mode.openAiChat(3121)
    expect(mode.pickedAll.value).toBe(true)
    release({ items: [{ id: 3 }, { id: 4 }] })
    expect(await waiting).toEqual([])
    // 那边选的是具体空间，也不算
    mode.kbSpaces.value = [4]
    await openConversation(3120)
    mode.openAiChat(3120)
    h.spaces.list.mockReturnValueOnce(new Promise((r) => (release = r)))
    const next = again('lost8', { space_ids: [15] })
    await openConversation(3121)
    mode.openAiChat(3121)
    expect(mode.kbSpaces.value).toEqual([4])
    release({ items: [{ id: 3 }, { id: 4 }] })
    expect(await next).toEqual([])
  })

  it('不知道原来指定的空间：用点按钮那一刻的范围，查任务时再换的不算', async () => {
    await openConversation(3120)
    mode.resetAiModes()
    mode.openAiChat(3120)
    mode.aiMode.value = 'kb'
    h.spaces.list.mockResolvedValue({ items: [{ id: 3 }, { id: 4 }] })
    mode.kbSpaces.value = [3]
    const waiting = again('lost9', {})
    mode.kbSpaces.value = [4]
    expect(await waiting).toEqual([[3]])
  })
})

describe('模式和检索范围按对话记', () => {
  const [q, a] = [last('q', '', { conv_id: 5 }), last('a', '', { conv_id: 5, ai: { feature: 'kb', kb: { space_ids: [3], space_count: 1 } } as never })]
  const kbTask = { id: 't', feature: 'kb', convId: 5, replyTo: { msg_id: 'q', seq: 1, sender_id: 9 }, spaceIds: [15], state: 'streaming', text: '', since: 0 } as never
  const now = () => [mode.aiMode.value, mode.kbSpaces.value]
  beforeEach(() => mode.resetAiModes())
  afterAll(() => mode.resetAiModes())

  it('以前用的：没发出去的提问、正在回答的任务、最近的回答；都没有时看最后一条，仍看不出来就没有', () => {
    const [chat, kb] = [{ mode: 'chat', spaces: [] }, (...spaces: number[]) => ({ mode: 'kb', spaces })]
    const failed = (ask: object) => ({ ...q, id: 'f', local: { status: 'failed' as const, ask } })
    expect(chats.askedIn(5, undefined, [a, q], [])).toEqual(kb(3)) // 最后一条是还没有回答的提问
    expect(chats.askedIn(5, undefined, [a, q], [kbTask])).toEqual(kb(15))
    expect([chats.askedIn(5, undefined, [a, failed({ kb: {} })], []), chats.askedIn(5, undefined, [a, failed({})], [])]).toEqual([kb(), chat])
    // 刷新后、别的电脑上发起的：任务里没有空间，不当成全部，接着往前找
    const unknown = { ...(kbTask as object), spaceIds: undefined } as never
    expect([chats.askedIn(5, undefined, [a, q], [unknown]), chats.askedIn(5, conv(5, { last_msg: a }), [], [unknown])]).toEqual([kb(3), kb(3)])
    const talk = { ...a, id: 'a0', ai: { feature: 'chat' } as never }
    expect([chats.askedIn(5, undefined, [a, talk, q], [unknown]), chats.askedIn(5, undefined, [talk, q], [unknown])]).toEqual([kb(3), kb()])
    const other = { ...a, conv_id: 6 }
    expect(chats.askedIn(5, undefined, [q, other], [])).toBeUndefined()
    expect(chats.askedIn(5, conv(5, { last_msg: a }), [other], [])).toEqual(kb(3))
    expect(chats.askedIn(0, undefined, [a], [kbTask])).toBeUndefined()
  })

  it('资料晚到时补上；自己改过的不覆盖；切走再回来不变，不带上别的对话的', () => {
    mode.openAiChat(5)
    expect(now()).toEqual(['chat', []])
    mode.openAiChat(5, { mode: 'kb', spaces: [3] })
    expect(now()).toEqual(['kb', [3]])
    mode.openAiChat(6) // 看不出来的：对话、全部空间
    expect(now()).toEqual(['chat', []])
    mode.aiMode.value = 'kb'
    mode.kbSpaces.value = [15]
    mode.openAiChat(6, { mode: 'chat', spaces: [] })
    expect(now()).toEqual(['kb', [15]])
    mode.openAiChat(5)
    expect(now()).toEqual(['kb', [3]])
  })

  it('新对话接着用刚才的模式，从全部空间开始；选好没问的留着；问了以后归建好的对话', async () => {
    mode.openAiChat(5, { mode: 'kb', spaces: [3] })
    mode.openAiChat(0)
    expect(now()).toEqual(['kb', []])
    mode.kbSpaces.value = [15]
    mode.openAiChat(6, { mode: 'chat', spaces: [] })
    mode.openAiChat(0)
    expect(now()).toEqual(['kb', [15]])
    session.newAiChat()
    h.ai.createChat.mockResolvedValue(conv(3400, { max_seq: 0, read_seq: 0 }))
    h.ai.askKb.mockRejectedValueOnce(new ApiError(429, 'ai_queue_full', '排队的人太多'))
    await chats.ask('怎么报销')
    mode.openAiChat(3400)
    expect(now()).toEqual(['kb', [15]])
    mode.openAiChat(0)
    expect(now()).toEqual(['kb', []])
    await settle()
  })
})

it('工作台“问文件库”：新对话、知识库模式、全部空间，不管原来开着什么、选了什么', async () => {
  session.newAiChat()
  mode.openAiChat(0)
  mode.aiMode.value = 'kb'
  mode.kbSpaces.value = [15] // 选好没问的
  await openConversation(3120)
  mode.openAiChat(3120)
  view.value = 'workbench'
  chats.askFiles('出差报销需要哪些材料？')
  expect([view.value, activeConvId.value, mode.aiMode.value, mode.kbSpaces.value, chats.broughtAsk.value]).toEqual(['ai', 0, 'kb', [], '出差报销需要哪些材料？'])
  mode.openAiChat(0) // AI 助手页打开时再来一次
  expect([mode.aiMode.value, mode.kbSpaces.value]).toEqual(['kb', []])
  chats.broughtAsk.value = ''
  mode.resetAiModes()
  await settle()
})

describe('对话列表', () => {
  it('删除：从列表里移除，正开着的换成新对话', async () => {
    await openConversation(3121)
    h.ai.removeChat.mockResolvedValue(undefined)
    expect(await chats.removeChat(CONVS[2]!)).toBe(true)
    await settle()
    expect([session.aiConvs.value.some((c) => c.id === 3121), view.value, activeConvId.value]).toEqual([false, 'ai', 0])
  })

  it('上次开着的在别的终端删掉了：从入口进来、从别的页面回来都不再打开它', async () => {
    const list = session.aiConvs.value.map((c) => c.id)
    await openConversation(3120)
    await settle()
    const seq = session.aiConvs.value.find((c) => c.id === 3120)!.max_seq
    const set = (hidden_seq: number) => h.emit('onPush', { t: 'event.push', d: { kind: 'conv_settings', conv_id: 3120, pinned: false, muted: false, hidden_seq } })
    for (const away of ['contacts', 'messages'] as const) {
      view.value = away
      if (away === 'messages') await openConversation(8)
      set(seq)
      await settle()
      session.openAiEntry()
      expect([view.value, activeConvId.value]).toEqual(['ai', list.find((id) => id !== 3120) ?? 0])
      set(0)
      await settle()
      await openConversation(3120)
      await settle()
    }
  })

  it('会话列表里的入口：按最近一个的时间排，不跟着某个对话置顶；没提过问的人也有，在最后', async () => {
    const entries = () => session.convEntries.value.map((e) => (e.kind === 'ai' ? 'ai' : e.conv.id))
    await session.engine.putConversation(conv(9, { type: 'group', name: '值班', peer_app_id: undefined, pinned: true, last_msg: last('d', '2026-12-01T01:00:00Z') }))
    await session.engine.putConversation(conv(3120, { title: '差旅', max_seq: 90, last_msg: last('e', '2099-12-24T01:00:00Z') }))
    await vi.waitFor(() => expect(entries().slice(0, 2)).toEqual([9, 'ai']))
    const appId = ai.aiAppId.value
    ai.aiAppId.value = 99
    const entry = session.convEntries.value.at(-1)!
    expect([entry.kind, entry.conv.id, entry.unread, session.convDisplay(entry)]).toMatchObject(['ai', 0, 0, { title: 'AI 助手', time: 0 }])
    ai.aiAppId.value = undefined
    expect(entries()).not.toContain('ai')
    ai.aiAppId.value = appId
  })

  it('分成今天、本周、更早；写明是哪种模式', () => {
    const now = new Date(2026, 11, 24, 12).getTime() // 周四
    const at = (d: number, hour: number) => new Date(2026, 11, d, hour, 5).toISOString()
    const kb = { ai: { feature: 'kb' } } as Partial<StoredMessage>
    const groups = chats.groupChats([conv(1, { title: '报销', last_msg: last('a', at(24, 9), kb) }), conv(2, { last_msg: last('b', at(21, 14)) }), conv(3, { title: '周报', last_msg: last('c', at(20, 8), { ai: { feature: 'chat' } } as never) })], now)
    expect(groups.map((g) => [g.label, g.items.map((i) => [i.title, i.note])])).toEqual([
      ['今天', [['报销', '知识库问答 · 09:05']]],
      ['本周', [['新对话', '周一 14:05']]],
      ['更早', [['周报', '对话 · 周日']]],
    ])
  })

  it('名称 1 到 30 个字，前后的空格不算；没保存时给出原因', async () => {
    expect([chats.titleProblem('  '), chats.titleProblem(` ${'字'.repeat(30)} `), chats.titleProblem('字'.repeat(31))]).toEqual(['请填写名称', undefined, '最多 30 个字'])
    h.ai.renameChat.mockRejectedValueOnce(new ApiError(404, 'not_found', '会话不存在')).mockResolvedValueOnce(conv(3120, { title: '报销标准' }))
    expect(await chats.renameChat(3120, ' 报销标准 ')).toBe('会话不存在')
    expect(await chats.renameChat(3120, ' 报销标准 ')).toBeUndefined()
    expect(h.ai.renameChat).toHaveBeenCalledWith(3120, '报销标准')
    await vi.waitFor(() => expect(session.aiConvs.value.find((c) => c.id === 3120)?.title).toBe('报销标准'))
  })
})

describe('翻看前面的消息时', () => {
  const row = (key: string, more = {}) => ({ kind: 'message', key, mine: false, ...more }) as RowVM
  function stream(first: RowVM[]) {
    const rows = shallowRef<RowVM[]>(first)
    const s = useStream(shallowRef(undefined), rows)
    const show = async (...list: RowVM[]) => {
      rows.value = list
      await nextTick()
      return s.unseen.value
    }
    return { s, show }
  }

  it('“N 条新消息”只数别人新发的：排队、正在生成的回答和自己的不算，也不挡住后面的', async () => {
    const { s, show } = stream([row('a')])
    await show(row('a'), row('b'))
    s.onBottom(false)
    const live = row('ai:t', { ai: { live: 'queued' } })
    expect(await show(row('a'), row('b'), live)).toBe(0)
    expect(await show(row('0'), row('a'), row('b'), row('c'), row('d', { mine: true }), row('e'), live)).toBe(2)
    expect(await show(row('b'), row('c'), row('d', { mine: true }), row('e'), row('answer'))).toBe(3)
    s.onBottom(true)
    expect(await show(row('answer'), row('f'))).toBe(0)
  })

  it('跳到某条消息后高亮 2.2 秒；接着跳到另一条，从那时重新算', async () => {
    vi.useFakeTimers()
    try {
      const { s } = stream([row('a'), row('b')])
      const jump = async (key: string) => {
        session.locateTarget.value = { key, seq: 1 }
        await nextTick()
        s.onReached(key)
        await nextTick()
        return [s.highlightKey.value, s.targetKey.value]
      }
      expect(await jump('a')).toEqual(['a', undefined])
      vi.advanceTimersByTime(2000)
      expect(await jump('b')).toEqual(['b', undefined])
      vi.advanceTimersByTime(2000)
      expect(s.highlightKey.value).toBe('b')
      vi.advanceTimersByTime(200)
      expect(s.highlightKey.value).toBeUndefined()
    } finally {
      vi.useRealTimers()
    }
  })

  it('回到底部看过的不再算进来', async () => {
    const { s, show } = stream([])
    await show(row('a'))
    s.onBottom(false)
    expect(await show(row('a'), row('b'), row('c'))).toBe(2)
    s.onBottom(true)
    s.onBottom(false)
    expect(await show(row('a'), row('b'), row('c'), row('d'))).toBe(1)
  })

  it('起点那条被撤回：提示还在', async () => {
    const { s, show } = stream([])
    await show(row('a'), row('b'))
    s.onBottom(false)
    expect(await show(row('a'), row('b'), row('c'), row('d'))).toBe(2)
    expect(await show(row('a'), row('b', { kind: 'system' }), row('c'), row('d'))).toBe(2)
  })
})

describe('会话总结', () => {
  const push = (d: Record<string, unknown>) => h.emit('onPush', { t: 'ai.delta', d: { task_id: 's1', feature: 'summary', conv_id: 8, state: 'streaming', chunk_no: 0, ...d } })
  const model = { name: 'qwen', provider: '', is_public: false }
  const result = (text: string, more = {}) => ({ text, ai: { task_id: 's1', feature: 'summary', model, finish: 'done', summary: { range: 'unread', conv_id: 8, msg_count: 48, truncated: false, ...more } } })

  it('边生成边显示，每行一个要点；关掉就没了', async () => {
    const show = vi.fn()
    h.ai.summary.mockResolvedValueOnce({ task_id: 's1', state: 'queued', queue_pos: 2 })
    const asking = summarize(8, 'unread', show)
    expect(show).not.toHaveBeenCalled() // 先打开会变成已读
    await asking
    expect([show.mock.calls.length, h.ai.summary.mock.calls]).toEqual([1, [[{ conv_id: 8, range: 'unread' }]]])
    expect(summaryOf(8)).toMatchObject({ title: '未读消息总结', caption: '仅你可见', status: '排队中，前面还有 1 人', canForward: false })
    push({ model })
    push({ chunk_no: 1, text: '- 明天评审\n\n请王强' })
    expect(summaryOf(8)).toMatchObject({ lines: ['明天评审', '请王强'], caption: '仅你可见 · 由 AI 生成，仅供参考 · 内网平台 · qwen', status: '正在总结…' })
    await summarize(8, 'unread', show) // 正在生成：不重复发起
    expect([h.ai.summary.mock.calls.length, show.mock.calls.length]).toEqual([1, 2])
    push({ state: 'done', chunk_no: 1, result: result('明天评审\n请王强审阅') })
    expect(summaryOf(8)).toMatchObject({ title: '未读消息总结（48 条）', lines: ['明天评审', '请王强审阅'], status: undefined, canForward: true })
    expect(summaryOf(3120)).toBeUndefined()
    closeSummary(8)
    expect([summaryOf(8), h.ai.stop.mock.calls.length]).toEqual([undefined, 0])
  })

  it('总结未读后打开会话、已读前移，这时才失败：不能再按未读重来，换成总结今天', async () => {
    h.emit('onPush', { t: 'msg.push', d: { ...last('u3', '2026-12-24T02:00:00Z', { sender_id: 17 }), conv_id: 8, seq: 3 } })
    await vi.waitFor(() => expect(hasUnread(8)).toBe(true))
    h.ai.summary.mockResolvedValueOnce({ task_id: 's1', state: 'streaming' })
    await summarize(8, 'unread', () => session.engine.markRead(8, 3))
    const failed = { state: 'error', err: { code: 'ai_unavailable', msg: 'AI 服务暂时不可用' } }
    push(failed)
    expect(summaryOf(8)!.retry).toEqual({ range: 'unread', label: '重新总结' }) // 还没报已读
    await vi.waitFor(() => expect(hasUnread(8)).toBe(false), 3000)
    expect(summaryOf(8)).toMatchObject({ problem: 'AI 服务暂时不可用', retry: { range: 'today', label: '总结今天', note: '这些消息已算已读，不能再按未读重新总结' } })
    h.ai.summary.mockResolvedValueOnce({ task_id: 's2', state: 'streaming' })
    await summarize(8, summaryOf(8)!.retry!.range)
    expect([h.ai.summary.mock.calls.map(([r]) => r.range), summaryOf(8)]).toMatchObject([['unread', 'today'], { taskId: 's2', title: '今天的消息总结', retry: undefined }])
    push({ ...failed, task_id: 's2' })
    expect(summaryOf(8)!.retry).toEqual({ range: 'today', label: '重新总结' })
    closeSummary(8)
  })

  it('总结未读后已读前移，又来了新的未读：重来仍是总结今天，不会只总结新来的', async () => {
    const come = (id: string, seq: number) => h.emit('onPush', { t: 'msg.push', d: { ...last(id, '2026-12-24T02:00:00Z', { sender_id: 17 }), conv_id: 8, seq } })
    come('u4', 4)
    await vi.waitFor(() => expect(hasUnread(8)).toBe(true))
    h.ai.summary.mockResolvedValueOnce({ task_id: 's1', state: 'streaming' })
    await summarize(8, 'unread', () => session.engine.markRead(8, 4))
    await vi.waitFor(() => expect(hasUnread(8)).toBe(false), 3000)
    come('u5', 5)
    await vi.waitFor(() => expect(hasUnread(8)).toBe(true))
    push({ state: 'error', err: { code: 'ai_unavailable', msg: 'AI 服务暂时不可用' } })
    expect(summaryOf(8)!.retry).toMatchObject({ range: 'today', label: '总结今天' })
    closeSummary(8)
  })

  it('总结未读后已读，再把会话从列表移除，这时才失败：仍换成总结今天', async () => {
    const come = (id: string, seq: number) => h.emit('onPush', { t: 'msg.push', d: { ...last(id, '2026-12-24T02:00:00Z', { sender_id: 17 }), conv_id: 8, seq } })
    come('u6', 6)
    await vi.waitFor(() => expect(hasUnread(8)).toBe(true))
    h.ai.summary.mockResolvedValueOnce({ task_id: 's1', state: 'streaming' })
    await summarize(8, 'unread', () => session.engine.markRead(8, 6))
    await vi.waitFor(() => expect(hasUnread(8)).toBe(false), 3000)
    h.own.convs = { settings: vi.fn(async () => ({ pinned: false, muted: false, hidden_seq: 6 })) }
    await session.hideConversation(8)
    expect(session.convEntries.value.some((e) => e.conv.id === 8)).toBe(false)
    push({ state: 'error', err: { code: 'ai_unavailable', msg: 'AI 服务暂时不可用' } })
    expect(summaryOf(8)!.retry).toMatchObject({ range: 'today', label: '总结今天' })
    delete h.own.convs
    closeSummary(8)
  })

  it('正在总结时换个范围再点：说明原因，不发请求、不打开会话、不停掉正在进行的', async () => {
    const show = vi.fn()
    let started = (_: unknown): void => undefined
    h.ai.summary.mockReturnValueOnce(new Promise((r) => (started = r)))
    const asking = summarize(8, 'unread', show)
    await summarize(8, 'today', show) // 还在发起
    expect(toasted()).toEqual(['正在总结未读消息，完成后再试'])
    dismissToast(toasts.value[0]!.id)
    started({ task_id: 's1', state: 'streaming' })
    await asking
    await summarize(8, 'today', show) // 正在生成
    expect(toasted()).toEqual(['正在总结未读消息，完成后再试'])
    expect([h.ai.summary.mock.calls.length, show.mock.calls.length, h.ai.stop.mock.calls.length, summaryOf(8)?.range]).toEqual([1, 1, 0, 'unread'])
    push({ state: 'done', chunk_no: 0, result: result('明天评审') })
    h.ai.summary.mockResolvedValueOnce({ task_id: 's2', state: 'streaming' })
    await summarize(8, 'today') // 完成后可以
    await summarize(8, 'unread')
    expect([toasted().at(-1), h.ai.summary.mock.calls.length]).toEqual(['正在总结今天的消息，完成后再试', 2])
    push({ task_id: 's2', state: 'done', chunk_no: 0, result: result('明天评审') })
    closeSummary(8)
  })

  it('没有可总结的：说明原因，不打开会话；没生成成的能重来，生成中关掉的一起停下', async () => {
    const show = vi.fn()
    h.ai.summary.mockRejectedValueOnce(new ApiError(400, 'ai_no_content', '这段时间没有可总结的消息'))
    await summarize(8, 'unread', show)
    expect([toasted(), show.mock.calls.length, summaryOf(8), h.ai.status.mock.calls.length]).toEqual([['这段时间没有可总结的消息'], 0, undefined, 0])
    h.ai.summary.mockResolvedValueOnce({ task_id: 's1', state: 'streaming' })
    await summarize(8, 'today')
    push({ state: 'error', err: { code: 'ai_unavailable', msg: 'AI 服务暂时不可用' } })
    expect(summaryOf(8)).toMatchObject({ title: '今天的消息总结', problem: 'AI 服务暂时不可用', status: undefined, canForward: false })
    h.ai.summary.mockResolvedValueOnce({ task_id: 's2', state: 'streaming' })
    await summarize(8, 'today')
    expect(summaryOf(8)).toMatchObject({ taskId: 's2', problem: undefined })
    h.ai.stop.mockResolvedValueOnce({ task_id: 's2', state: 'stopped', chunk_no: 0, text: '' })
    closeSummary(8)
    await settle()
    expect([h.ai.stop.mock.calls, ai.aiTaskList.value.some((t) => t.id === 's2')]).toEqual([[['s2']], false])
  })
})

describe('写作辅助', () => {
  const push = (id: string, d: Record<string, unknown>) => h.emit('onPush', { t: 'ai.delta', d: { task_id: id, feature: 'writing', action: 'polish', state: 'streaming', chunk_no: 0, ...d } })
  const model = { name: 'qwen', provider: '', is_public: false }
  const polish = { scene: 'chat', action: 'polish', text: '原文' }
  const started = (task_id: string) => ({ task_id, state: 'streaming' })
  const open = () => {
    const scope = effectScope()
    return { scope, w: scope.run(useWriting)! }
  }

  it('结束后才能用；重新生成换一份，原来的不留；关掉时没生成完的一起停下', async () => {
    const { scope, w } = open()
    expect(w.vm.value).toBeUndefined()
    h.ai.writing.mockResolvedValueOnce(started('w1'))
    await w.run(polish)
    push('w1', { model })
    push('w1', { chunk_no: 1, text: '润色' })
    expect(w.vm.value).toMatchObject({ text: '润色', status: '正在生成…', source: '内网平台 · qwen', ready: false })
    push('w1', { state: 'done', chunk_no: 1, result: { text: '润色好的\n', ai: { model } } })
    expect(w.vm.value).toMatchObject({ text: '润色好的', status: undefined, ready: true, stopped: false })
    h.ai.writing.mockResolvedValueOnce(started('w2'))
    h.ai.stop.mockResolvedValue({ task_id: 'w2', state: 'stopped', chunk_no: 0, text: '' })
    await w.again()
    expect([h.ai.writing.mock.calls, w.vm.value]).toMatchObject([[[polish], [polish]], { text: '', ready: false }])
    scope.stop()
    await settle()
    expect([h.ai.stop.mock.calls, ai.aiTaskList.value.filter((t) => t.feature === 'writing')]).toEqual([[['w2']], []])
  })

  it('发起还没回来就换了一次：前一次回来后停下，不顶掉后面的', async () => {
    const { scope, w } = open()
    let first = (_: unknown): void => undefined
    h.ai.writing.mockReturnValueOnce(new Promise((r) => (first = r))).mockResolvedValueOnce(started('w4'))
    h.ai.stop.mockResolvedValue({ task_id: 'w3', state: 'stopped', chunk_no: 0, text: '' })
    const slow = w.run(polish)
    await w.run({ ...polish, action: 'shorten' })
    first(started('w3'))
    await slow
    push('w4', { state: 'done', chunk_no: 0, result: { text: '缩写好的', ai: { model } } })
    expect([w.vm.value?.text, h.ai.stop.mock.calls]).toEqual(['缩写好的', [['w3']]])
    scope.stop()
  })

  it('服务器不可达时不发起，返回没有，原来的结果不动', async () => {
    const { scope, w } = open()
    h.ai.writing.mockResolvedValueOnce(started('w6'))
    await w.run(polish)
    push('w6', { state: 'done', chunk_no: 0, result: { text: '润色好的', ai: { model } } })
    h.emit('onStateChange', 'degraded')
    expect([w.run({ ...polish, action: 'shorten' }), w.again()]).toEqual([undefined, undefined])
    h.emit('onStateChange', 'online')
    expect([w.vm.value, h.ai.writing.mock.calls.length]).toMatchObject([{ text: '润色好的', ready: true }, 1])
    scope.stop()
  })

  it('没能发起、没生成成的说明原因，不能用；翻译按哪种文字多定方向', async () => {
    const { scope, w } = open()
    h.ai.writing.mockRejectedValueOnce(new ApiError(400, 'ai_no_content', '会话里还没有可参考的消息'))
    await w.run({ scene: 'chat', action: 'reply', conv_id: 8 })
    expect([w.vm.value, h.ai.status.mock.calls.length]).toMatchObject([{ problem: '会话里还没有可参考的消息', status: undefined, ready: false }, 0])
    h.ai.writing.mockResolvedValueOnce(started('w5'))
    await w.again()
    push('w5', { chunk_no: 1, text: '写了一半', model })
    push('w5', { state: 'error', err: { code: 'ai_unavailable', msg: 'AI 服务暂时不可用' } })
    expect(w.vm.value).toMatchObject({ text: '写了一半', problem: 'AI 服务暂时不可用', ready: false })
    scope.stop()
    expect(['周六 20:00 发布 v2', 'The pilot release 周六', '123'].map(translateTo)).toEqual(['en', 'zh', 'zh'])
  })
})

describe('可用状态', () => {
  it('额度：群里别人的回答结束时不算到自己头上；自己问的算', () => {
    const done = (sender_id: number, quota_used_pct: number) => h.emit('onPush', { t: 'ai.delta', d: { task_id: `g${sender_id}`, feature: 'chat', conv_id: 8, state: 'done', chunk_no: 1, quota_used_pct, reply_to: { msg_id: 'q', seq: 1, sender_id } } })
    ai.aiQuotaPct.value = 12
    done(17, 97)
    h.emit('onPush', { t: 'ai.delta', d: { task_id: 'g?', feature: 'chat', conv_id: 8, state: 'done', chunk_no: 1, quota_used_pct: 96 } }) // 不知道是谁问的
    expect(ai.aiQuotaPct.value).toBe(12)
    done(9, 14)
    expect(ai.aiQuotaPct.value).toBe(14)
    ai.aiQuotaPct.value = 12
  })

  it('可能改用公网模型时要提示：选的是内网的也一样', () => {
    const before = ai.aiStatus.value
    ai.aiStatus.value = status({ features: [{ feature: 'chat', available: true, may_use_public: true, model: { name: 'a', provider: '', is_public: false } }] }) as never
    expect([ai.groupMayUsePublic.value, ai.chatMayUsePublic.value]).toEqual([true, true])
    ai.aiStatus.value = before
    expect([ai.groupMayUsePublic.value, ai.chatMayUsePublic.value]).toEqual([false, false])
  })

  it('用不了写明原因，恢复后又能用；额度用完马上重新取；连不上服务器时不发请求', async () => {
    expect([ai.aiProblem('chat'), ai.aiQuotaPct.value]).toEqual([undefined, 12])
    const msg = '今天的 AI 额度已用完，明天 0 点恢复。'
    h.ai.status.mockResolvedValueOnce(status({ available: false, msg, features: [{ feature: 'chat', available: false, msg, may_use_public: false }] }))
    h.emit('onPush', { t: 'ai.delta', d: { task_id: 'x', feature: 'chat', conv_id: 3120, state: 'done', chunk_no: 3, quota_used_pct: 100 } })
    expect(ai.aiQuotaPct.value).toBe(100)
    await vi.waitFor(() => expect(ai.aiProblem('chat')).toBe(msg))
    await ai.refreshAi() // 刚取过
    expect(h.ai.status).toHaveBeenCalledTimes(1)
    h.emit('onStateChange', 'reconnecting')
    h.emit('onStateChange', 'degraded')
    await ai.refreshAi(true)
    expect([ai.aiProblem('chat'), h.ai.status.mock.calls.length]).toEqual(['恢复连接后可用', 1])
    h.emit('onStateChange', 'online')
    await vi.waitFor(() => expect(ai.aiProblem('chat')).toBeUndefined())
  })

  it('选的模型不再可选：换回默认的', async () => {
    const model = (id: string) => ({ model_id: id, name: id, provider: '', is_public: false, default: id === 'a', available: true })
    h.ai.models.mockResolvedValueOnce({ items: [{ feature: 'chat', models: [model('a'), model('b')] }] })
    await ai.refreshModels(true)
    ai.pickedModel.value = 'b'
    expect(ai.chatModel.value?.name).toBe('b')
    h.ai.models.mockResolvedValueOnce({ items: [{ feature: 'chat', models: [model('a')] }] })
    await ai.refreshModels(true)
    expect([ai.pickedModel.value, ai.chatModel.value?.name]).toEqual([undefined, 'a'])
    // 两种模式各有各的
    h.ai.models.mockResolvedValueOnce({ items: [{ feature: 'chat', models: [model('a')] }, { feature: 'kb', models: [model('k')] }] })
    await ai.refreshModels(true)
    mode.aiMode.value = 'kb'
    expect(ai.aiModels.value.map((m) => m.model_id)).toEqual(['k'])
    // 工作台写的是知识库选的那个；没选时没有
    expect(ai.pickedOption('kb')).toBeUndefined()
    ai.pickedModel.value = 'k'
    expect([ai.pickedOption('kb')?.name, ai.pickedOption('chat')]).toEqual(['k', undefined])
    mode.aiMode.value = 'chat'
    expect([ai.pickedOption('kb')?.name, ai.pickedOption('chat')]).toEqual(['k', undefined])
    mode.aiMode.value = 'kb'
    ai.pickedModel.value = undefined
    mode.aiMode.value = 'chat'
  })
})
