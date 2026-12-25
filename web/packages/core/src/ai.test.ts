import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { AIDelta, AITask } from '@im/protocol'
import { AiTasks, aiCaption, aiModelSource } from './ai'
import { ApiError } from './rest'

const model = { name: 'qwen2.5-72b-instruct', provider: '单位大模型平台', is_public: false }
const ask = { msg_id: 'q1', seq: 1, sender_id: 9 }
const frame = (d: Partial<AIDelta>): AIDelta => ({ task_id: 't1', feature: 'chat', conv_id: 3120, state: 'streaming', chunk_no: 0, ...d })
const taskOf = (d: Partial<AITask>): AITask => ({ task_id: 't1', feature: 'chat', conv_id: 3120, reply_to: ask, msg_id: 'a1', state: 'streaming', chunk_no: 0, text: '', model, created_at: '', ...d })
const flush = async () => {
  for (let i = 0; i < 5; i++) await Promise.resolve()
}

describe('AI 任务', () => {
  const api = { task: vi.fn<(id: string) => Promise<AITask>>(), stop: vi.fn<(id: string) => Promise<AITask>>() }
  let tasks: AiTasks
  beforeEach(() => {
    vi.resetAllMocks()
    tasks = new AiTasks(api)
  })
  const start = () => tasks.push(frame({ reply_to: ask, msg_id: 'a1', model }))

  it('排队、开始、逐段拼接、结束；额度随结束帧更新', () => {
    const quota: number[] = []
    tasks.onQuota((n) => quota.push(n))
    tasks.push(frame({ state: 'queued', queue_pos: 2, reply_to: ask }))
    expect(tasks.get('t1')).toMatchObject({ state: 'queued', queuePos: 2, replyTo: ask })
    start()
    tasks.push(frame({ chunk_no: 1, text: '你' }))
    tasks.push(frame({ chunk_no: 1, text: '你' })) // 重复的不算
    tasks.push(frame({ chunk_no: 2, text: '好' }))
    expect(tasks.get('t1')).toMatchObject({ state: 'streaming', queuePos: undefined, text: '你好', msgId: 'a1', model })
    tasks.push(frame({ state: 'done', chunk_no: 2, quota_used_pct: 12 }))
    expect([tasks.get('t1')!.state, quota]).toEqual(['done', [12]])
    expect(api.task).not.toHaveBeenCalled()
  })

  it('丢了一段：取全部文字补齐，取的同时到的接在后面', async () => {
    start()
    let answer!: (t: AITask) => void
    api.task.mockReturnValue(new Promise((r) => (answer = r)))
    tasks.push(frame({ chunk_no: 1, text: 'A' }))
    tasks.push(frame({ chunk_no: 3, text: 'C' }))
    tasks.push(frame({ chunk_no: 4, text: 'D' }))
    expect(tasks.get('t1')!.text).toBe('A') // 不能把缺着的跳过去
    answer(taskOf({ chunk_no: 3, text: 'ABC' }))
    await flush()
    expect(tasks.get('t1')!.text).toBe('ABCD')
    expect(api.task).toHaveBeenCalledTimes(1)
  })

  it('生成到一半才上线的终端：取一次全部文字，提问和模型也补上；没有模型的不会每段都取', async () => {
    api.task.mockResolvedValue(taskOf({ chunk_no: 5, text: '前五段', model: undefined }))
    tasks.push(frame({ chunk_no: 5, text: '五' }))
    await flush()
    tasks.push(frame({ chunk_no: 6, text: '六' }))
    await flush()
    expect(tasks.get('t1')).toMatchObject({ text: '前五段六', replyTo: ask, msgId: 'a1' })
    expect(api.task).toHaveBeenCalledTimes(1)
  })

  it('重连：没结束的重新取；查不到的说明中断，没取到的过一会再取', async () => {
    vi.useFakeTimers()
    try {
      start()
      tasks.push(frame({ chunk_no: 1, text: 'A' }))
      api.task.mockRejectedValueOnce(new TypeError('断网')).mockResolvedValueOnce(taskOf({ chunk_no: 3, text: 'ABC' })).mockRejectedValueOnce(new ApiError(404, 'not_found', '任务不存在'))
      tasks.resync()
      await vi.advanceTimersByTimeAsync(3000)
      expect(tasks.get('t1')).toMatchObject({ state: 'streaming', text: 'ABC' })
      tasks.resync()
      await vi.advanceTimersByTimeAsync(0)
      expect(tasks.get('t1')).toMatchObject({ state: 'error', err: { msg: '生成中断，请重试' }, text: 'ABC' })
      tasks.resync()
      expect(api.task).toHaveBeenCalledTimes(3) // 结束了的不再取
    } finally {
      vi.useRealTimers()
    }
  })

  it('没取到时逐次加长再取，按接口说的时间等，新来的片段不引起请求；连不上服务器时不取，重连后马上取', async () => {
    vi.useFakeTimers()
    try {
      let online = true
      tasks = new AiTasks(api, () => online)
      const at: number[] = []
      const from = Date.now()
      const wait = (ms: number) => vi.advanceTimersByTimeAsync(ms)
      api.task.mockImplementation(async () => {
        at.push((Date.now() - from) / 1000)
        throw at.length === 3 ? new ApiError(429, 'rate_limited', '太频繁', { retry_after: 20 }) : new ApiError(500, 'internal', '出错')
      })
      tasks.push(frame({ chunk_no: 5, text: '五' }))
      for (let no = 6; no < 306; no++) {
        await wait(200)
        tasks.push(frame({ chunk_no: no, text: '字' }))
      }
      expect(at).toEqual([0, 3, 9, 29, 59])
      online = false
      await wait(600_000)
      expect(at).toHaveLength(5)
      online = true
      tasks.resync()
      expect(at).toHaveLength(6)
      await wait(3000)
      expect(at).toHaveLength(7) // 重新从 3 秒开始
    } finally {
      tasks.clear()
      vi.useRealTimers()
    }
  })

  it('半分钟没有新的片段：去问一次，已经停了的就停下，还在生成的接着等', async () => {
    vi.useFakeTimers()
    try {
      start()
      api.task.mockResolvedValueOnce(taskOf({})).mockResolvedValueOnce(taskOf({ state: 'error', err: { code: 'ai_unavailable', msg: '出错' } as AITask['err'] }))
      await vi.advanceTimersByTimeAsync(29_000)
      expect(api.task).not.toHaveBeenCalled()
      await vi.advanceTimersByTimeAsync(31_000)
      expect(tasks.get('t1')!.state).toBe('error')
      await vi.advanceTimersByTimeAsync(120_000)
      expect(api.task).toHaveBeenCalledTimes(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('接口回来得晚，不能把已经收到的退回去', async () => {
    start()
    let answer!: (t: AITask) => void
    api.task.mockReturnValue(new Promise((r) => (answer = r)))
    tasks.resync()
    tasks.push(frame({ chunk_no: 1, text: 'A' }))
    tasks.push(frame({ chunk_no: 2, text: 'B' }))
    tasks.push(frame({ state: 'done', chunk_no: 2 }))
    answer(taskOf({ chunk_no: 1, text: 'A' }))
    await flush()
    expect(tasks.get('t1')).toMatchObject({ state: 'done', text: 'AB' })
  })

  it('停止：按返回的状态显示；没停成时抛错，原样留着', async () => {
    start()
    tasks.push(frame({ chunk_no: 1, text: 'A' }))
    api.stop.mockRejectedValueOnce(new TypeError('断网')).mockResolvedValueOnce(taskOf({ state: 'stopped', chunk_no: 2, text: 'AB' }))
    await expect(tasks.stop('t1')).rejects.toThrow('断网')
    expect(tasks.get('t1')!.state).toBe('streaming')
    await tasks.stop('t1')
    expect(tasks.get('t1')).toMatchObject({ state: 'stopped', text: 'AB' })
  })

  it('不写入会话的任务：结果在结束帧里；断线错过了的从接口取', async () => {
    const meta = { task_id: 't1', feature: 'summary', model, finish: 'done' }
    tasks.track({ task_id: 't1', state: 'streaming' }, { feature: 'summary', convId: 1024 })
    tasks.push(frame({ feature: 'summary', state: 'done', chunk_no: 9, result: { text: '全文', ai: meta } }))
    expect(tasks.get('t1')).toMatchObject({ state: 'done', text: '全文', result: { ai: meta } })
    tasks.track({ task_id: 't2', state: 'streaming' }, { feature: 'summary', convId: 1024 })
    api.task.mockResolvedValue(taskOf({ task_id: 't2', msg_id: undefined, state: 'done', chunk_no: 9, text: '另一份', ai: { ...meta, task_id: 't2' } }))
    tasks.resync()
    await flush()
    expect(tasks.get('t2')).toMatchObject({ state: 'done', text: '另一份', result: { text: '另一份' } })
  })

  it('开始帧比接口响应先到：指定的空间补上，没生成成时重新生成要用', () => {
    tasks.push(frame({ feature: 'kb', reply_to: ask, msg_id: 'a1', model }))
    tasks.track({ task_id: 't1', state: 'streaming' } as never, { feature: 'kb', convId: 3120, spaceIds: [3], replyTo: { ...ask, seq: 0 } })
    tasks.push(frame({ state: 'error', err: { code: 'ai_unavailable', msg: '' } as AIDelta['err'] }))
    expect(tasks.list()).toMatchObject([{ state: 'error', spaceIds: [3], replyTo: ask }])
  })

  it('不知道指定了哪些空间的取一次任务，取过就不再取；查不到、服务端也不知道的没有，没取到的抛错', async () => {
    const lost = (id: string) => tasks.push(frame({ task_id: id, feature: 'kb', reply_to: ask, state: 'error', err: { code: 'ai_unavailable', msg: '出错' } as AIDelta['err'] }))
    const back = (d: Partial<AITask>) => api.task.mockResolvedValueOnce(taskOf({ feature: 'kb', msg_id: undefined, state: 'error', ...d }))
    lost('t1')
    back({ space_ids: [3, 15] })
    expect([await tasks.spacesOf('t1'), await tasks.spacesOf('t1'), api.task.mock.calls.length]).toEqual([[3, 15], [3, 15], 1])
    expect(tasks.get('t1')).toMatchObject({ state: 'error', err: { msg: '出错' }, spaceIds: [3, 15] })
    lost('t2')
    back({ task_id: 't2', space_ids: [] })
    expect(await tasks.spacesOf('t2')).toEqual([]) // 没有指定
    lost('t3')
    back({ task_id: 't3' })
    expect(await tasks.spacesOf('t3')).toBeUndefined()
    api.task.mockRejectedValueOnce(new ApiError(404, 'not_found', '任务不存在'))
    expect(await tasks.spacesOf('t3')).toBeUndefined()
    api.task.mockRejectedValueOnce(new Error('断网'))
    await expect(tasks.spacesOf('t3')).rejects.toThrow('断网')
    expect(await tasks.spacesOf('没有这个任务')).toBeUndefined()
  })

  it('刷新后取全部文字时，指定的空间也补上', async () => {
    api.task.mockResolvedValue(taskOf({ feature: 'kb', chunk_no: 5, text: '前五段', space_ids: [3] }))
    tasks.push(frame({ feature: 'kb', chunk_no: 5, text: '五' }))
    await flush()
    expect(tasks.get('t1')!.spaceIds).toEqual([3])
  })

  it('重发的提问返回原来的任务：已经结束的不登记，等正式消息；出错的取一次写明原因；没有编号的不管', async () => {
    const from = { feature: 'kb', convId: 3120, replyTo: ask }
    for (const [task_id, state] of [['t1', 'done'], ['t1', 'stopped'], ['', 'done'], ['', 'queued'], ['', 'error']] as const) tasks.track({ task_id, state }, from)
    expect(tasks.list()).toEqual([])
    tasks.track({ task_id: 't2', state: 'queued', queue_pos: 1 }, from)
    expect(tasks.get('t2')!.spaceIds).toEqual([]) // 没指定就是全部，和不知道分开
    api.task.mockResolvedValue(taskOf({ task_id: 't1', feature: 'kb', msg_id: undefined, state: 'error', err: { code: 'ai_unavailable', msg: '出错' } as AITask['err'] }))
    tasks.track({ task_id: 't1', state: 'error' }, from)
    await flush()
    expect(tasks.get('t1')).toMatchObject({ state: 'error', err: { msg: '出错' } })
  })

  it('提问撤回了：生成到一半的收掉，后面的片段、结束帧、晚到的接口响应都不再放回来；别的提问不受影响', () => {
    start()
    tasks.push(frame({ chunk_no: 1, text: '不该留的' }))
    tasks.push(frame({ task_id: 't2', state: 'queued', queue_pos: 1, reply_to: { ...ask, msg_id: 'q2' } }))
    tasks.dropAsked('q1')
    tasks.push(frame({ chunk_no: 2, text: '还有' }))
    tasks.push(frame({ state: 'error', reply_to: ask }))
    tasks.track({ task_id: 't1', state: 'streaming' }, { feature: 'chat', replyTo: ask })
    expect(tasks.list().map((t) => t.id)).toEqual(['t2'])
    expect(api.task).not.toHaveBeenCalled()
    tasks.clear() // 换了账号，从头记
    start()
    expect(tasks.list().map((t) => t.id)).toEqual(['t1'])
  })

  it('没见过的任务：结束了的不管，出错的要显示；换账号后不再写进来', async () => {
    tasks.push(frame({ state: 'done', chunk_no: 3 }))
    expect(tasks.list()).toEqual([])
    tasks.push(frame({ state: 'error', reply_to: ask, err: { code: 'ai_unavailable', msg: 'AI 服务暂时不可用' } as AIDelta['err'] }))
    expect(tasks.list()).toMatchObject([{ state: 'error', err: { code: 'ai_unavailable', msg: 'AI 服务暂时不可用' }, replyTo: ask }])
    let answer!: (t: AITask) => void
    api.task.mockReturnValue(new Promise((r) => (answer = r)))
    tasks.push(frame({ task_id: 't2', chunk_no: 4, text: '四' }))
    tasks.clear()
    answer(taskOf({ task_id: 't2', chunk_no: 4, text: '一二三四' }))
    await flush()
    expect(tasks.list()).toEqual([])
  })
})

describe('AI 回答的说明', () => {
  it('模型来源：内网、公网、备选、因敏感词改用内网', () => {
    expect(aiModelSource(model)).toBe('内网平台 · qwen2.5-72b-instruct')
    expect(aiModelSource({ name: 'deepseek-chat', provider: 'DeepSeek', is_public: true, fallback: true })).toBe('公网 · deepseek-chat（备选）')
    expect(aiModelSource({ ...model, fallback: true, sensitive_rerouted: true })).toBe('内网平台 · qwen2.5-72b-instruct（备选）（内容含敏感信息，已改用内网模型）')
  })

  it('底部的一行', () => {
    expect(aiCaption({ finish: 'done', context_msg_count: 20, model })).toBe('参考了本群最近 20 条消息 · 由 AI 生成，仅供参考 · 内网平台 · qwen2.5-72b-instruct')
    expect(aiCaption({ finish: 'stopped', model })).toBe('已停止生成 · 由 AI 生成，仅供参考 · 内网平台 · qwen2.5-72b-instruct')
    expect(aiCaption({ finish: 'error' })).toBe('生成中断 · 由 AI 生成，仅供参考')
    // 转发到别处的，“本群”就不对了
    expect(aiCaption({ finish: 'done', context_msg_count: 20, forwarded: true, model })).toBe('由 AI 生成，仅供参考 · 内网平台 · qwen2.5-72b-instruct')
    const kb = { finish: 'done', model }
    const base = '由 AI 生成，仅供参考 · 内网平台 · qwen2.5-72b-instruct'
    expect(aiCaption({ ...kb, kb: { space_count: 4 } })).toBe(`${base} · 检索范围：你有权限的 4 个空间`)
    expect(aiCaption({ ...kb, kb: { space_count: 1, space_ids: [3] } })).toBe(`${base} · 检索范围：指定的 1 个空间`)
    expect(aiCaption({ ...kb, kb: { space_count: 4 }, forwarded: true })).toBe(base)
    expect(aiCaption({ ...kb, kb: { space_count: 1, file_id: 5601 } })).toBe(base)
    // 没找到依据时没有调用模型
    expect(aiCaption({ finish: 'done', kb: { space_count: 4, no_answer: true }, model: { name: '', provider: '', is_public: false } })).toBe('由 AI 生成，仅供参考 · 检索范围：你有权限的 4 个空间')
  })
})
