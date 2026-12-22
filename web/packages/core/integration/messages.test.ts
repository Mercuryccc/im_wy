import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { SystemContent } from '@im/protocol'
import type { StoredMessage } from '../src/index'
import { ACCOUNTS, failure, Terminal, until } from './harness'

const texts = (list: StoredMessage[]): unknown[] => list.map((m) => (m.content as { text?: string } | undefined)?.text)
const unread = async (t: Terminal, convId: number): Promise<number | undefined> =>
  (await t.engine.getConversation(convId))?.unread

/** 取或建单聊，和应用里“发消息”的做法相同：会话对象先进列表再打开。 */
async function direct(t: Terminal, userId: number): Promise<number> {
  const conv = await t.client.convs.direct({ user_id: userId })
  await t.engine.store.putConversation(conv)
  await t.engine.openConversation(conv.id)
  return conv.id
}

let jia: Terminal
let yi: Terminal
/** 乙的桌面端，和浏览器同时在线。 */
let yiApp: Terminal
let bing: Terminal
beforeEach(async () => {
  jia = await (await Terminal.browser()).ready('jia')
  yi = await (await Terminal.browser()).ready('yi')
  yiApp = await (await Terminal.desktop()).ready('yi')
  bing = await (await Terminal.browser()).ready('bing')
})
afterEach(async () => {
  for (const t of [jia, yi, yiApp, bing]) await t.close()
})

describe('单聊', () => {
  it('对方的全部终端都收到；一端读了，另一端未读清零，发送者看到已读；撤回后两边都变成撤回提示', async () => {
    const conv = await direct(jia, ACCOUNTS.yi.id)
    const first = await jia.sendText(conv, '第一条')
    const second = await jia.sendText(conv, '第二条')
    await jia.received(conv, second)
    for (const t of [yi, yiApp]) {
      await t.received(conv, second)
      const list = await t.messages(conv)
      expect(list.map((m) => m.id)).toEqual([first, second])
      expect(list.map((m) => m.seq)).toEqual([1, 2])
      expect(list[0]).toMatchObject({ sender_kind: 'user', sender_id: ACCOUNTS.jia.id, kind: 'text', content: { text: '第一条' } })
      expect(await unread(t, conv)).toBe(2)
      const [item] = await t.engine.listConversations()
      expect(item).toMatchObject({ id: conv, type: 'direct', peer_user: { id: ACCOUNTS.jia.id, display_name: ACCOUNTS.jia.name } })
      expect((item?.last_msg as StoredMessage).id).toBe(second)
    }
    expect((await jia.messages(conv)).every((m) => m.local === undefined)).toBe(true)
    expect(await unread(jia, conv)).toBe(0)

    yi.engine.markRead(conv, 2)
    await yi.engine.flushMarks()
    expect(await unread(yi, conv)).toBe(0)
    await until('另一端未读清零', async () => (await unread(yiApp, conv)) === 0)
    await until('发送者看到对方已读', async () =>
      (await jia.engine.listMemberReads(conv)).some((r) => r.user_id === ACCOUNTS.yi.id && r.read_seq === 2),
    )
    expect((await jia.client.convs.reads(conv)).items).toContainEqual(expect.objectContaining({ user_id: ACCOUNTS.yi.id, read_seq: 2 }))

    expect(await failure(yi.engine.recallMessage(conv, first))).toMatchObject({ name: 'WsRequestError', code: 'forbidden' })
    await jia.engine.recallMessage(conv, first)
    for (const t of [jia, yi, yiApp]) {
      const m = await until('消息变成撤回提示', async () => (await t.messages(conv)).find((x) => x.id === first && x.recalled))
      expect(m.recalled?.by).toBe(ACCOUNTS.jia.id)
      expect(m.content).toBeUndefined()
    }
    // 历史消息里也不再有原文
    const { items } = await yi.client.convs.history(conv, { msg_ids: [first] })
    expect(items).toHaveLength(1)
    expect(items[0]?.recalled?.by).toBe(ACCOUNTS.jia.id)
    expect(JSON.stringify(items)).not.toContain('第一条')
  })

  it('重新登录后来了新消息：未读数只加一', async () => {
    const conv = await direct(jia, ACCOUNTS.bing.id)
    await bing.close()
    for (const text of ['一', '二', '三']) await jia.received(conv, await jia.sendText(conv, text))

    bing = await (await Terminal.browser()).ready('bing')
    expect(await unread(bing, conv)).toBe(3)
    const id = await jia.sendText(conv, '四')
    await bing.received(conv, id)
    expect(await unread(bing, conv)).toBe(4)
    await bing.engine.openConversation(conv)
    expect(texts(await bing.messages(conv))).toEqual(['一', '二', '三', '四'])
    expect(await unread(bing, conv)).toBe(4)
  })
})

describe('群聊', () => {
  it('建群、三人发言、@ 提醒、引用；各端顺序一致；群主撤回别人的消息', async () => {
    const group = await jia.client.convs.createGroup({ name: '联调测试群', user_ids: [ACCOUNTS.yi.id, ACCOUNTS.bing.id] })
    const all = [jia, yi, yiApp, bing]
    for (const t of all) {
      const conv = await until('群出现在列表里', () => t.engine.getConversation(group.id))
      expect(conv).toMatchObject({ type: 'group', name: '联调测试群', member_count: 3 })
      await t.engine.openConversation(group.id)
      const [created] = await t.messages(group.id)
      expect((created?.content as SystemContent).event).toBe('group_created')
      expect(await unread(t, group.id)).toBe(0) // 系统消息不算未读
    }

    const at = await jia.engine.sendMessage(group.id, 'text', { text: '@测试丙 看一下', mentions: [ACCOUNTS.bing.id] })
    const { seq } = await bing.received(group.id, at)
    expect((await bing.engine.getConversation(group.id))?.mention_seq).toBe(seq)
    await yi.received(group.id, at)
    expect((await yi.engine.getConversation(group.id))?.mention_seq ?? 0).toBe(0)
    const reply = await bing.engine.sendMessage(group.id, 'text', { text: '收到', quote: { msg_id: at } })
    expect((await yi.received(group.id, reply)).content).toMatchObject({ quote: { msg_id: at, sender_id: ACCOUNTS.jia.id } })

    // 三人同时发
    const ids = await Promise.all(
      [jia, yi, bing].flatMap((t, i) => [0, 1, 2, 3, 4].map((n) => t.sendText(group.id, `${i}-${n}`))),
    )
    for (const t of all) for (const id of ids) await t.received(group.id, id)
    const expected = (await yiApp.messages(group.id)).map((m) => m.id)
    for (const t of all) {
      const list = await t.messages(group.id)
      expect(list.map((m) => m.id)).toEqual(expected)
      expect(list.map((m) => m.seq)).toEqual(list.map((_, i) => i + 1)) // 序号连续：不丢、不重
      expect(list.every((m) => m.local === undefined)).toBe(true)
    }

    expect(await failure(yi.engine.recallMessage(group.id, reply))).toMatchObject({ code: 'forbidden' })
    await jia.engine.recallMessage(group.id, reply)
    const recalled = await until('群主撤回', async () => (await bing.messages(group.id)).find((m) => m.id === reply && m.recalled))
    expect(recalled.recalled?.by).toBe(ACCOUNTS.jia.id)
  })
})
