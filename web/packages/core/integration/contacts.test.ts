import { expect, it } from 'vitest'
import { OrgBook } from '../src/index'
import { ACCOUNTS, DEPTS, failure, Terminal, until } from './harness'

it('通讯录：全量取回部门和人员；有人改了签名，在线的人收到通知，只取回变化的部分', async () => {
  const jia = await (await Terminal.browser()).ready('jia')
  const yi = await (await Terminal.browser()).ready('yi')

  const book = new OrgBook()
  const full = await jia.client.org.sync()
  expect(full.mode).toBe('full')
  book.apply(full)
  expect(book.childrenOf(null).map((d) => d.name)).toEqual([DEPTS.root.name])
  expect(book.childrenOf(DEPTS.root.id).map((d) => d.name)).toEqual([DEPTS.one.name, DEPTS.two.name])
  // 已停用的人留着姓名，不进成员列表
  expect(book.membersOf(DEPTS.two.id).map((u) => u.display_name)).toEqual([ACCOUNTS.bing.name, ACCOUNTS.locked.name])
  expect(book.user(ACCOUNTS.left.id)).toMatchObject({ display_name: ACCOUNTS.left.name, disabled: true })
  expect(book.user(ACCOUNTS.yi.id)).toMatchObject({
    username: ACCOUNTS.yi.username,
    pinyin: ACCOUNTS.yi.pinyin,
    pinyin_initials: 'csy',
    extension: String(ACCOUNTS.yi.id),
    depts: [{ dept_id: DEPTS.one.id, title: ACCOUNTS.yi.title, primary: true, sort: ACCOUNTS.yi.id }],
  })

  const unchanged = await jia.client.org.sync(book.version)
  expect(unchanged).toMatchObject({ mode: 'delta', version: book.version, users: [], depts: [] })

  let changed = 0
  jia.engine.onOrgChanged(() => (changed += 1))
  await yi.client.org.updateMe({ signature: '联调测试签名' })
  await until('通讯录有变化的通知', () => changed > 0, 20_000) // 服务端 10 秒内的变化合并成一次
  const delta = await jia.client.org.sync(book.version)
  expect(delta.mode).toBe('delta')
  expect(delta.users.map((u) => u.id)).toEqual([ACCOUNTS.yi.id])
  book.apply(delta)
  expect(book.user(ACCOUNTS.yi.id)?.signature).toBe('联调测试签名')
  expect(book.membersOf(DEPTS.one.id)).toHaveLength(3)
})

/** 64 × 64 的纯色 PNG，两张深浅不同。 */
const PNGS = ['3MQREAAAwCIIPZP5ch9ttBANKjCAQCgUAgEAgEAoFAIPgeDNlXwC7W4CWY', '3MQREAAAwCIPsnM5Yh9ttBANKjCAQCgUAgEAgEAoFAIPgeDAQKgLWRjkNP'].map((data) =>
  Buffer.from(`iVBORw0KGgoAAAANSUhEUgAAAEAAAABACAAAAACPAi4CAAAAKklEQVR42u${data}AAAAAElFTkSuQmCC`, 'base64'),
) as [Buffer<ArrayBuffer>, Buffer<ArrayBuffer>]

it('头像：上传后别人在通讯录和会话里都取得到；换了取到新的，删掉后没有', async () => {
  const jia = await (await Terminal.browser()).ready('jia')
  const yi = await (await Terminal.browser()).ready('yi')
  const upload = (png: Buffer<ArrayBuffer>) => yi.client.org.uploadAvatar(new Blob([png], { type: 'image/png' }))
  const book = new OrgBook()
  book.apply(await jia.client.org.sync())
  /** 甲按通讯录里的版本取乙的头像（web/apps/client/src/im/avatar.ts）。 */
  const picture = async (id: number): Promise<Buffer> => {
    const blob = await jia.client.org.avatar(id, book.user(id)?.avatar_ver)
    expect(blob.type).toBe('image/png')
    return Buffer.from(await blob.arrayBuffer())
  }

  let changed = 0
  jia.engine.onOrgChanged(() => (changed += 1))
  const { avatar_ver } = await upload(PNGS[0])
  expect(avatar_ver).toBeGreaterThan(0)
  await until('通讯录有变化的通知', () => changed > 0, 20_000)
  book.apply(await jia.client.org.sync(book.version))
  expect(book.membersOf(DEPTS.one.id).find((u) => u.id === ACCOUNTS.yi.id)?.avatar_ver).toBe(avatar_ver)
  expect((await picture(ACCOUNTS.yi.id)).equals(PNGS[0])).toBe(true)

  // 会话里：单聊的对方、消息的发送者都是按人取同一份
  const conv = await jia.client.convs.direct({ user_id: ACCOUNTS.yi.id })
  await jia.engine.putConversation(conv)
  await jia.engine.openConversation(conv.id)
  const msg = await jia.received(conv.id, await yi.sendText(conv.id, '换了头像'))
  const peer = (await jia.engine.listConversations()).find((c) => c.id === conv.id)?.peer_user
  expect([peer?.id, msg.sender_id]).toEqual([ACCOUNTS.yi.id, ACCOUNTS.yi.id])
  expect((await picture(peer!.id)).equals(PNGS[0])).toBe(true)

  const next = await upload(PNGS[1])
  expect(next.avatar_ver).toBeGreaterThan(avatar_ver)
  book.apply(await jia.client.org.sync(book.version))
  expect(book.user(ACCOUNTS.yi.id)?.avatar_ver).toBe(next.avatar_ver)
  expect((await picture(ACCOUNTS.yi.id)).equals(PNGS[1])).toBe(true)

  await yi.client.org.deleteAvatar()
  book.apply(await jia.client.org.sync(book.version))
  expect(book.user(ACCOUNTS.yi.id)?.avatar_ver ?? 0).toBe(0)
  expect(await failure(jia.client.org.avatar(ACCOUNTS.yi.id))).toMatchObject({ status: 404, code: 'not_found' })
})
