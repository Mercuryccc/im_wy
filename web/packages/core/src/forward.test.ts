import { describe, expect, it } from 'vitest'
import { forwardError, forwardTargetError, forwardWay } from './forward'
import { ApiError } from './rest'
import type { StoredMessage } from './store-adapter'

const msg = (kind: string, content: unknown = {}, more: object = {}) => ({ kind, content, sender_kind: 'user', seq: 5, ...more }) as StoredMessage
const file = (id: number) => ({ file: { id, name: 'a.png', size: 1 } })

describe('哪些消息能转发', () => {
  it('文字、图片、文件、表情、聊天记录、AI 回答：逐条、合并都行', () => {
    const list = [msg('text'), msg('image', file(7)), msg('file', file(7)), msg('sticker', file(7)), msg('chat_record'), msg('markdown', {}, { sender_kind: 'app', ai: {} })]
    expect(list.map(forwardWay)).toEqual(Array(6).fill('any'))
  })

  it('应用、机器人发的卡片、链接、Markdown：只能合并', () => {
    expect(['card', 'link', 'markdown'].map((k) => forwardWay(msg(k, {}, { sender_kind: 'app' })))).toEqual(['merged', 'merged', 'merged'])
  })

  it('系统消息、撤回的、发送中或失败的、文件没补传的、不认识的：不能', () => {
    const list = [
      msg('system', {}, { sender_kind: 'system' }),
      msg('text', {}, { recalled: { by: 1, at: '' } }),
      msg('text', {}, { local: { status: 'sending' } }),
      msg('text', {}, { local: { status: 'failed' } }),
      msg('text', {}, { seq: undefined }),
      msg('file', file(0)),
      msg('hologram'),
    ]
    expect(list.map(forwardWay)).toEqual(Array(7).fill('none'))
  })
})

describe('没转发成功的说法', () => {
  it('每个目标的原因', () => {
    expect(forwardTargetError({ code: 'conv_muted' })).toBe('全员禁言中，只有群主和群管理员可以发言')
    expect(forwardTargetError({ code: 'peer_disabled' })).toBe('对方账号已停用，不能再发消息')
    expect(forwardTargetError({ code: 'not_member' })).toBe('你已不在这个会话里')
    expect(forwardTargetError({ code: 'forbidden', msg: 'x' })).toBe('不能转发到这个会话')
    expect(forwardTargetError({ code: 'internal', msg: '内部错误' })).toBe('内部错误')
  })

  it('整个请求失败：不能转发的消息说明有几条', () => {
    expect(forwardError(new ApiError(400, 'invalid_request', '有消息不能转发', { msg_ids: ['a', 'b'] }))).toEqual({ problem: '有 2 条消息不能转发，一条都没有发出', msgIds: ['a', 'b'] })
    expect(forwardError(new ApiError(429, 'rate_limited', '太频繁', { retry_after: 12 })).problem).toBe('转发太频繁，请 12 秒后再试')
    expect(forwardError(new ApiError(400, 'invalid_request', '请求参数不对', { fields: { msg_ids: 'too_large' } }))).toEqual({ problem: '内容太多，请分几次转发', msgIds: [] })
    expect(forwardError(new ApiError(404, 'not_found', '会话不存在'))).toEqual({ problem: '会话不存在', msgIds: [] })
    expect(forwardError(new ApiError(500, 'internal', '内部错误')).problem).toContain('不会重复发')
    expect(forwardError(new TypeError('Failed to fetch')).problem).toContain('网络连接失败')
  })
})
