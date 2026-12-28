import type { Frame } from '@im/protocol'
import { describe, expect, it, vi } from 'vitest'
import { compareMessageOrder, encodeHlc } from './hlc'
import { createMemorySyncStore, type StoredConversation, type StoredMessage } from './store-adapter'
import { SyncEngine } from './sync'

const ME = 9
const AT = '2026-12-24T02:00:00.000Z'

/** 一个没有打开的群，本人是普通成员；push 推一条系统消息。 */
async function group(more: Partial<StoredConversation> = {}) {
  const base: StoredConversation = { id: 1, type: 'group', name: '老名字', owner_id: 21, role: 'member', status: 'active', member_count: 5, joined_seq: 0, max_seq: 3, read_seq: 3, unread: 0, ...more }
  const s = { base, asked: [] as string[], fetched: undefined as StoredConversation | undefined }
  const listeners: Array<(f: Frame) => void> = []
  const wsRequest = async (t: string) => {
    s.asked.push(t)
    if (t === 'msg.send') return { seq: s.base.max_seq + 2, hlc: encodeHlc({ millis: 1799430012999, counter: 0 }), created_at: AT, content: { text: '发到群里' } }
    return t === 'sync.convs' ? { items: [s.base] } : { items: [], has_more: false }
  }
  const client = { user: { id: ME }, state: 'online', wsRequest, onPush: (cb: (f: Frame) => void) => (listeners.push(cb), () => {}), onStateChange: () => () => {} }
  const engine = new SyncEngine({
    client: client as never,
    store: createMemorySyncStore(compareMessageOrder),
    random: () => 0,
    nameOf: (id) => (id === 21 ? '李娜' : undefined),
    fetchConversation: async () => {
      s.asked.push('conv')
      if (!s.fetched) throw new TypeError('断网')
      return s.fetched
    },
  })
  engine.start()
  await engine.reconcile()
  await engine.store.setLocalMaxSeq(1, base.max_seq)
  s.asked.length = 0
  let seq = base.max_seq
  const push = async (event: string, content: object = {}) => {
    seq += 1
    const msg: StoredMessage = { conv_id: 1, seq, id: `s${seq}`, kind: 'system', sender_kind: 'system', sender_id: 0, content: { event, actor_id: 21, ...content }, hlc: encodeHlc({ millis: 1799430012000 + seq, counter: 0 }), created_at: AT }
    for (const l of listeners) l({ t: 'msg.push', d: msg } as never)
    await vi.waitFor(async () => expect(await engine.store.getMessage(1, msg.id)).toBeDefined())
    await vi.waitFor(async () => expect((await engine.getConversation(1))?.max_seq).toBeGreaterThanOrEqual(seq))
    return (await engine.getConversation(1))!
  }
  return { s, engine, push }
}

describe('没打开的群收到系统消息：会话资料跟着变，不重取会话', () => {
  it('全员禁言开了又关：不能发言的原因跟着变；群管理员不受影响', async () => {
    const { s, push } = await group()
    expect(await push('group_mute_all', { mute_all: true })).toMatchObject({ mute_all: true, readonly_reason: 'conv_muted' })
    const off = await push('group_mute_all')
    expect([off.mute_all, off.readonly_reason]).toEqual([undefined, undefined])
    expect(s.asked).toEqual([])
    const admin = await group({ role: 'admin' })
    expect((await admin.push('group_mute_all', { mute_all: true })).readonly_reason).toBeUndefined()
  })

  it('群名、群公告', async () => {
    const { push } = await group()
    expect((await push('group_renamed', { name: '新名字' })).name).toBe('新名字')
    expect((await push('group_notice', { text: '明天停电' })).notice).toEqual({ text: '明天停电', updated_by: { id: 21, display_name: '李娜' }, updated_at: AT })
    expect((await push('group_notice')).notice).toBeUndefined()
  })

  it('群主和群管理员变化：禁言时能不能发言跟着变', async () => {
    const { push } = await group({ mute_all: true, readonly_reason: 'conv_muted' })
    const seen = async (event: string, content: object) => {
      const c = await push(event, content)
      return [c.owner_id, c.role, c.readonly_reason]
    }
    expect(await seen('admins_added', { user_ids: [ME] })).toEqual([21, 'admin', undefined])
    expect(await seen('admins_removed', { user_ids: [ME] })).toEqual([21, 'member', 'conv_muted'])
    expect(await seen('owner_transferred', { user_ids: [ME] })).toEqual([ME, 'owner', undefined])
    expect(await seen('owner_transferred', { actor_id: ME, user_ids: [12] })).toEqual([12, 'member', 'conv_muted'])
  })

  it('人数；本人退出、被移出、群解散', async () => {
    const { push } = await group()
    expect((await push('members_added', { user_ids: [11, 12] })).member_count).toBe(7)
    expect(await push('member_removed', { user_ids: [11] })).toMatchObject({ member_count: 6, status: 'active' })
    expect(await push('member_left', { actor_id: 12 })).toMatchObject({ member_count: 5, status: 'active' })
    expect(await push('member_removed', { user_ids: [ME] })).toMatchObject({ status: 'removed', left_seq: 7, readonly_reason: 'removed' })
    expect(await (await group()).push('member_left', { actor_id: ME })).toMatchObject({ status: 'left', left_seq: 4, readonly_reason: 'left' })
    expect(await (await group({ role: 'owner' })).push('group_dissolved')).toMatchObject({ status: 'dissolved', left_seq: 4, readonly_reason: 'dissolved' })
  })

  it('被移出后又加回来：马上能用，只能看这之后的，再重取一次会话；没取到也不报错', async () => {
    for (const online of [true, false]) {
      const { s, engine, push } = await group({ status: 'removed', left_seq: 3, readonly_reason: 'removed' })
      if (online) s.fetched = { ...s.base, status: 'active', left_seq: undefined, readonly_reason: undefined, joined_seq: 4, max_seq: 4 }
      const c = await push('members_added', { user_ids: [ME] })
      expect([c.status, c.left_seq, c.readonly_reason]).toEqual(['active', undefined, undefined])
      await vi.waitFor(async () => expect([s.asked, (await engine.getConversation(1))?.joined_seq]).toEqual([['conv'], online ? 4 : 3]))
    }
  })

  it('晚到的旧会话对象不把资料改回去；不比事件旧的照用', async () => {
    const { s, engine, push } = await group()
    await push('group_renamed', { name: '新名字' })
    await push('group_mute_all', { mute_all: true })
    await engine.putConversation({ ...s.base, max_seq: 4, pinned: true })
    expect(await engine.getConversation(1)).toMatchObject({ name: '新名字', mute_all: true, readonly_reason: 'conv_muted', pinned: true })
    await engine.putConversation({ ...s.base, name: '又改了', max_seq: 5 })
    const c = await engine.getConversation(1)
    expect([c?.name, c?.mute_all]).toEqual(['又改了', undefined])
  })

  it.each([
    ['group_mute_all', { mute_all: true }, { mute_all: true, readonly_reason: 'conv_muted' }],
    ['group_renamed', { name: '新名字' }, { name: '新名字' }],
    ['members_added', { user_ids: [30, 31] }, { member_count: 7 }],
    ['member_removed', { user_ids: [ME] }, { status: 'removed', member_count: 4 }],
  ])('自己发的先得到了序号，排在前面的 %s 才到：资料照样更新，只算一次', async (event, content, want) => {
    const { engine, push } = await group()
    await engine.sendMessage(1, 'text', { text: '发到群里' })
    await vi.waitFor(async () => expect((await engine.getConversation(1))?.max_seq).toBe(5))
    expect(await push(event, content)).toMatchObject({ ...want, max_seq: 5 })
    await engine.putHistory([(await engine.store.getMessage(1, 's4'))!])
    expect(await engine.getConversation(1)).toMatchObject(want)
  })

  it('拉到的历史里的旧事件不算数', async () => {
    const { engine } = await group({ name: '现在的名字', max_seq: 8 })
    const old: StoredMessage = { conv_id: 1, seq: 2, id: 'old', kind: 'system', sender_kind: 'system', content: { event: 'group_renamed', name: '很早的名字' }, hlc: encodeHlc({ millis: 1, counter: 0 }) }
    await engine.putHistory([old])
    expect((await engine.getConversation(1))?.name).toBe('现在的名字')
  })
})
