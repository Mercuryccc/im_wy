// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, type ComputedRef, type Ref } from 'vue'
import { ApiError, type AiTasks } from '@im/core'

const h = vi.hoisted(() => ({ askKb: vi.fn(), stop: vi.fn(), refresh: vi.fn(), offline: false }))
vi.mock('../../client', () => ({ im: { ai: { askKb: h.askKb } } }))
vi.mock('../../chat/rows', () => ({ queueText: (n?: number) => `排队中 ${n}` }))
vi.mock('../../im/ai', async () => {
  const { ref } = await import('vue')
  const { AiTasks } = await import('@im/core')
  const status = ref()
  return { aiStatus: status, aiProblem: () => undefined, aiTasks: new AiTasks({ task: vi.fn(), stop: h.stop }) }
})
vi.mock('../../im/direct', () => ({ blockedOffline: () => h.offline }))
vi.mock('../../im/session', () => ({ engine: { epoch: 1 } }))
vi.mock('../../preview/state', async () => ({ target: (await import('vue')).ref(), state: (await import('vue')).ref({ at: 'loading' }) }))
vi.mock('../../shell/tier', async () => ({ tier: (await import('vue')).ref('base') }))
vi.mock('../chats', () => ({ refreshAfterRefusal: h.refresh, stopTask: h.stop }))

const { aiStatus, aiTasks } = (await import('../../im/ai')) as unknown as { aiStatus: Ref<unknown>; aiTasks: AiTasks }
const { target, state } = (await import('../../preview/state')) as unknown as Record<'target' | 'state', Ref<unknown>>
const { tier } = (await import('../../shell/tier')) as unknown as { tier: Ref<string> }
const { useFileAsk, askOpen, askable } = (await import('../file-ask')) as typeof import('../file-ask') & { askable: ComputedRef<boolean> }

const settle = () => new Promise((r) => setTimeout(r))
const model = { name: 'qwen', provider: '', is_public: false }
const sources = [{ no: 1, file_id: 5601, file_name: 'a.pdf', space_id: 1, space_name: '本单位空间', page: 3, snippet: '……' }]
const push = (task_id: string, more: object) => aiTasks.push({ task_id, feature: 'kb', state: 'streaming', chunk_no: 0, ...more } as never)
const finish = (task_id: string, text: string, ai: object = {}) => push(task_id, { state: 'done', result: { text, ai: { task_id, feature: 'kb', model, finish: 'done', kb: { file_id: 5601, space_count: 1 }, ...ai } } })

function open() {
  const scope = effectScope()
  return { ...scope.run(() => useFileAsk(5601))!, close: () => scope.stop() }
}

beforeEach(() => {
  vi.resetAllMocks()
  aiTasks.clear()
  h.offline = false
  h.stop.mockResolvedValue(undefined)
})

describe('问这份文件', () => {
  it('只带这个文件去问；答完带出处，再问下一个；一次只答一个', async () => {
    const p = open()
    h.askKb.mockResolvedValueOnce({ task_id: 't1', state: 'queued', queue_pos: 2 }).mockResolvedValueOnce({ task_id: 't2', state: 'streaming' })
    expect([p.ask('  '), p.ask('字'.repeat(2001)), p.ask(' 住宿标准？ '), p.ask('连点')]).toEqual([false, false, true, false])
    await settle()
    expect(h.askKb.mock.calls).toEqual([[{ question: '住宿标准？', file_id: 5601 }]])
    expect(p.answers.value).toMatchObject([{ question: '住宿标准？', status: '排队中 2', text: '', retry: false }])
    push('t1', { model })
    push('t1', { chunk_no: 1, text: '按职级' })
    expect([p.answers.value[0]!.text, p.answers.value[0]!.status, p.ask('还没答完')]).toEqual(['按职级', '正在生成…', false])
    finish('t1', '按职级分档 [1]', { sources })
    expect(p.answers.value[0]).toMatchObject({ text: '按职级分档 [1]', sources, status: undefined, problem: undefined, caption: '由 AI 生成，仅供参考 · 内网平台 · qwen' })
    expect(p.ask('发票呢？')).toBe(true)
    await settle()
    aiTasks.drop('t1') // 前面的答完了，不靠任务列表留着
    expect(p.answers.value.map((a) => a.text)).toEqual(['按职级分档 [1]', ''])
  })

  it('没被接受：写明原因，能再问一次的换掉原来那条；文件不在知识库里的不给再问', async () => {
    const p = open()
    const refuse = (status: string) => new ApiError(409, 'ai_kb_not_indexed', `文件 ${status}`, { status })
    h.askKb.mockRejectedValueOnce(refuse('pending')).mockRejectedValueOnce(refuse('skipped'))
    p.ask('问题')
    await settle()
    expect(p.answers.value).toMatchObject([{ problem: '文件 pending', retry: true, status: undefined }])
    expect(p.again(p.answers.value[0]!.key)).toBe(true)
    await settle()
    expect(p.answers.value).toMatchObject([{ question: '问题', problem: '文件 skipped', retry: false }])
    expect(h.refresh).not.toHaveBeenCalled()
    h.askKb.mockRejectedValueOnce(new ApiError(503, 'ai_unavailable', 'AI 服务暂时不可用')).mockRejectedValueOnce(new Error('断网'))
    p.ask('第二个')
    await settle()
    p.ask('第三个')
    await settle()
    expect([p.answers.value.map((a) => a.problem), h.refresh.mock.calls.length]).toEqual([['文件 skipped', 'AI 服务暂时不可用', '没能发起，请检查网络后再试'], 1])
    // 前面的再问一次，还在原来的位置
    h.askKb.mockReturnValueOnce(new Promise(() => undefined))
    expect(p.again(p.answers.value[1]!.key)).toBe(true)
    expect(p.answers.value.map((a) => [a.question, a.status])).toEqual([['问题', undefined], ['第二个', '正在生成…'], ['第三个', undefined]])
    h.offline = true
    expect([p.ask('离线'), p.answers.value.length]).toEqual([false, 3])
  })

  it('关掉面板：没答完的停下，路上的请求回来也停下，答完的不再留', async () => {
    const p = open()
    h.askKb.mockResolvedValueOnce({ task_id: 't1', state: 'streaming' })
    p.ask('一')
    await settle()
    finish('t1', '答')
    let started = (_: unknown): void => undefined
    h.askKb.mockReturnValueOnce(new Promise((r) => (started = r)))
    p.ask('二')
    p.close()
    expect([aiTasks.get('t1'), h.stop.mock.calls]).toEqual([undefined, []])
    started({ task_id: 't2', state: 'streaming' })
    await settle()
    expect([h.stop.mock.calls, aiTasks.get('t2')]).toEqual([[['t2']], undefined])
  })
})

describe('面板什么时候有', () => {
  it('只有文件库里能打开的文件；1K 及以上默认打开，窄窗口点了才打开', () => {
    target.value = { file: { id: 1, name: 'a.pdf' } }
    aiStatus.value = {}
    expect(askable.value).toBe(false)
    target.value = { file: { id: 2, name: 'a.pdf' }, library: true }
    expect([askable.value, askOpen.value]).toEqual([true, true])
    askOpen.value = false
    target.value = { file: { id: 2, name: 'a.pdf', size: 9 }, library: true } // 补上大小：还是这个文件
    expect(askOpen.value).toBe(false)
    state.value = { at: 'gone' }
    expect(askable.value).toBe(false)
    state.value = { at: 'none', reason: '文件是空的或已损坏，打不开' }
    expect(askable.value).toBe(false)
    state.value = { at: 'loading' }
    const can = ['a.docx', 'a.TXT', 'a.png', 'a.zip', 'a.mp4', '没有扩展名'].map((name, i) => ((target.value = { file: { id: 10 + i, name }, library: true }), askable.value))
    expect(can).toEqual([true, true, false, false, false, false]) // 图片、压缩包、音视频不进知识库
    target.value = { file: { id: 2, name: 'a.pdf' }, library: true }
    aiStatus.value = undefined // 还不知道能不能用
    expect(askable.value).toBe(false)
    tier.value = 'narrow'
    target.value = { file: { id: 3 }, library: true }
    expect(askOpen.value).toBe(false)
  })
})
