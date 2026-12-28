/**
 * AI 联调：真实的 imserver、MySQL、Redis，模型是本机的假模型（fake-model.ts），公网总开关一直关着。
 * 验证的是“服务端 ↔ @im/core”这一段，不代表真实模型的效果。
 * 后台用管理后台自己的接口方法，只把它的 rest 换成甲（系统管理员）这个终端的。
 */
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { FrameAIDelta, FrameMsgPush, type AIDelta, type AIProvider, type AIStatusResponse, type Space, type SpaceEntry } from '@im/protocol'
import * as admin from '../../../apps/admin/src/api/ai'
import { aiCaption, aiEnded, AiTasks, uuid7, type AiTask, type RestClient, type StoredMessage } from '../src/index'
import { FakeModel, USAGE, type Turn } from './fake-model'
import { ACCOUNTS, failure, Terminal, until } from './harness'
import { addFile, groupSpace, ownSpace } from './library'

const http = vi.hoisted(() => ({ rest: undefined as unknown }))
vi.mock('../../../apps/admin/src/api/http', () => ({
  get rest() {
    return http.rest as RestClient
  },
}))

const MAIN = 'fake-main'
const SPARE = 'fake-spare'
const MAIN_NAME = '联调假模型一'
const SPARE_NAME = '联调假模型二'
const KEY = 'itest-not-a-real-key-7c21'

let model: FakeModel
let jia: Terminal
let yi: Terminal
/** 乙的桌面端，和浏览器同时在线。 */
let yiApp: Terminal
let bing: Terminal
const tasks = new Map<Terminal, AiTasks>()
const quotas: number[] = []

let main: AIProvider
/** 配置之前乙看到的状态。 */
let before: AIStatusResponse

/** 接法和应用相同（web/apps/client/src/im/ai.ts 的 startAi、resumeAi）。 */
function watch(t: Terminal): void {
  const list = new AiTasks(t.client.ai, () => t.client.state === 'online')
  tasks.set(t, list)
  t.client.onPush((frame) => {
    if (frame.t === FrameAIDelta) list.push(frame.d as AIDelta)
    if (frame.t !== FrameMsgPush) return
    const { kind, content } = frame.d as { kind?: string; content?: { event?: string; msg_id?: string } }
    if (kind === 'system' && content?.event === 'recall' && content.msg_id) list.dropAsked(content.msg_id)
  })
  t.client.onStateChange((state) => {
    if (state === 'online') list.resync()
  })
  t.askKb = async ({ msgId, convId, content }) => {
    const res = await t.client.ai.askKb({ question: (content as { text: string }).text, conv_id: convId, msg_id: msgId })
    const { seq, sender_id } = res.question!
    list.track(res, { feature: 'kb', convId, replyTo: { msg_id: msgId, seq, sender_id } })
    return res.question!
  }
}

beforeAll(async () => {
  model = await FakeModel.open()
  jia = await (await Terminal.browser()).ready('jia')
  yi = await (await Terminal.browser()).ready('yi')
  yiApp = await (await Terminal.desktop()).ready('yi')
  bing = await (await Terminal.browser()).ready('bing')
  for (const t of [jia, yi, yiApp, bing]) watch(t)
  tasks.get(yi)!.onQuota((pct) => quotas.push(pct))

  http.rest = jia.client.rest
  before = await yi.client.ai.status()
  const common = { kind: 'intranet', base_url: model.baseUrl, max_concurrency: 4, enabled: true }
  main = await admin.createProvider({ ...common, name: MAIN_NAME, models: [MAIN], api_key: KEY })
  const spare = await admin.createProvider({ ...common, name: SPARE_NAME, models: [SPARE] })
  for (const feature of ['chat', 'summary', 'writing']) {
    await admin.putRoute(feature, {
      primary: { provider_id: main.id, model: MAIN },
      fallback: { provider_id: spare.id, model: SPARE },
      allow_public: false,
    })
  }
})
afterAll(async () => {
  for (const t of [jia, yi, yiApp, bing]) await t?.close()
  await model?.close()
})

// ---- 界面上的几个动作 ----

/** 新建 AI 对话并打开（web/apps/client/src/ai/chats.ts 的 ask）。 */
async function newChat(t = yi): Promise<number> {
  const since = t.engine.settingsMark
  const conv = await t.client.ai.createChat()
  await t.engine.putConversation(conv, since)
  await t.engine.openConversation(conv.id)
  return conv.id
}
const ask = (conv: number, text: string): Promise<string> => yi.engine.sendMessage(conv, 'text', { text }, {})
const taskOf = (question: string, t = yi): AiTask | undefined => tasks.get(t)!.list().find((x) => x.replyTo?.msg_id === question)
/** 等界面上这个提问的回答正好显示成 text。 */
const shows = (question: string, text: string, t = yi): Promise<AiTask> =>
  until(`正在生成的回答显示“${text}”`, () => [taskOf(question, t)].find((x) => x?.text === text))
const answers = async (conv: number, question: string, t = yi): Promise<StoredMessage[]> =>
  (await t.messages(conv)).filter((m) => m.ai?.reply_to?.msg_id === question)
/** 等到这个提问有 count 条正式的回答，返回最后一条。 */
const answered = (conv: number, question: string, t = yi, count = 1): Promise<StoredMessage> =>
  until(`第 ${count} 条回答落成消息`, async () => (await answers(conv, question, t))[count - 1])
/** 问一句，马上答完。 */
async function quick(conv: number, text: string, reply: string): Promise<string> {
  const question = await ask(conv, text)
  const turn = await model.turn(MAIN)
  turn.say(reply)
  turn.finish()
  await answered(conv, question)
  return question
}

async function newGroup(name: string): Promise<number> {
  const { id } = await jia.client.convs.createGroup({ name, user_ids: [ACCOUNTS.yi.id, ACCOUNTS.bing.id] })
  for (const t of [yi, bing]) {
    await until('群出现在列表里', () => t.engine.getConversation(id))
    await t.engine.openConversation(id)
  }
  return id
}

describe('后台配置', () => {
  it('配置前用不了；登记内网平台、配好路由后可用；密钥不回显、随请求发出；公网一直没开', async () => {
    expect(before.available).toBe(false)
    expect(before.features.find((f) => f.feature === 'chat')).toMatchObject({ available: false, reason: 'not_configured' })

    const after = await yi.client.ai.status()
    for (const feature of ['chat', 'summary', 'writing']) {
      expect(after.features.find((f) => f.feature === feature)).toMatchObject({
        available: true,
        may_use_public: false,
        model: { name: MAIN, provider: MAIN_NAME, is_public: false },
      })
    }
    // 没有配置的那一项不受影响
    expect(after.features.find((f) => f.feature === 'kb')).toMatchObject({ available: false, reason: 'not_configured' })
    expect((await yi.client.ai.models('chat')).items[0]?.models).toMatchObject([{ model_id: `${main.id}:${MAIN}`, default: true }])

    const testing = admin.testProvider(main.id)
    const turn = await model.turn(MAIN)
    expect(turn.authorization).toBe(`Bearer ${KEY}`)
    turn.say('好')
    expect(await testing).toMatchObject({ ok: true, model: MAIN })
    const list = await admin.listProviders()
    expect(list.map((p) => [p.name, p.status, p.api_key_set])).toEqual([[MAIN_NAME, 'ok', true], [SPARE_NAME, 'ok', false]])
    expect(JSON.stringify(list)).not.toContain(KEY)

    // 公网地址不能登记成内网平台；总开关关着时公网提供方连测试都不发
    const outside = { name: '联调公网', models: ['m'], max_concurrency: 1, enabled: true }
    expect(await failure(admin.createProvider({ ...outside, kind: 'intranet', base_url: 'http://203.0.113.1/v1' }))).toMatchObject({
      code: 'invalid_request',
      details: { fields: { base_url: 'public_address' } },
    })
    const open = await admin.createProvider({ ...outside, kind: 'public', base_url: 'https://model.invalid/v1' })
    expect(open.status).toBe('public_off')
    expect(await failure(admin.testProvider(open.id))).toMatchObject({ status: 409, code: 'ai_public_disabled' })
    await admin.deleteProvider(open.id)
    expect((await admin.getSettings()).public.enabled).toBe(false)
  })

  it('不是系统管理员的不能看、不能改', async () => {
    http.rest = yi.client.rest
    try {
      expect(await failure(admin.listProviders())).toMatchObject({ status: 403, code: 'forbidden' })
      expect(await failure(admin.deleteProvider(main.id))).toMatchObject({ status: 403, code: 'forbidden' })
    } finally {
      http.rest = jia.client.rest
    }
  })
})

describe('对话助手', () => {
  it('提问后逐段收到，两个终端一样；答完落成消息；接着问带上前面的问答', async () => {
    const conv = await newChat()
    const question = await ask(conv, '周三的会几点开？')
    const turn = await model.turn(MAIN)
    expect(turn.prompt).toBe('周三的会几点开？')
    turn.say('下午')
    for (const t of [yi, yiApp]) expect((await shows(question, '下午', t)).state).toBe('streaming')
    turn.say('两点，')
    for (const t of [yi, yiApp]) await shows(question, '下午两点，', t)
    expect(await answers(conv, question)).toEqual([]) // 没答完不落成消息
    turn.say('在三楼。')
    turn.finish()

    for (const t of [yi, yiApp]) {
      const answer = await answered(conv, question, t)
      expect(answer).toMatchObject({ sender_kind: 'app', kind: 'markdown', content: { text: '下午两点，在三楼。' } })
      expect(answer.ai).toMatchObject({ feature: 'chat', finish: 'done', model: { name: MAIN, provider: MAIN_NAME, is_public: false } })
      expect(aiCaption(answer.ai!)).toBe(`由 AI 生成，仅供参考 · 内网平台 · ${MAIN}`)
      expect(taskOf(question, t)).toMatchObject({ state: 'done', msgId: answer.id }) // 界面按这个 ID 把生成中的换成正式消息
    }

    const more = await ask(conv, '谁主持？')
    const next = await model.turn(MAIN)
    expect(next.messages.slice(1)).toEqual([
      { role: 'user', content: '周三的会几点开？' },
      { role: 'assistant', content: '下午两点，在三楼。' },
      { role: 'user', content: '谁主持？' },
    ])
    next.say('不知道。')
    next.finish()
    await answered(conv, more)
  })

  it('停止：模型那边断开，已经生成的留成消息并标明已停止', async () => {
    const conv = await newChat()
    const question = await ask(conv, '写一份很长的说明')
    const turn = await model.turn(MAIN)
    turn.say('第一点')
    const { id } = await shows(question, '第一点')
    await tasks.get(yi)!.stop(id)
    expect(taskOf(question)?.state).toBe('stopped')
    await until('服务端断开模型', () => turn.aborted)
    const answer = await answered(conv, question)
    expect(answer).toMatchObject({ content: { text: '第一点' }, ai: { finish: 'stopped' } })
    expect(aiCaption(answer.ai!)).toMatch(/^已停止生成 · /)
  })

  it('重新生成：新回答追加在后面，原来的留着，发给模型的提问里没有原来的回答', async () => {
    const conv = await newChat()
    const question = await quick(conv, '起个标题', '旧标题')
    const old = await answered(conv, question)
    const started = await yi.client.ai.regenerate({ msg_id: question, feature: 'chat' })
    tasks.get(yi)!.track(started, { feature: 'chat', convId: conv, replyTo: old.ai!.reply_to })
    const turn = await model.turn(MAIN)
    expect(turn.messages.slice(1)).toEqual([{ role: 'user', content: '起个标题' }])
    turn.say('新标题')
    await until('显示新的回答', () => tasks.get(yi)!.get(started.task_id)?.text === '新标题')
    turn.finish()
    await answered(conv, question, yi, 2)
    expect((await answers(conv, question)).map((m) => m.content)).toEqual([{ text: '旧标题' }, { text: '新标题' }])
  })

  it('撤回提问：停下、收掉生成到一半的，不落成消息，任务里也查不到文字', async () => {
    const conv = await newChat()
    const question = await ask(conv, '这句问错了')
    const turn = await model.turn(MAIN)
    turn.say('半句回答')
    const { id } = await shows(question, '半句回答')
    await shows(question, '半句回答', yiApp)
    await yi.engine.recallMessage(conv, question)
    await until('服务端断开模型', () => turn.aborted)
    for (const t of [yi, yiApp]) await until('收掉生成到一半的', () => !taskOf(question, t))
    const left = await until('任务结束', async () => [await yi.client.ai.task(id)].find((x) => x.state === 'stopped'))
    expect(JSON.stringify(left)).not.toContain('半句')

    await quick(conv, '换个问题', '好的') // 后面的回答都到了，撤回的那个仍然没有
    for (const t of [yi, yiApp]) {
      await until('两端都有后面的回答', async () => (await t.messages(conv)).some((m) => (m.content as { text?: string })?.text === '好的'))
      expect(await answers(conv, question, t)).toEqual([])
    }
  })

  it('首选报错：自动换备选，写明实际用的模型', async () => {
    const conv = await newChat()
    const question = await ask(conv, '首选坏了怎么办？')
    ;(await model.turn(MAIN)).fail(500)
    const turn = await model.turn(SPARE)
    expect(turn.prompt).toBe('首选坏了怎么办？')
    expect(turn.authorization).toBeUndefined() // 首选的密钥不会发给备选
    turn.say('由备选回答')
    expect((await shows(question, '由备选回答')).model).toMatchObject({ name: SPARE, fallback: true })
    turn.finish()
    const answer = await answered(conv, question)
    expect(answer.ai?.model).toMatchObject({ name: SPARE, provider: SPARE_NAME, fallback: true })
    expect(aiCaption(answer.ai!)).toBe(`由 AI 生成，仅供参考 · 内网平台 · ${SPARE}（备选）`)
  })
})

describe('断线重连', () => {
  async function cut(): Promise<void> {
    yi.link.cut()
    await until('发现断线', () => yi.client.state !== 'online')
  }
  async function restore(): Promise<void> {
    yi.link.restore()
    await until('重新连上', () => yi.client.state === 'online', 20_000)
  }

  it('断线时还在生成：重连后补上漏掉的，接着逐段收到', async () => {
    const conv = await newChat()
    const question = await ask(conv, '断线试一下')
    const turn = await model.turn(MAIN)
    turn.say('断线前，')
    await shows(question, '断线前，')
    await cut()
    turn.say('断线中，')
    await shows(question, '断线前，断线中，', yiApp) // 另一个终端收到了，说明这一段已经推过
    expect(taskOf(question)?.text).toBe('断线前，')
    await restore()
    await shows(question, '断线前，断线中，')
    turn.say('重连后。')
    await shows(question, '断线前，断线中，重连后。')
    turn.finish()
    expect((await answered(conv, question)).content).toEqual({ text: '断线前，断线中，重连后。' })
  })

  it('断线期间答完了：重连后收到完整的回答，只有一条', async () => {
    const conv = await newChat()
    const question = await ask(conv, '断线时答完')
    const turn = await model.turn(MAIN)
    turn.say('开头，')
    await shows(question, '开头，')
    await cut()
    turn.say('结尾。')
    turn.finish()
    await answered(conv, question, yiApp)
    await restore()
    expect((await answered(conv, question)).content).toEqual({ text: '开头，结尾。' })
    await until('不再显示正在生成', () => aiEnded(taskOf(question)!))
    expect(await answers(conv, question)).toHaveLength(1)
  })
})

describe('每日额度', () => {
  it('没用完时照答，用完后提问被拒绝并写明原因，不影响别人；调高后恢复', async () => {
    const conv = await newChat()
    const { daily_token_limit, on_overload, context_rounds, proxy_url } = await admin.getSettings()
    const rest = { on_overload, context_rounds, proxy_url }
    const { used } = (await yi.client.ai.status()).quota
    expect(used).toBeGreaterThan(0) // 前面几个用例的用量已经算上
    await admin.putSettings({ ...rest, daily_token_limit: used + 1 })
    try {
      await quick(conv, '还剩一点额度', '最后一次')
      const status = await yi.client.ai.status()
      expect(status.quota).toMatchObject({ used: used + USAGE.prompt_tokens + USAGE.completion_tokens, used_pct: 100 })
      expect(status.features.find((f) => f.feature === 'chat')).toMatchObject({ available: false, reason: 'quota_exceeded' })
      expect(quotas.at(-1)).toBe(100) // 结束帧也带来了

      const refused = await ask(conv, '用完了还问')
      const { local } = await until('提问没发出去', async () => (await yi.messages(conv)).find((m) => m.id === refused && m.local?.status === 'failed'))
      expect(local?.error).toBe('今天的 AI 额度已用完，明天 0 点恢复。')
      expect((await yi.client.convs.history(conv, { msg_ids: [refused] })).items).toEqual([]) // 没有写进对话
      expect(await failure(yi.client.ai.writing({ scene: 'chat', action: 'polish', text: '也用不了' }))).toMatchObject({ status: 429, code: 'ai_quota_exceeded' })
      expect(model.waiting).toEqual([]) // 被拒绝的没有去问模型
      expect((await bing.client.ai.status()).features.find((f) => f.feature === 'chat')?.available).toBe(true)
    } finally {
      await admin.putSettings({ ...rest, daily_token_limit })
    }
    await quick(conv, '调高以后', '又能用了')
  })
})

describe('总结、写作和群里提问', () => {
  /** 等一个只给本机的任务结束。 */
  const result = (t: Terminal, id: string): Promise<AiTask> => until('任务有结果', () => [tasks.get(t)!.get(id)].find((x) => x?.result))

  it('总结未读：只带别人发的，结果只给发起的人，不写进会话；读完后没有可总结的', async () => {
    const conv = await newGroup('联调总结群')
    await bing.received(conv, await yi.sendText(conv, '周五前交报表'))
    await yi.received(conv, await bing.sendText(conv, '丙自己发的'))
    const last = await bing.received(conv, await yi.sendText(conv, '交给测试甲'))

    const { task_id } = await bing.client.ai.summary({ conv_id: conv, range: 'unread' })
    const turn = await model.turn(MAIN)
    for (const text of ['周五前交报表', '交给测试甲', ACCOUNTS.yi.name]) expect(turn.prompt).toContain(text)
    expect(turn.prompt).not.toContain('丙自己发的')
    turn.say('周五前把报表交给测试甲')
    turn.finish()
    const done = await result(bing, task_id)
    expect(done.result).toMatchObject({
      text: '周五前把报表交给测试甲',
      ai: { feature: 'summary', finish: 'done', summary: { range: 'unread', conv_id: conv, msg_count: 2 } },
    })

    await bing.received(conv, await yi.sendText(conv, '后面的消息'))
    expect((await bing.messages(conv)).filter((m) => m.ai)).toEqual([])
    expect(tasks.get(yi)!.get(task_id)).toBeUndefined()

    bing.engine.markRead(conv, last.seq! + 1)
    await bing.engine.flushMarks()
    expect(await failure(bing.client.ai.summary({ conv_id: conv, range: 'unread' }))).toMatchObject({ status: 400, code: 'ai_no_content' })
  })

  it('润色：把原文发给模型，结果只给发起的终端', async () => {
    const { task_id } = await yi.client.ai.writing({ scene: 'chat', action: 'polish', text: '明天开会别忘了带材料哈' })
    const turn = await model.turn(MAIN)
    expect(turn.prompt).toContain('明天开会别忘了带材料哈')
    turn.say('请记得明天开会时携带材料。')
    turn.finish()
    expect((await result(yi, task_id)).result).toMatchObject({ text: '请记得明天开会时携带材料。', ai: { feature: 'writing', finish: 'done' } })
    expect(tasks.get(yiApp)!.get(task_id)).toBeUndefined()
  })

  it('群里 @AI 助手：带上最近的群消息，全群看到生成过程和回答；没有 @ 的不回答', async () => {
    const conv = await newGroup('联调提问群')
    await yi.received(conv, await bing.sendText(conv, '服务器周六停机'))
    const { app_id } = await yi.client.ai.status()
    const question = await yi.engine.sendMessage(conv, 'text', { text: '@AI 助手 哪天停机？', mention_apps: [app_id] })
    const turn = await model.turn(MAIN)
    expect(turn.prompt).toContain('服务器周六停机')
    expect(turn.prompt).toContain('哪天停机？')
    turn.say('周六')
    for (const t of [yi, bing]) await shows(question, '周六', t)
    turn.say('停机。')
    turn.finish()
    for (const t of [yi, bing]) {
      const answer = await answered(conv, question, t)
      expect(answer).toMatchObject({ sender_kind: 'app', content: { text: '周六停机。' }, ai: { context_msg_count: 1, reply_to: { sender_id: ACCOUNTS.yi.id } } })
      expect(aiCaption(answer.ai!)).toMatch(/^参考了本群最近 1 条消息 · /)
    }
    expect(model.waiting).toEqual([]) // 只有 @ 的那一条去问了模型
  })
})

describe('知识库问答', () => {
  /** 乙的群空间里的，甲也看得到；乙、丙各自个人空间里的。三份都和问题有关。 */
  const FILES = { shared: '联调住宿标准.txt', yi: '乙的报销备忘.txt', bing: '丙的报销笔记.txt' }
  const QUESTION = '出差住宿费每晚多少钱？'
  let shared: SpaceEntry
  let private_: SpaceEntry
  let space: Space

  beforeAll(async () => {
    await admin.putRoute('kb', { primary: { provider_id: main.id, model: MAIN }, allow_public: false })
    space = (await groupSpace(yi, '联调问答群', [ACCOUNTS.jia.id])).space
    shared = await addFile(yi, space.id, FILES.shared, '出差住宿费每晚不超过三百八十元，超出的部分自己承担。')
    private_ = await addFile(yi, (await ownSpace(yi)).id, FILES.yi, '我上次出差住宿费每晚花了四百二十元，还没报销。')
    const other = await addFile(bing, (await ownSpace(bing)).id, FILES.bing, '出差住宿费每晚多少钱要去问行政。')
    for (const [t, e] of [[yi, shared], [yi, private_], [bing, other]] as const) {
      await until(`${e.name} 进入知识库`, async () => (await t.client.spaces.entry(e.space_id, e.id)).kb_status === 'done', 20_000)
    }
    // 写进索引以后最多再过 1 秒才查得到；这里直接刷新，不靠等时间
    const refreshed = await fetch(`${process.env.IM_ITEST_ES_URL}/im-kb/_refresh`, { method: 'POST' })
    expect(refreshed.status).toBe(200)
  })

  /** 在新的 AI 对话里问文件库，返回发给模型的材料里有哪几份文件，和回答落成的消息。回答引用材料里的全部片段。 */
  async function askLibrary(t: Terminal): Promise<{ turn: Turn; files: string[]; answer: StoredMessage }> {
    const conv = await newChat(t)
    const question = await t.engine.sendMessage(conv, 'text', { text: QUESTION }, { kb: {} })
    const turn = await model.turn(MAIN)
    const files = [...turn.prompt.matchAll(/^\[(\d+)\] (.+)$/gm)].map((m) => m[2]!)
    turn.say(`见材料。${files.map((_, i) => `[${i + 1}]`).join('')}`)
    turn.finish()
    return { turn, files, answer: await answered(conv, question, t) }
  }

  it('回答带出处：材料来自本人能打开的全部空间，出处的文件、空间和摘录对得上', async () => {
    const { turn, files, answer } = await askLibrary(yi)
    expect([...files].sort()).toEqual([FILES.shared, FILES.yi].sort())
    expect(turn.prompt).toContain('不超过三百八十元')
    expect(turn.prompt).toContain(QUESTION)
    expect(answer).toMatchObject({ sender_kind: 'app', content: { text: '见材料。[1][2]' }, ai: { feature: 'kb', finish: 'done' } })
    expect(answer.ai!.kb!.no_answer ?? false).toBe(false)
    expect(answer.ai!.sources!.map((s) => s.file_name)).toEqual(files)
    const source = answer.ai!.sources!.find((s) => s.file_id === shared.file!.id)
    expect(source).toMatchObject({ file_name: FILES.shared, space_id: space.id, space_name: space.name })
    expect(source!.snippet).toContain('三百八十元')
  })

  it('没有权限的人问同样的问题：发给模型的材料和出处里都没有那份文件；个人空间的连系统管理员也问不到', async () => {
    const ofBing = await askLibrary(bing)
    expect(ofBing.files).toEqual([FILES.bing])
    const ofJia = await askLibrary(jia)
    expect(ofJia.files).toEqual([FILES.shared])
    for (const [{ turn, answer }, hidden] of [
      [ofBing, [FILES.shared, '三百八十', FILES.yi, '四百二十']],
      [ofJia, [FILES.yi, '四百二十', FILES.bing, '去问行政']],
    ] as const) {
      const all = JSON.stringify([turn.messages, answer])
      for (const word of hidden) expect(all).not.toContain(word)
    }

    // 指名问那个空间、那个文件也不行，不会去问模型
    for (const req of [{ file_id: shared.file!.id }, { file_id: private_.file!.id }]) {
      expect(await failure(bing.client.ai.askKb({ question: QUESTION, ...req }))).toMatchObject({ status: 404, code: 'not_found' })
    }
    const conv = await newChat(bing)
    const named = { question: QUESTION, conv_id: conv, msg_id: uuid7(), space_ids: [space.id] }
    expect(await failure(bing.client.ai.askKb(named))).toMatchObject({ status: 404, code: 'not_found' })
    expect(model.waiting).toEqual([])
  })

  it('删除文件后再问：发给模型的材料、回答和出处里都没有它；没有别的材料时说没有找到，不去问模型', async () => {
    expect((await askLibrary(yi)).files).toContain(FILES.shared) // 删除前还引用着
    await yi.client.spaces.remove(space.id, shared.id)

    const { turn, files, answer } = await askLibrary(yi)
    expect(files).toEqual([FILES.yi])
    expect(answer.ai!.sources!.map((s) => s.file_name)).toEqual([FILES.yi])
    const all = JSON.stringify([turn.messages, answer])
    for (const word of [FILES.shared, '三百八十']) expect(all).not.toContain(word)

    // 甲能打开的只有这一份
    const conv = await newChat(jia)
    const question = await jia.engine.sendMessage(conv, 'text', { text: QUESTION }, { kb: {} })
    const none = await answered(conv, question, jia)
    expect(none).toMatchObject({ content: { text: '文件库里没有找到相关内容' }, ai: { feature: 'kb', kb: { no_answer: true } } })
    expect(none.ai!.sources ?? []).toEqual([])
    expect(await failure(yi.client.ai.askKb({ question: QUESTION, file_id: shared.file!.id }))).toMatchObject({ status: 404, code: 'not_found' })
    expect(model.waiting).toEqual([])
  })
})
