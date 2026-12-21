import { describe, expect, it } from 'vitest'
import type { ConvMemberRead } from '@im/protocol'
import { RECALL_WINDOW_MS, conversationCaps, encodeHlc, type StoredMessage } from '@im/core'
import { buildRows, type MessageVM, type RowContext } from '../rows'

const NOW = Date.parse('2026-12-18T02:00:00.000Z')
const MINUTE = 60_000

const names: Record<number, string> = { 9: '王强', 21: '李娜', 31: '刘洋' }

function msg(id: string, seq: number, ago: number, partial: Partial<StoredMessage> = {}): StoredMessage {
  const at = NOW - ago
  return {
    conv_id: 7,
    id,
    seq,
    sender_kind: 'user',
    sender_id: 21,
    kind: 'text',
    content: { text: '你好' },
    hlc: encodeHlc({ millis: at, counter: 1 }),
    created_at: new Date(at).toISOString(),
    ...partial,
  }
}

function ctx(partial: Partial<RowContext> = {}): RowContext {
  return {
    meId: 9,
    nameOf: (id) => names[id],
    roleOf: (id) => (id === 21 ? 'admin' : undefined),
    caps: undefined,
    reads: [],
    serverNow: NOW,
    wallNow: NOW,
    originalText: () => undefined,
    ...partial,
  }
}

function messages(list: StoredMessage[], partial: Partial<RowContext> = {}): MessageVM[] {
  return buildRows(list, ctx(partial)).filter((row): row is MessageVM => row.kind === 'message')
}

/** 按已知条数取出消息行（断言条数；按下标解构在类型上可能为空）。 */
function take(list: MessageVM[], count: 1): [MessageVM]
function take(list: MessageVM[], count: 2): [MessageVM, MessageVM]
function take(list: MessageVM[], count: 3): [MessageVM, MessageVM, MessageVM]
function take(list: MessageVM[], count: 4): [MessageVM, MessageVM, MessageVM, MessageVM]
function take(list: MessageVM[], count: number): MessageVM[] {
  expect(list).toHaveLength(count)
  return Array.from({ length: count }, (_, i) => list[i]!)
}

describe('消息行的显示数据', () => {
  it('别人的消息带姓名和群管理员标签；自己的消息带已读统计', () => {
    const reads: ConvMemberRead[] = [
      { user_id: 21, read_seq: 0, joined_seq: 0 },
      { user_id: 31, read_seq: 2, joined_seq: 0 },
    ]
    const [other, mine] = take(messages([msg('m1', 1, 2 * MINUTE), msg('m2', 2, MINUTE, { sender_id: 9 })], { reads }), 2)
    expect(other.mine).toBe(false)
    expect(other.senderName).toBe('李娜')
    expect(other.roleTag).toBe('群管理员')
    expect(other.read).toBeUndefined()
    expect(mine.mine).toBe(true)
    expect(mine.read).toEqual({ read: [31], unread: [21] })
    // 不是在本地发送的消息没有“重新编辑”；系统消息不能引用，这里都是文字消息
    expect(mine.canQuote).toBe(true)
  })

  it('引用已撤回的消息时只显示“该消息已撤回”；引用自己的消息署名“我”', () => {
    const gone = msg('m1', 1, 3 * MINUTE, { recalled: { by_kind: 'user', by: 21, at: new Date(NOW).toISOString() } })
    const quoting = msg('m2', 2, 2 * MINUTE, {
      content: { text: '收到', quote: { msg_id: 'm1', sender_kind: 'user', sender_id: 21, kind: 'text', summary: '你好', seq: 1 } },
    })
    const own = msg('m3', 3, MINUTE, { sender_id: 21, content: { text: '回复你', quote: { msg_id: 'm2', sender_kind: 'user', sender_id: 9, kind: 'text', summary: '收到', seq: 2 } } })
    // 被撤回的原消息在原位变成系统提示行，不是消息行
    const [quotingRow, ownQuoteRow] = take(messages([gone, quoting, own]), 2)
    expect(quotingRow.quote).toEqual({ who: '李娜', text: '该消息已撤回', seq: 1, msgId: 'm1' })
    expect(ownQuoteRow.quote).toMatchObject({ who: '我', text: '收到', msgId: 'm2' })
  })

  it('撤回：自己 2 分钟内可撤回并带时限；群主和群管理员撤回他人的消息没有时限', () => {
    const fresh = msg('m1', 1, MINUTE, { sender_id: 9 })
    const stale = msg('m2', 2, 3 * MINUTE, { sender_id: 9 })
    const sending = msg('local', 3, 0, { sender_id: 9, seq: undefined, local: { status: 'sending' } })
    const [freshRow, staleRow, sendingRow] = take(messages([fresh, stale, sending]), 3)
    expect(freshRow.canRecall).toBe(true)
    expect(freshRow.recallDeadline).toBe(NOW + RECALL_WINDOW_MS - MINUTE)
    expect(staleRow.canRecall).toBe(false)
    expect(sendingRow.canRecall).toBe(false)

    const owner = conversationCaps({ id: 7, type: 'group', owner_id: 9, max_seq: 3 }, 9)
    const [otherRow] = take(messages([msg('m1', 1, 10 * MINUTE)], { caps: owner }), 1)
    expect(otherRow.canRecall).toBe(true)
    expect(otherRow.recallDeadline).toBeUndefined()
  })

  it('应用、机器人、AI 回答带标签；发送中和失败的状态带出来', () => {
    const [app, robot, ai, failed] = take(
      messages([
        msg('m1', 1, 4 * MINUTE, { sender_kind: 'app', sender_id: undefined, content: { title: '审批通过' } }),
        msg('m2', 2, 3 * MINUTE, { sender_kind: 'robot', sender_id: undefined }),
        msg('m3', 3, 2 * MINUTE, { sender_kind: 'app', sender_id: undefined, ai: { model: 'x' } } as Partial<StoredMessage>),
        msg('local', 4, 0, { sender_id: 9, seq: undefined, local: { status: 'failed', error: '网络错误' } }),
      ]),
      4,
    )
    expect(app.tag).toBe('应用')
    expect(robot.tag).toBe('机器人')
    expect(ai.tag).toBe('AI')
    expect(failed.state).toBe('failed')
    expect(failed.error).toBe('网络错误')
  })

  it('文字消息按 @ 和网址切片，非文字消息给摘要', () => {
    const [text, file] = take(
      messages([
        msg('m1', 1, 2 * MINUTE, { content: { text: 'Hi @李娜 @所有人 看这个 http://a.b/x', mentions: [21], mention_all: true } }),
        msg('m2', 2, MINUTE, { kind: 'file', content: { file: { name: '方案.docx' } } }),
      ]),
      2,
    )
    expect(text.segments).toEqual(
      expect.arrayContaining([expect.objectContaining({ type: 'mention', userId: 21 }), expect.objectContaining({ type: 'mention', all: true }), expect.objectContaining({ type: 'link' })]),
    )
    expect(text.summary).toBe('')
    expect(file.segments).toEqual([])
    expect(file.text).toBe('[文件] 方案.docx')
    expect(file.summary).toBe(file.text)
  })
})
