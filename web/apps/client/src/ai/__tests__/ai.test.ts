// @vitest-environment node
/** AI 助手页的接线：和消息页之间切换、新对话、提问、重新生成、删除、可用状态。 */
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import 'vue' // 在下面垫 document 之前加载
import { ApiError, WsRequestError, type StoredConversation, type StoredMessage } from '@im/core'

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
  const ai = { status: vi.fn(), models: vi.fn(), createChat: vi.fn(), renameChat: vi.fn(), removeChat: vi.fn(), regenerate: vi.fn(), task: vi.fn(), stop: vi.fn() }
  const own: Record<string, unknown> = { state: 'online', user: { id: 9, username: '', display_name: '林晓' }, deviceId: '90', retries: 0, roles: [], ai, wsRequest: ws }
  const im = new Proxy(own, { get: (t, key) => (key in t ? t[key as string] : deep(`im.${String(key)}`)) })
  const emit = (name: string, v: unknown) => [...(on[name] ?? [])].forEach((cb) => cb(v as never))
  return { im, own, ws, ai, emit }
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
const chats = await import('../chats')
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

let sendError: Error | undefined
beforeAll(async () => {
  h.ws.mockImplementation(async (t, d) => {
    if (t === 'sync.convs') return { items: CONVS }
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

  it('没被接受：马上标失败，写明原因', async () => {
    await openConversation(3120)
    sendError = new WsRequestError('ai_quota_exceeded', '今天的 AI 额度已用完，明天 0 点恢复。')
    await chats.ask('再问一个')
    await settle()
    expect(session.activeMessages.value.at(-1)?.local).toMatchObject({ status: 'failed', error: '今天的 AI 额度已用完，明天 0 点恢复。' })
  })

  it('重新生成：马上显示出来，没生成成的那次由它代替；说用不了时重新取状态', async () => {
    await openConversation(3120)
    h.emit('onPush', { t: 'ai.delta', d: { task_id: 'old', feature: 'chat', conv_id: 3120, state: 'error', chunk_no: 0, err: { code: 'internal', msg: '出错' } } })
    h.ai.regenerate.mockResolvedValueOnce({ task_id: 'new', state: 'queued', queue_pos: 2 })
    await chats.regenerate({ msgId: 'q', feature: 'chat' }, 'old')
    expect(h.ai.regenerate).toHaveBeenCalledWith({ msg_id: 'q', feature: 'chat' })
    expect(ai.aiTaskList.value).toMatchObject([{ id: 'new', state: 'queued', queuePos: 2, convId: 3120 }])
    h.ai.regenerate.mockRejectedValueOnce(new ApiError(503, 'ai_unavailable', 'AI 服务暂时不可用'))
    await chats.regenerate({ msgId: 'q', feature: 'chat' })
    expect([toasted(), h.ai.status.mock.calls.length, h.ai.models.mock.calls.length]).toEqual([['AI 服务暂时不可用'], 1, 1])
  })
})

describe('对话列表', () => {
  it('删除：从列表里移除，正开着的换成新对话', async () => {
    await openConversation(3121)
    h.ai.removeChat.mockResolvedValue(undefined)
    expect(await chats.removeChat(CONVS[2]!)).toBe(true)
    await settle()
    expect([session.aiConvs.value.some((c) => c.id === 3121), view.value, activeConvId.value]).toEqual([false, 'ai', 0])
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

describe('可用状态', () => {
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
  })
})
