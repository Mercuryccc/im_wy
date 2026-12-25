/** 公告联调：发布、送达、已阅、草稿、撤回。甲是系统管理员，甲、乙在测试一部，丙在测试二部。发布每人每分钟最多 5 条。 */
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { AppIDNoticeAssistant, EventNoticeNew, EventNoticeRecalled, EventNoticeState, type NoticeSummary } from '@im/protocol'
import { isNoticeGone, uuid7, type StoredMessage } from '../src/index'
import { ACCOUNTS, DEPTS, failure, Terminal, until } from './harness'

let jia: Terminal
let yi: Terminal
/** 乙的桌面端，和浏览器同时在线。 */
let yiApp: Terminal
let bing: Terminal
beforeAll(async () => {
  jia = await (await Terminal.browser()).ready('jia')
  yi = await (await Terminal.browser()).ready('yi')
  yiApp = await (await Terminal.desktop()).ready('yi')
  bing = await (await Terminal.browser()).ready('bing')
})
afterAll(async () => {
  for (const t of [jia, yi, yiApp, bing]) await t?.close()
})

const noticeOf = (t: Terminal, kind: string, id: number) =>
  t.events.find((e) => e.kind === kind && (e.notice_id === id || (e.notice as NoticeSummary | undefined)?.id === id))
const listed = async (t: Terminal, id: number, filter?: string) => (await t.client.notices.list({ filter })).items.find((n) => n.id === id)
/** “公告助手”会话里这条公告的卡片。 */
async function card(t: Terminal, title: string): Promise<StoredMessage | undefined> {
  const conv = (await t.engine.listConversations()).find((c) => c.peer_app_id === AppIDNoticeAssistant)
  if (!conv) return undefined
  await t.engine.openConversation(conv.id)
  return (await t.messages(conv.id)).find((m) => (m.content as { title?: string } | undefined)?.title === title)
}
const onlyOne = { kind: 'depts', dept_ids: [DEPTS.one.id] }

describe('公告', () => {
  it('按部门发布重要公告：部门里的人收到推送、列表和卡片，范围外的人什么都收不到；点已阅后不再弹，两个终端一致', async () => {
    expect(await jia.client.notices.scopeCount(onlyOne)).toEqual({ recipient_count: 3 }) // 甲、乙、己；停用的、别的部门的不算
    const req = {
      title: '联调 机房断电通知',
      body_html: '<p>周六 <strong>停电</strong></p><script>alert(1)</script><p onclick="x()">请关机</p>',
      important: true,
      scope: onlyOne,
      request_id: uuid7(),
    }
    const { id } = await jia.client.notices.publish(req)
    expect((await jia.client.notices.publish(req)).id).toBe(id) // 没收到响应再提交一次，仍是同一条

    for (const t of [yi, yiApp]) await until('收到新公告的推送', () => noticeOf(t, EventNoticeNew, id))
    const detail = await yi.client.notices.get(id)
    expect(detail).toMatchObject({ important: true, scope_kind: 'depts', recipient_count: 3, is_recipient: true, published_by_me: false, publisher: { id: ACCOUNTS.jia.id } })
    expect(detail.body_html).toBe('<p>周六 <strong>停电</strong></p><p>请关机</p>')
    expect(detail.scope).toBeUndefined() // 接收人看不到范围名单
    const got = await until('公告助手的卡片', () => card(yi, req.title))
    expect(got).toMatchObject({ kind: 'card', sender_kind: 'app', content: { status: { text: '重要公告' } } })
    expect(JSON.stringify(got.content)).toContain(`/notices/${id}"`)

    // 只打开看过，重连后还要弹；点了“我已阅读”才不弹
    expect((await yi.client.notices.read(id)).acked_at ?? null).toBeNull()
    expect(await listed(yi, id, 'unacked')).toBeDefined()
    expect((await yi.client.notices.ack(id)).acked_at).toBeTruthy()
    await until('另一个终端知道已阅', () => yiApp.events.some((e) => e.kind === EventNoticeState && e.notice_id === id && !!e.acked_at))
    for (const t of [yi, yiApp]) expect(await listed(t, id, 'unacked')).toBeUndefined()
    expect(await jia.client.notices.stats(id)).toMatchObject({ recipient_count: 3, read_count: 1, unread_count: 2, acked_count: 1 })

    // 丙：乙的卡片都到了，这时丙仍然什么都没有
    expect(noticeOf(bing, EventNoticeNew, id)).toBeUndefined()
    expect(await listed(bing, id)).toBeUndefined()
    expect(await card(bing, req.title)).toBeUndefined()
    for (const call of ['get', 'read', 'ack', 'stats'] as const) {
      expect(await failure(bing.client.notices[call](id))).toMatchObject({ status: 404, code: 'not_found' })
    }
  })

  it('普通用户不能发布，也看不到发布入口要用的数据', async () => {
    const { notices } = yi.client
    for (const call of [() => notices.composeOptions(), () => notices.drafts(), () => notices.publish({ title: '不该发出去', body_html: '<p>x</p>', scope: onlyOne })]) {
      expect(await failure(call())).toMatchObject({ status: 403, code: 'forbidden' })
    }
  })

  it('草稿只有自己看得到，发布后消失；撤回后接收人看不到，卡片也撤回', async () => {
    const { notices } = jia.client
    const title = '联调 草稿发布'
    const draft = await notices.createDraft({ title: '联调 没写完', body_html: '<p>先写一半</p>' })
    const saved = await notices.saveDraft(draft.id, { title, body_html: '<p>写完了</p>', scope: onlyOne })
    expect(saved).toMatchObject({ id: draft.id, title, important: false, scope: { kind: 'depts', depts: [{ id: DEPTS.one.id, name: DEPTS.one.name }] } })
    expect(await notices.draft(draft.id)).toEqual(saved)
    expect((await yi.client.notices.list()).items.map((n) => n.title)).not.toContain(title)

    const { id } = await notices.publish({ title, body_html: saved.body_html, scope: onlyOne, draft_id: draft.id, request_id: uuid7() })
    expect(await failure(notices.draft(draft.id))).toMatchObject({ status: 404, code: 'not_found' })
    expect((await notices.drafts()).items.map((d) => d.id)).not.toContain(draft.id)
    expect(await listed(yi, id)).toMatchObject({ title, read_at: null })
    const sent = await until('公告助手的卡片', () => card(yi, title))

    expect((await notices.recall(id)).recalled_at).toBeTruthy()
    await until('收到撤回的推送', () => noticeOf(yi, EventNoticeRecalled, id))
    expect(await listed(yi, id)).toBeUndefined()
    const e: unknown = await yi.client.notices.get(id).catch((x: unknown) => x)
    expect(e).toMatchObject({ code: 'notice_recalled' })
    expect(isNoticeGone(e)).toBe(true) // 界面据此关掉详情和弹窗
    // 卡片由 im-worker 逐条撤回；等它做完，免得落到后面的用例里
    for (const t of [jia, yi]) await until('卡片撤回', async () => !(await card(t, title)))
    expect((await yi.messages(sent.conv_id)).find((m) => m.id === sent.id)?.recalled).toBeTruthy()
  })
})
