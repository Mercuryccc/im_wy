import { describe, expect, it } from 'vitest'
import type { ConvMemberRead } from '@im/protocol'
import { RECALL_WINDOW_MS, conversationCaps, encodeHlc, type StoredMessage, type UploadSnapshot } from '@im/core'
import { buildRows, uploadRows, type MessageVM, type RowContext } from '../rows'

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
    recallWindowMs: RECALL_WINDOW_MS,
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

describe('引用', () => {
  const quoting = (quote: object, kind = 'text') => msg('q', 9, 0, { kind, content: { text: '回复', quote } as never })
  const last = (list: StoredMessage[]) => messages(list).at(-1)!.quote

  it('原消息不在本机、服务端没有给摘要：写已撤回；还没发出去的只有消息 ID，不算', () => {
    for (const kind of ['text', 'image']) expect(last([quoting({ msg_id: 'm1', seq: 1, sender_kind: 'user', sender_id: 21, kind })])).toEqual({ who: '李娜', text: '该消息已撤回', seq: 1, msgId: 'm1' })
    expect(last([quoting({ msg_id: 'm1', seq: 1, sender_kind: 'user', sender_id: 21, kind: 'text', summary: '你好' })])?.text).toBe('你好')
    expect(last([quoting({ msg_id: 'm1' })])).toMatchObject({ who: '某同事', seq: undefined })
    expect(last([quoting({ msg_id: 'm1' })])?.text).not.toBe('该消息已撤回')
  })

  it('原消息过了保留期：不说成撤回，本机还留着原消息也一样', () => {
    const reply = quoting({ msg_id: 'm1', seq: 1, sender_kind: 'user', sender_id: 21, kind: 'text', expired: true })
    for (const list of [[reply], [msg('m1', 1, MINUTE), reply]]) expect(last(list)).toEqual({ who: '李娜', text: '原消息已过保留期', seq: 1, msgId: 'm1' })
  })

  it('还没发出去：人名看本机的原消息，自己的写“我”', () => {
    const who = (over: Partial<StoredMessage>) => last([msg('m1', 1, MINUTE, over), quoting({ msg_id: 'm1' })])
    expect(who({})).toMatchObject({ who: '李娜', text: '你好' })
    expect([who({ sender_id: 9 })?.who, who({ sender_kind: 'app', sender_id: 21 })?.who]).toEqual(['我', '应用'])
  })

  it('发送失败、未能存档的不能引用；还在发的、等补传的降级时可以，连着服务器时要等有了序号', () => {
    const caps = conversationCaps({ id: 7, type: 'direct', max_seq: 0, status: 'active' }, 9)
    const can = (over: Partial<StoredMessage>) => messages([msg('m1', 1, 0, { seq: undefined, sender_id: 9, ...over })], { caps })[0]!.canQuote
    expect([can({ local: { status: 'failed' } }), can({ local: { status: 'sending' } }), can({ p2p: { state: 'rejected' } }), can({ p2p: { state: 'pending' } })]).toEqual([false, true, false, true])
    const direct = (connected: boolean, state: string, seq?: number) => messages([msg('m1', 1, 0, { seq, p2p: { state } as StoredMessage['p2p'] })], { caps, direct: { convType: 'direct', connected, on: !connected, since: 0 } })[0]!.canQuote
    expect([direct(false, 'pending'), direct(true, 'pending'), direct(true, 'pending', 1), direct(true, 'archived', 1)]).toEqual([true, false, true, true])
  })
})

describe('消息行的显示数据', () => {
  it('别人的消息带姓名和群管理员标签；自己的消息带已读统计', () => {
    const reads: ConvMemberRead[] = [
      { user_id: 21, read_seq: 0, joined_seq: 0 },
      { user_id: 31, read_seq: 2, joined_seq: 0 },
    ]
    const [other, mine] = take(messages([msg('m1', 1, 2 * MINUTE), msg('m2', 2, MINUTE, { sender_id: 9 })], { reads, convType: 'group' }), 2)
    expect(other.mine).toBe(false)
    expect(other.senderName).toBe('李娜')
    expect(other.roleTag).toBe('群管理员')
    expect(other.read).toBeUndefined()
    expect(mine.mine).toBe(true)
    expect(mine.read).toEqual({ read: [31], unread: [21] })
    // 不是在本地发送的消息没有“重新编辑”；系统消息不能引用
    // 不能发消息的会话（应用通知、全员禁言）不给引用
    expect([mine.canQuote, other.canQuote]).toEqual([false, false])
    const caps = conversationCaps({ id: 7, type: 'direct', max_seq: 0, joined_seq: 0, read_seq: 0, unread: 0, pinned: false, muted: false, status: 'active' }, 9)
    expect(messages([msg('m1', 1, MINUTE)], { caps })[0]?.canQuote).toBe(true)
    expect(messages([msg('m1', 1, MINUTE)], { caps: { ...caps, canSend: false } })[0]?.canQuote).toBe(false)
  })

  it('应用、机器人和群管理员同号：不带“群管理员”标签；群主能随时撤回它们的消息，普通成员不能', () => {
    const list = [msg('m1', 1, 90 * MINUTE, { sender_kind: 'robot' }), msg('m2', 2, 90 * MINUTE, { sender_kind: 'app' })]
    const group = { id: 7, type: 'group', max_seq: 0, joined_seq: 0, read_seq: 0, unread: 0, pinned: false, muted: false, status: 'active' } as const
    const see = (role: 'owner' | 'member') => messages(list, { caps: conversationCaps({ ...group, role, owner_id: role === 'owner' ? 9 : 12 }, 9) }).map((m) => [m.roleTag, m.canRecall, m.recallDeadline])
    expect(see('owner')).toEqual([['', true, undefined], ['', true, undefined]])
    expect(see('member')).toEqual([['', false, undefined], ['', false, undefined]])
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
    // 文件名里改变显示方向的控制符不显示
    const file = msg('m4', 4, 0, { content: { text: '看下', quote: { msg_id: 'm0', sender_kind: 'user', sender_id: 9, kind: 'file', summary: '[文件] 工资表\u202excod.exe', seq: 1 } } })
    expect(messages([file])[0]!.quote?.text).toBe('[文件] 工资表xcod.exe')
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
    // 后台调长、调短
    const can = (recallWindowMs: number) => take(messages([fresh, stale], { recallWindowMs }), 2).map((r) => r.canRecall)
    expect([can(5 * MINUTE), can(MINUTE / 2)]).toEqual([[true, true], [false, false]])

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
        msg('m3', 3, 2 * MINUTE, { sender_kind: 'app', sender_id: undefined, ai: { model: 'x' } } as unknown as Partial<StoredMessage>),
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
    expect([text.copy, file.copy]).toEqual([text.text, ''])
  })

  it('重算时内容和姓名没变就用原来切好的；改了名、内容变了再切', () => {
    const m = msg('m1', 1, 0, { content: { text: 'Hi @李娜', mentions: [21] } })
    const first = messages([m])[0]!.segments
    expect(messages([{ ...m, seq: 2 }], { wallNow: NOW + MINUTE })[0]!.segments).toBe(first)
    expect(messages([m], { nameOf: () => '李' })[0]!.segments).toMatchObject([{ text: 'Hi ' }, { type: 'mention', text: '@李' }, { text: '娜' }])
    ;(m.content as { text: string }).text = '改过的'
    expect(messages([m])[0]!.segments).toMatchObject([{ type: 'text', text: '改过的' }])
  })

  it('卡片、链接、Markdown 有各自的显示数据，能复制出文字；不认识的类型只有摘要', () => {
    const [card, md, odd] = take(
      messages([
        msg('m1', 1, 3 * MINUTE, { sender_kind: 'app', sender_id: 7, kind: 'card', content: { title: '磁盘告警', fields: [{ label: '主机', value: 'db-01' }] } }),
        msg('m2', 2, 2 * MINUTE, { sender_kind: 'robot', sender_id: 3, kind: 'markdown', content: { title: '巡检', text: '## 巡检\n> 正常' } }),
        msg('m3', 3, MINUTE, { sender_kind: 'app', sender_id: 7, kind: 'hologram', content: { title: 'x' } }),
      ]),
      3,
    )
    expect(card.app).toMatchObject({ kind: 'card', title: '磁盘告警' })
    expect([card.copy, card.text]).toEqual(['磁盘告警\n主机：db-01', '[卡片] 磁盘告警'])
    expect([md.app, md.copy]).toEqual([{ kind: 'markdown', text: '## 巡检\n> 正常' }, '## 巡检\n> 正常'])
    expect([odd.app, odd.copy]).toEqual([undefined, ''])
  })
})

describe('文件与图片消息', () => {
  it('图片、文件消息带出文件信息（卡片用），文字消息没有', () => {
    const [img, file, text] = take(
      messages([
        msg('m1', 1, 3 * MINUTE, { kind: 'image', content: { file: { id: 501, name: '机房平面图.png', size: 18865, mime: 'image/png' }, width: 1200, height: 760 } }),
        msg('m2', 2, 2 * MINUTE, { kind: 'file', content: { file: { id: 502, name: 'V1 技术设计.docx', size: 2516582 } } }),
        msg('m3', 3, MINUTE),
      ]),
      3,
    )
    expect(img.file).toMatchObject({ kind: 'image', id: 501, name: '机房平面图.png', width: 1200, height: 760 })
    expect(file.file).toMatchObject({ kind: 'file', id: 502, name: 'V1 技术设计.docx', size: 2516582 })
    expect(text.file).toBeUndefined()
  })

  it('上传中的文件排在消息流末尾，行 key 带上传任务 ID', () => {
    const snap = { id: 'up-1', name: '设备镜像-v2.iso', size: 1, phase: 'uploading' } as UploadSnapshot
    expect(uploadRows([snap])).toEqual([{ kind: 'upload', key: 'upload:up-1', snap }])
  })
})

describe('直连消息', () => {
  const ack = (userId: number) => ({ user_id: userId, device_id: String(userId * 10) })
  const own = (p2p: Partial<NonNullable<StoredMessage['p2p']>>, partial: Partial<StoredMessage> = {}) =>
    msg('d1', 0, MINUTE, { sender_id: 9, seq: undefined, p2p: { state: 'pending', ...p2p }, ...partial })
  const status = (convType: string, p2p: Parameters<typeof own>[0], connected = false, on = !connected) =>
    take(messages([own(p2p)], { direct: { convType, connected, on, since: 0 } }), 1)[0].direct?.text

  it('投递文字：送达、等待、拒收、待补传、未能存档', () => {
    expect(status('direct', { acks: [ack(21)] })).toBe('已送达 · 直连')
    expect(status('direct', {})).toBe('等待对方上线')
    // 只有自己的另一台电脑收到，不算对方送达
    expect(status('direct', { acks: [ack(9)] })).toBe('等待对方上线')
    expect(status('direct', { refused: [{ ...ack(21), code: 'not_contact' }] })).toBe('对方没有接收')
    expect(status('group', { acks: [ack(21), { user_id: 21, device_id: '211' }, ack(31)] })).toBe('已送达 2 人 · 直连')
    expect(status('group', {})).toBe('等服务器恢复后送达')
    expect(status('self', {})).toBe('已保存在本机')
    expect(status('direct', { acks: [ack(21)] }, true)).toBe('已送达 · 待补传到服务器')
    // 已经连上服务器：不再说等对方上线、等服务器恢复，也不说对方没有接收
    for (const type of ['direct', 'group', 'self']) expect(status(type, {}, true)).toBe('待补传到服务器')
    expect(status('direct', { refused: [{ ...ack(21), code: 'not_contact' }] }, true)).toBe('待补传到服务器')
    expect(status('direct', { state: 'rejected', reason: 'cert_revoked' }, true)).toBe('未能存档：这台电脑的直连证书已被吊销')
    expect(status('direct', { state: 'rejected', reason: 'not_member' }, true)).toBe('未能存档：你已不在这个会话里')
    expect(status('direct', { state: 'rejected', reason: 'id_conflict' }, true)).toBe('未能存档：消息编号被占用')
    expect(status('direct', { state: 'archived', acks: [ack(21)] })).toBeUndefined()
  })

  it('别人发来的：只有没能存档时写出原因', () => {
    const theirs = (p2p: Parameters<typeof own>[0]) =>
      take(messages([own({ raw: 'x', received_at: '', ...p2p }, { sender_id: 21 })], { direct: { convType: 'group', connected: true, on: false, since: 0 } }), 1)[0].direct
    expect([theirs({}), theirs({ state: 'archived' })]).toEqual([undefined, undefined])
    expect(theirs({ state: 'rejected', reason: 'id_conflict' })).toEqual({ text: '未能存档：消息编号被占用', tone: 'bad' })
    expect(theirs({ state: 'rejected', reason: 'not_member' })?.text).toBe('未能存档：对方已不在这个会话里')
    expect(theirs({ state: 'rejected', reason: 'cert_revoked' })?.text).toBe('未能存档：对方的直连证书已被吊销')
  })

  it('本机自己不能直连时：没送达的等服务器恢复，不说等对方上线', () => {
    const cut = (p2p: Parameters<typeof own>[0]) => status('direct', p2p, false, false)
    expect(cut({})).toBe('等服务器恢复后送达')
    expect(cut({ acks: [ack(21)] })).toBe('已送达 · 直连')
    expect(cut({ refused: [{ ...ack(21), code: 'not_contact' }] })).toBe('对方没有接收')
  })

  it('撤回后能重新编辑；不能发言时没有', () => {
    const gone = [msg('m1', 1, MINUTE, { sender_id: 9, content: undefined, recalled: { by: 9, at: '' } })]
    const can = (caps?: Partial<RowContext['caps']>) => buildRows(gone, ctx({ originalText: () => '九点', caps: caps as RowContext['caps'] })).map((r) => r.kind === 'system' && r.canReedit).at(-1)
    expect([can({ canSend: true }), can({ canSend: false }), can()]).toEqual([true, false, true]) // AI 对话没有 caps
  })

  it('还没存档的消息不能撤回，也没有已读人数', () => {
    const [row] = take(messages([own({ acks: [ack(21)] })], { convType: 'direct', reads: [{ user_id: 21, read_seq: 9, joined_seq: 0 }], direct: { convType: 'direct', connected: false, on: true, since: 0 } }), 1)
    expect(row.canRecall).toBe(false)
    expect([row.read, row.peerRead]).toEqual([undefined, undefined])
  })

  it('对方直连发来的文件可以接收；收到本机的图片换成本机 ID', () => {
    const file = msg('f1', 0, MINUTE, { seq: undefined, kind: 'file', content: { file: { id: 0, name: '方案.docx', size: 10 } }, p2p: { state: 'pending', raw: 'x' } })
    const image = msg('i1', 0, MINUTE, { seq: undefined, kind: 'image', content: { width: 2, height: 1, file: { id: 0, name: 'a.png', size: 10 } }, p2p: { state: 'pending', raw: 'x', path: 'D:/a.png' } })
    const [f, i] = take(messages([file, image], { localImage: () => -1 }), 2)
    expect(f.localFile).toEqual({ path: undefined, canReceive: true })
    expect(f.file?.id).toBe(0)
    expect(i.localFile).toEqual({ path: 'D:/a.png', canReceive: false })
    expect(i.file?.id).toBe(-1)
    // 服务端不给存档的不再收；已经收下的、自己发的照常
    const refused = (p2p: object, extra = {}) => take(messages([{ ...file, ...extra, p2p: { state: 'rejected', raw: 'x', ...p2p } }]), 1)[0]!.localFile
    expect([refused({}), refused({ path: 'D:/a.zip' }), refused({ path: 'D:/a.zip' }, { sender_id: 9 })]).toEqual([
      { path: undefined, canReceive: false, refused: true }, { path: 'D:/a.zip', canReceive: false }, { path: 'D:/a.zip', canReceive: false },
    ])
  })

  it('“已切换到局域网直连”放在切换之后的第一条消息前面', () => {
    const list = [msg('m1', 1, 10 * MINUTE), msg('m2', 2, MINUTE)]
    const rows = buildRows(list, ctx({ direct: { convType: 'group', connected: false, on: true, since: NOW - 5 * MINUTE } }))
    const at = rows.findIndex((r) => r.kind === 'system')
    expect(rows[at]).toMatchObject({ icon: 'warn' })
    expect((rows[at] as { text: string }).text).toContain('服务器连接中断，已切换到局域网直连')
    expect(rows[at - 1]).toMatchObject({ key: 'm1' })
    expect(rows[at + 1]).toMatchObject({ key: 'm2' })
  })
})
