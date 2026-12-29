import { describe, expect, it } from 'vitest'
import { encodeHlc, parseHlc } from '../hlc'
import type { StoredConversation } from '../store-adapter'
import { uuid7 } from '../uuid7'
import { decodeRaw, encodeRaw, fromBase64, identityMatches, sendProblem, signedContent, toBase64, toStored, type ConvContext } from './message'

const NOW = Date.UTC(2027, 0, 11, 6, 10)
const hlc = (ms: number) => encodeHlc({ millis: ms, counter: 1 })
const sha256 = 'c0'.repeat(32)
const base = { id: uuid7(() => NOW), conv_id: 2048, sender_id: 17, device_id: 'dv_a', cert_serial: '1b2c', kind: 'text', content: { text: '服务器好像断了？' } as unknown, hlc: hlc(NOW) }
const file = { name: '现场照片.zip', size: 18874368, mime: 'application/zip', sha256 }

describe('签名对象', () => {
  it('编码后原样解得回来，中文不乱码', () => {
    const raw = encodeRaw(base)!
    expect(JSON.parse(new TextDecoder().decode(fromBase64(raw)))).toEqual({ v: 1, ...base })
    expect(decodeRaw(raw)).toEqual({ v: 1, ...base })
  })

  it('超过 64 KB 不发也不收', () => {
    const big = { ...base, content: { text: '长'.repeat(22_000) } }
    expect(encodeRaw(big)).toBeUndefined()
    expect(decodeRaw(toBase64(new TextEncoder().encode(JSON.stringify({ v: 1, ...big }))))).toBeUndefined()
  })

  it('格式不对的一律不收', () => {
    const enc = (v: unknown) => toBase64(new TextEncoder().encode(typeof v === 'string' ? v : JSON.stringify(v)))
    const ok = { v: 1, ...base }
    const bad: unknown[] = [
      undefined, 12, '不是 base64', enc('{'), enc('[]'), enc('null'), toBase64(new Uint8Array([0xff, 0xfe])),
      enc({ ...ok, v: 2 }), enc({ ...ok, id: 'x' }), enc({ ...ok, conv_id: '2048' }), enc({ ...ok, conv_id: -1 }), enc({ ...ok, sender_id: 1.5 }),
      enc({ ...ok, hlc: '-5' }), enc({ ...ok, hlc: '1e9' }), enc({ ...ok, hlc: '9223372036854775808' }),
      enc({ ...ok, kind: 'sticker' }), enc({ ...ok, content: { text: '' } }), enc({ ...ok, content: { text: 'a', mentions: ['9'] } }), enc({ ...ok, content: { text: 'a', mentions: [9, 9] } }), enc({ ...ok, content: { text: 'a', quote: 'x' } }), enc({ ...ok, content: { text: 'a', quote: { msg_id: base.id, sender_id: '9' } } }), enc({ ...ok, content: { text: 'a', quote: { msg_id: base.id, sender_id: 9, seq: 3 } } }),
      enc({ ...ok, kind: 'image', content: { file } }), enc({ ...ok, kind: 'file', content: { file: { ...file, sha256: 'xx' } } }),
      // 文件名会用来存盘：带路径、带盘符的不收
      ...['..\\a.exe', '../a', 'C:a.txt', ''].map((name) => enc({ ...ok, kind: 'file', content: { file: { ...file, name } } })),
    ]
    for (const raw of bad) expect(decodeRaw(raw)).toBeUndefined()
    // 控制字符和改变显示方向的不收，规则同 files.md；表情里的 U+200D 照收
    for (const code of [0x00, 0x0a, 0x7f, 0x9f, 0x61c, 0x200e, 0x200f, 0x202a, 0x202e, 0x2066, 0x2069]) {
      const name = `工资表${String.fromCodePoint(code)}xcod.exe`
      expect([code, decodeRaw(enc({ ...ok, kind: 'file', content: { file: { ...file, name } } }))]).toEqual([code, undefined])
    }
    // 用不到的长度不收：这些原文都要存在本机
    const long = 'a'.repeat(60_000)
    for (const v of [{ cert_serial: long }, { content: { text: 'a', quote: { msg_id: long } } }, { kind: 'file', content: { file: { ...file, mime: long } } }]) expect(decodeRaw(enc({ ...ok, ...v }))).toBeUndefined()
    expect(decodeRaw(enc({ ...ok, cert_serial: 'f'.repeat(32), kind: 'file', content: { file: { ...file, mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation' }, quote: { msg_id: base.id } } }))).toBeDefined()
    for (const name of [file.name, '全家👨\u200d👩\u200d👧.png']) expect(decodeRaw(enc({ ...ok, kind: 'file', content: { file: { ...file, name } } }))).toBeDefined()
  })

  it('服务端可能读出不一样内容的不收：多余的键、重复的键（不分大小写）、不是普通整数的数字、BOM', () => {
    const json = JSON.stringify({ v: 1, ...base })
    const enc = (t: string) => decodeRaw(toBase64(new TextEncoder().encode(t)))
    expect(enc(json)).toBeDefined()
    // 垫空白超过一倍的不收；另一种写法多出一点的照收
    const plain = JSON.stringify({ v: 1, ...base })
    expect(enc(plain.replace('{', `{${' '.repeat(plain.length * 2)}`))).toBeUndefined()
    expect(enc(plain.replace(/,/g, ', ').replace(/(?<="text":")./, (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, '0')}`))).toEqual({ v: 1, ...base })
    // 正文里像键、像数字的内容不算
    expect(decodeRaw(encodeRaw({ ...base, content: { text: '{"content": 1.5e3, "id": "\\"}', quote: { msg_id: base.id } } })!)).toBeDefined()
    for (const bad of [
      json.replace('"content":', '"Content":{"text":"不要付款"},"content":'),
      json.replace('"content":', '"content":{"text":"不要付款"},"content":'),
      json.replace('"content":', '"\\u0063ontent":{"text":"不要付款"},"content":'),
      json.replace('{"text":', '{"Text":"x","text":'),
      json.replace('"conv_id":2048', '"conv_id":2048e0'),
      json.replace('"conv_id":2048', '"conv_id":2048.0'),
      `\ufeff${json}`,
    ]) expect(enc(bad)).toBeUndefined()
    const fileJson = JSON.stringify({ v: 1, ...base, kind: 'file', content: { file } })
    expect(enc(fileJson)).toBeDefined()
    expect(enc(fileJson.replace('"name":', '"Name":"x","name":'))).toBeUndefined()
    expect(enc(fileJson.replace('"file":', '"text":"x","file":'))).toBeUndefined()
  })

  it('要签名的内容：引用只留 msg_id 和发送者，文件只留描述；没有校验值的（已上传到服务器的文件）不能直连发', () => {
    const quote = { msg_id: base.id, sender_id: 9, seq: 3, summary: '好的' }
    expect(signedContent('text', { text: 'a', mentions: [], mention_all: false, quote })).toEqual({ text: 'a', quote: { msg_id: base.id, sender_id: 9 } })
    expect(signedContent('text', { text: 'a', mentions: [9, 21, 9] })).toEqual({ text: 'a', mentions: [9, 21] })
    expect(signedContent('image', { file: { id: 0, ...file }, width: 4, height: 3 })).toEqual({ file, width: 4, height: 3 })
    expect(signedContent('file', { file: { id: 88, name: 'a.zip', size: 1, mime: '' } })).toBeUndefined()
    expect(signedContent('sticker', { file: { id: 1 } })).toBeUndefined()
  })

  it('签名里的身份要和连接的证书一致', () => {
    const from = { user_id: 17, device_id: 'dv_a', serial: '1b2c' }
    const msg = { v: 1, ...base }
    expect(identityMatches(msg, from)).toBe(true)
    expect(identityMatches(msg, { ...from, serial: 'ff' })).toBe(true) // 续期后的证书
    for (const other of [{ user_id: 9 }, { device_id: 'dv_b' }]) expect(identityMatches(msg, { ...from, ...other })).toBe(false)
  })
})

describe('谁能在哪个会话里发什么', () => {
  const direct: StoredConversation = { id: 1, type: 'direct', max_seq: 0, peer_user: { id: 17, display_name: '张伟' } }
  const group: StoredConversation = { id: 2, type: 'group', max_seq: 0 }
  const members = [{ id: 9, role: 'member' }, { id: 17, role: 'admin' }, { id: 21, role: 'member' }]
  const ctx = (conv: StoredConversation | undefined, over: Partial<ConvContext> = {}): ConvContext => ({ meId: 9, conv, members, isContact: (id) => id !== 33, ...over })
  const text = { text: '在吗' }

  it('单聊：只收对方和本人其他终端的，对方要是可见联系人', () => {
    expect(sendProblem(17, 'text', text, ctx(direct))).toBeUndefined()
    expect(sendProblem(9, 'text', text, ctx(direct))).toBeUndefined()
    expect(sendProblem(21, 'text', text, ctx(direct))).toBe('not_contact')
    expect(sendProblem(17, 'text', text, ctx(direct, { isContact: () => false }))).toBe('not_contact')
  })

  it('群聊：发送者和自己都要在本地名单里；没有名单时不收', () => {
    expect(sendProblem(21, 'text', text, ctx(group))).toBeUndefined()
    expect(sendProblem(33, 'text', text, ctx(group))).toBe('not_member')
    expect(sendProblem(21, 'text', text, ctx(group, { meId: 40 }))).toBe('not_member')
    expect(sendProblem(21, 'text', text, ctx(group, { members: undefined }))).toBe('not_member')
  })

  it('单聊、文件传输助手里不能 @ 人，@ 自己和对方也不行', () => {
    const self: StoredConversation = { id: 3, type: 'self', max_seq: 0 }
    for (const id of [9, 17]) expect(sendProblem(17, 'text', { text: 'a', mentions: [id] }, ctx(direct))).toBe('not_allowed')
    expect(sendProblem(9, 'text', { text: 'a', mentions: [9] }, ctx(self))).toBe('not_allowed')
    expect(sendProblem(17, 'text', { text: 'a', mentions: [] }, ctx(direct))).toBeUndefined()
  })

  it('文件传输助手只收自己的；没有的会话、已退出的群、应用会话不收', () => {
    const self: StoredConversation = { id: 3, type: 'self', max_seq: 0 }
    expect(sendProblem(9, 'text', text, ctx(self))).toBeUndefined()
    expect(sendProblem(17, 'text', text, ctx(self))).toBe('not_contact')
    for (const conv of [undefined, { ...group, status: 'left' }, { ...group, type: 'app' }]) expect(sendProblem(17, 'text', text, ctx(conv))).toBe('conv_unknown')
  })

  it('全员禁言、@所有人只限群主和群管理员；@ 的人要在会话里；最多 5000 字', () => {
    const muted = ctx({ ...group, mute_all: true })
    expect(sendProblem(21, 'text', text, muted)).toBe('not_allowed')
    expect(sendProblem(17, 'text', text, muted)).toBeUndefined()
    expect(sendProblem(21, 'text', { text: 'a', mention_all: true }, ctx(group))).toBe('not_allowed')
    expect(sendProblem(17, 'text', { text: 'a', mention_all: true }, ctx(group))).toBeUndefined()
    expect(sendProblem(17, 'text', { text: 'a', mentions: [9, 21] }, ctx(group))).toBeUndefined()
    expect(sendProblem(17, 'text', { text: 'a', mentions: [33] }, ctx(group))).toBe('not_allowed')
    expect(sendProblem(17, 'text', { text: '😀'.repeat(5000) }, ctx(group))).toBeUndefined()
    expect(sendProblem(17, 'text', { text: '字'.repeat(5001) }, ctx(group))).toBe('not_allowed')
  })
})

describe('转成本地消息', () => {
  const env = { raw: 'cmF3', sig: 'c2ln' }

  it('原文和签名照存；时间取 HLC，不取补传入库的时间', () => {
    const m = toStored({ v: 1, ...base }, env, { now: NOW + 1000, received: true })
    expect(m).toMatchObject({ origin: 'p2p', sender_kind: 'user', hlc: base.hlc, created_at: '2027-01-11T06:10:00.000Z', p2p: { state: 'pending', ...env, received_at: '2027-01-11T06:10:01.000Z' } })
    expect(m).not.toHaveProperty('local')
  })

  it('发送端把时间写到将来：显示顺序按本机收到的时间，原文不改', () => {
    const m = toStored({ v: 1, ...base, hlc: hlc(NOW + 86_400_000) }, env, { now: NOW, received: true })
    expect(parseHlc(m.hlc).millis).toBe(NOW)
    expect(m.p2p?.raw).toBe(env.raw)
  })

  it('文件还没有服务端 ID，记成 0；引用用本地的消息补摘要，本地没有就不显示', () => {
    const quoted = { conv_id: 2048, id: base.id, seq: 7, sender_kind: 'user', sender_id: 9, kind: 'text', content: { text: '评审几点' }, hlc: '1' }
    const msg = { v: 1, ...base, kind: 'file', content: { file, quote: { msg_id: base.id } } }
    expect(toStored(msg, env, { now: NOW, quoted }).content).toEqual({ file: { id: 0, ...file }, quote: { msg_id: base.id, seq: 7, sender_kind: 'user', sender_id: 9, kind: 'text', summary: '评审几点' } })
    expect(toStored(msg, env, { now: NOW }).content).toEqual({ file: { id: 0, ...file } })
    // 带了发送者的：对得上才显示
    const by = (sender_id: number) => toStored({ ...msg, content: { file, quote: { msg_id: base.id, sender_id } } }, env, { now: NOW, received: true, quoted }).content
    expect([by(9), by(17)]).toEqual([{ file: { id: 0, ...file }, quote: expect.objectContaining({ summary: '评审几点' }) }, { file: { id: 0, ...file } }])
  })
})
