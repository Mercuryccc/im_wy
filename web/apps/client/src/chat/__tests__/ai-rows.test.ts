import { describe, expect, it } from 'vitest'
import type { AiTask, StoredMessage } from '@im/core'
import { buildRows, withAiTasks, type MessageVM, type RowContext } from '../rows'

const NOW = Date.parse('2026-12-24T02:00:00.000Z')
const model = { name: 'qwen', provider: '单位大模型平台', is_public: false }
const caption = '由 AI 生成，仅供参考 · 内网平台 · qwen'
const q1 = { msg_id: 'q1', seq: 1, sender_id: 9 }

const msg = (id: string, seq: number, partial: Partial<StoredMessage> = {}): StoredMessage =>
  ({ conv_id: 7, id, seq, sender_kind: 'user', sender_id: 9, kind: 'text', content: { text: id }, hlc: String(seq), created_at: new Date(NOW - 60_000 + seq).toISOString(), ...partial })
const answer = (id: string, seq: number, ai: object = {}, partial: Partial<StoredMessage> = {}) =>
  msg(id, seq, { sender_kind: 'app', sender_id: 1, kind: 'markdown', content: { text: '回答' }, ai: { task_id: 't', feature: 'chat', model, finish: 'done', reply_to: q1, ...ai }, ...partial })
const task = (partial: Partial<AiTask>): AiTask => ({ id: 't1', feature: 'chat', convId: 7, replyTo: q1, state: 'streaming', text: '', model, since: NOW, ...partial })

function rows(list: StoredMessage[], tasks: AiTask[], ai: Partial<NonNullable<RowContext['ai']>> = {}, meId = 9): MessageVM[] {
  const names: Record<number, string> = { 9: '王强', 21: '李娜' }
  const ctx: RowContext = { meId, nameOf: (id) => names[id], roleOf: () => undefined, caps: undefined, reads: [], serverNow: NOW, wallNow: NOW, recallWindowMs: 120_000, originalText: () => undefined, ai: { appId: 1, group: false, canAsk: () => true, ...ai } }
  return withAiTasks(buildRows(list, ctx), list, tasks, ctx).filter((r): r is MessageVM => r.kind === 'message')
}

describe('AI 的回答', () => {
  it('AI 对话里能重新生成；AI 用不了时、转发出来的不能', () => {
    const list = [msg('q1', 1), answer('a1', 2), answer('f1', 3, { reply_to: undefined, forwarded: true }, { sender_kind: 'user' })]
    expect(rows(list, []).map((r) => r.ai)).toMatchObject([undefined, { caption, again: { msgId: 'q1', feature: 'chat' }, asked: undefined }, { caption, again: undefined }])
    expect(rows(list, [], { canAsk: (f) => f !== 'chat' })[1]!.ai!.again).toBeUndefined()
    expect(rows(list, [], { busy: new Set(['q1']) })[1]!.ai!.again).toBeUndefined() // 已经在重新生成
  })

  it('问文件库的回答：带着出处，重新生成仍在原来指定的空间里找；没生成成的也是', () => {
    const sources = [{ no: 1, file_id: 5601, file_name: '差旅费管理办法.pdf', space_id: 1, space_name: '本单位空间', page: 3, snippet: '' }]
    const [, a1, a2, a3] = rows([msg('q1', 1), answer('a1', 2, { feature: 'kb', kb: { space_ids: [3], space_count: 1 }, sources }), answer('a2', 3, { feature: 'kb', kb: { space_count: 4, no_answer: true }, sources: [] })], [])
    expect(a1!.ai).toMatchObject({ sources, again: { msgId: 'q1', feature: 'kb', spaceIds: [3] } })
    expect([a2!.ai!.sources, a2!.ai!.again, a3]).toEqual([undefined, { msgId: 'q1', feature: 'kb' }, undefined])
    const failed = rows([msg('q1', 1)], [task({ feature: 'kb', state: 'error', spaceIds: [3] })])
    expect(failed[1]!.ai!.again).toEqual({ msgId: 'q1', feature: 'kb', spaceIds: [3] })
  })

  it('群里写明回答的是哪个提问，不能重新生成；提问不在本机时只写是谁问的', () => {
    const list = [msg('q1', 1), answer('a1', 2), answer('a2', 3, { reply_to: { msg_id: 'old', seq: 0, sender_id: 21 }, context_msg_count: 20 })]
    const [, a1, a2] = rows(list, [], { group: true })
    expect(a1!.ai).toMatchObject({ asked: { who: '我', text: 'q1', msgId: 'q1' }, again: undefined })
    expect(a2!.ai).toMatchObject({ asked: { who: '李娜', text: '查看提问' }, caption: `参考了本群最近 20 条消息 · ${caption}` })
  })
})

describe('还没写成消息的回答', () => {
  const list = [msg('q1', 1), msg('m2', 2)]

  it('排队、正在生成的在末尾；正式消息到了就由它代替', () => {
    const queued = rows(list, [task({ state: 'queued', queuePos: 3 })]).at(-1)!
    expect(queued.ai).toMatchObject({ live: 'queued', status: '排队中，前面还有 2 人', canStop: true, taskId: 't1' })
    expect(rows(list, [task({ state: 'queued', queuePos: 1 })]).at(-1)!.ai!.status).toBe('排队中，下一个就是你')
    // 轮到了，先把前面的对话压成摘要、长会话分段总结：没有排队位置
    expect(rows(list, [task({ state: 'queued', queuePos: undefined })]).at(-1)!.ai).toMatchObject({ status: '正在准备…', canStop: true })
    const live = rows(list, [task({ text: '生成', msgId: 'a1' })]).at(-1)!
    expect(live).toMatchObject({ key: 'a1', seq: undefined, forward: 'none', copy: '', canRecall: false, ai: { live: 'streaming', text: '生成', status: '正在生成…', again: undefined } })
    // 生成完、正式消息还没到：先留着
    expect(rows(list, [task({ state: 'done', text: '全文', msgId: 'a1' })]).at(-1)!.ai).toMatchObject({ live: 'ended', text: '全文', caption, canStop: false })
    expect(rows([...list, answer('a1', 3)], [task({ state: 'done', text: '全文', msgId: 'a1' })]).map((r) => r.key)).toEqual(['q1', 'm2', 'a1'])
  })

  it('断线太久任务查不到了，正式回答其实已经在：按任务对上，不再显示“生成中断”', () => {
    expect(rows([...list, answer('a1', 3, { task_id: 't1' })], [task({ state: 'error' })]).map((r) => r.key)).toEqual(['q1', 'm2', 'a1'])
  })

  it('没生成成的写在提问下面，能重新生成；一个字没生成就停下的不显示', () => {
    const failed = task({ state: 'error', err: { code: 'ai_unavailable', msg: 'AI 服务暂时不可用' } })
    const out = rows(list, [failed])
    expect(out.map((r) => r.key)).toEqual(['q1', 'ai:t1', 'm2'])
    expect(out[1]!.ai).toMatchObject({ live: 'failed', problem: 'AI 服务暂时不可用', again: { msgId: 'q1' }, canStop: false })
    expect(rows(list, [task({ state: 'stopped' })])).toHaveLength(2)
  })

  it('提问撤回了：排队、生成到一半、没生成成的都不显示，AI 对话和群里一样', () => {
    const gone = [msg('q1', 1, { content: undefined, recalled: { by: 9, at: '' } }), msg('m2', 2)]
    for (const group of [false, true]) {
      for (const state of ['queued', 'streaming', 'done', 'stopped', 'error'] as const) expect(rows(gone, [task({ state, text: '一半' })], { group }).map((r) => r.key)).toEqual(['m2'])
    }
  })

  it('答完以后撤回了提问：回答还在，不能再重新生成', () => {
    const gone = [msg('q1', 1, { content: undefined, recalled: { by: 9, at: '' } }), answer('a1', 2), answer('a2', 3, { feature: 'kb', kb: { space_ids: [3], space_count: 1 } })]
    expect(rows(gone, []).map((r) => [r.key, r.ai?.again])).toEqual([['a1', undefined], ['a2', undefined]])
  })

  it('群里别人的提问：看得到正在生成，不能停止；没问成的不显示', () => {
    expect(rows(list, [task({ text: '生成' })], { group: true }, 21).at(-1)!.ai).toMatchObject({ live: 'streaming', canStop: false, asked: { who: '王强' } })
    expect(rows(list, [task({ state: 'queued', queuePos: 1 })], { group: true }, 21).at(-1)!.ai!.status).toBe('排队中，下一个就到')
    expect(rows(list, [task({ state: 'error' })], { group: true }, 21)).toHaveLength(2)
    expect(rows(list, [task({ state: 'error' })], { group: true })[1]!.ai).toMatchObject({ problem: '生成中断，请重试', again: undefined })
  })
})
