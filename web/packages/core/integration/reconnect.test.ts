import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { ACCOUNTS, Terminal, until } from './harness'

let jia: Terminal
let yi: Terminal
let conv = 0
beforeEach(async () => {
  jia = await (await Terminal.browser()).ready('jia')
  yi = await (await Terminal.browser()).ready('yi')
  // 每个用例一个新群，序号从 1 开始
  conv = (await jia.client.convs.createGroup({ name: '断线测试群', user_ids: [ACCOUNTS.yi.id, ACCOUNTS.bing.id] })).id
  for (const t of [jia, yi]) {
    await until('群出现在列表里', () => t.engine.getConversation(conv))
    await t.engine.openConversation(conv)
  }
})
afterEach(async () => {
  for (const t of [jia, yi]) await t.close()
})

async function cut(t: Terminal): Promise<void> {
  t.link.cut()
  await until('发现断线', () => t.client.state !== 'online')
}
async function restore(t: Terminal): Promise<void> {
  t.link.restore()
  await until('重新连上', () => t.client.state === 'online', 20_000)
}

/** 几端的消息完全一样：条数对、序号从 1 连续（不丢、不重）、显示顺序就是序号顺序、没有停在发送中的。 */
async function sameEverywhere(count: number, ...terminals: Terminal[]): Promise<void> {
  for (const t of terminals) {
    await until(`收齐 ${count} 条`, async () => (await t.messages(conv)).filter((m) => m.seq && !m.local).length >= count, 20_000)
    const list = await t.messages(conv)
    expect(list.map((m) => m.seq)).toEqual(Array.from({ length: count }, (_, i) => i + 1))
    expect(new Set(list.map((m) => m.id)).size).toBe(count)
    expect(list.map((m) => m.id)).toEqual((await terminals[0]!.messages(conv)).map((m) => m.id))
  }
}

describe('断线重连', () => {
  it('断线期间对方发的补回来，自己排队的按顺序发出去；断线期间的撤回也补上', async () => {
    const before = await yi.sendText(conv, '断线前')
    await jia.received(conv, before)
    await cut(jia)
    const theirs = [await yi.sendText(conv, '乙一'), await yi.sendText(conv, '乙二')]
    await yi.received(conv, theirs[1]!)
    await yi.engine.recallMessage(conv, before)
    const mine = [await jia.sendText(conv, '甲一'), await jia.sendText(conv, '甲二')]
    expect((await jia.messages(conv)).filter((m) => m.local?.status === 'sending').map((m) => m.id)).toEqual(mine)
    await restore(jia)

    await sameEverywhere(7, jia, yi) // 建群、断线前、乙一、乙二、撤回、甲一、甲二
    const ids = (await jia.messages(conv)).map((m) => m.id)
    expect([ids[1], ids[2], ids[3], ids[5], ids[6]]).toEqual([before, ...theirs, ...mine])
    for (const t of [jia, yi]) {
      const m = (await t.messages(conv)).find((x) => x.id === before)
      expect(m?.recalled?.by).toBe(ACCOUNTS.yi.id)
      expect(m?.content).toBeUndefined()
    }
    // 重连后推送照常
    await jia.received(conv, await yi.sendText(conv, '重连后'))
    await sameEverywhere(8, jia, yi)
  })

  it('没打开的会话：断线期间两边都发过，重连后一条不少，未读只算对方的', async () => {
    await jia.engine.closeConversation()
    await cut(jia)
    await yi.received(conv, await yi.sendText(conv, '乙一'))
    await yi.received(conv, await yi.sendText(conv, '乙二'))
    await jia.sendText(conv, '甲一')
    await restore(jia)
    await yi.sendText(conv, '乙三')
    await sameEverywhere(5, yi)
    await sameEverywhere(5, jia)
    expect((await jia.engine.getConversation(conv))?.unread).toBe(3)
  })

  it('消息到了服务端但响应丢了：同一个 id 重发，只有一条', async () => {
    const sent: string[] = []
    jia.engine.onSendState((s) => sent.push(`${s.msgId} ${s.status}`))
    jia.link.loseReplies()
    const id = await jia.sendText(conv, '响应丢了')
    await yi.received(conv, id)
    expect((await jia.messages(conv)).find((m) => m.id === id)?.local?.status).toBe('sending')
    await cut(jia)
    await restore(jia)
    await until('重发成功', () => sent.length > 0, 20_000)
    expect(sent).toEqual([`${id} sent`])
    await jia.received(conv, await yi.sendText(conv, '下一条'))
    await sameEverywhere(3, jia, yi)
  })

  it('断线期间超过一页（200 条）：分页补齐', async () => {
    const bing = await (await Terminal.browser()).ready('bing')
    await cut(jia)
    await Promise.all([yi, bing].flatMap((t) => Array.from({ length: 105 }, (_, i) => t.sendText(conv, `${i}`))))
    await sameEverywhere(211, yi)
    await restore(jia)
    await sameEverywhere(211, jia, yi)
    await bing.close()
  })
})
