import { expect, it } from 'vitest'
import { OrgBook } from '../src/index'
import { ACCOUNTS, DEPTS, Terminal, until } from './harness'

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
