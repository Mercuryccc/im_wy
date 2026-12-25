/**
 * 后台主流程联调：人员、部门、应用、群机器人。后台用管理后台自己的接口方法，只把它的 rest 换成甲（系统管理员）这个终端的；
 * 看结果的是普通用户的终端。接入系统和脚本不是本项目的程序，按 docs/api/open.md、hooks.md 直接发请求。
 */
import { createHmac } from 'node:crypto'
import { afterAll, beforeAll, describe, expect, inject, it, vi } from 'vitest'
import type { AdminUser, OpenAppCreateResponse } from '@im/protocol'
import * as open from '../../../apps/admin/src/api/open'
import * as org from '../../../apps/admin/src/api/org'
import * as settings from '../../../apps/admin/src/api/settings'
import { OrgBook, type RestClient } from '../src/index'
import { randomPassword } from './accounts'
import { ACCOUNTS, DEPTS, failure, Terminal, until } from './harness'

const http = vi.hoisted(() => ({ rest: undefined as unknown }))
vi.mock('../../../apps/admin/src/api/http', () => ({
  get rest() {
    return http.rest as RestClient
  },
}))

let jia: Terminal
let yi: Terminal
let bing: Terminal
/** 乙的通讯录：和应用一样，收到变化通知就取回变化的部分。 */
const book = new OrgBook()
beforeAll(async () => {
  jia = await (await Terminal.browser()).ready('jia')
  yi = await (await Terminal.browser()).ready('yi')
  bing = await (await Terminal.browser()).ready('bing')
  http.rest = jia.client.rest
  book.apply(await yi.client.org.sync())
  yi.engine.onOrgChanged(async () => book.apply(await yi.client.org.sync(book.version)))
})
afterAll(async () => {
  for (const t of [jia, yi, bing]) await t?.close()
})

/** 服务端把 10 秒内的组织变化合并，窗口结束才通知：每等一次约 10 秒，能一起看的放在一起等。 */
const seen = (what: string, check: () => unknown) => until(`乙的通讯录：${what}`, check, 20_000)
const names = (deptId: number) => book.membersOf(deptId).map((u) => u.display_name)

/** 接入系统、脚本发请求：不经过客户端，返回状态码和响应体。 */
async function post(url: string, body: unknown, token?: string): Promise<{ status: number; body: Record<string, unknown> }> {
  const res = await fetch(new URL(url, `http://127.0.0.1:${inject('serverPort')}`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...(token && { Authorization: `Bearer ${token}` }) },
    body: JSON.stringify(body),
  })
  return { status: res.status, body: (await res.json()) as Record<string, unknown> }
}

describe('人员和部门', () => {
  const NO = 'TEST007'
  const NAME = '测试庚'
  const password = randomPassword()
  let geng: AdminUser
  let dept = 0

  it('普通用户调后台接口被拒绝', async () => {
    http.rest = yi.client.rest
    try {
      expect(await failure(org.listUsers({}))).toMatchObject({ status: 403, code: 'forbidden' })
      expect(await failure(open.listApps())).toMatchObject({ status: 403, code: 'forbidden' })
    } finally {
      http.rest = jia.client.rest
    }
  })

  it('新建部门和人员：同事的通讯录里出现；本人用初始密码登录要先改密，改完变成已启用', async () => {
    dept = (await org.createDept({ parent_id: DEPTS.root.id, name: '联调三部' })).id
    const body = { display_name: NAME, employee_no: NO, phone: '10000000007', depts: [{ dept_id: dept, title: '测试员', primary: true, sort: 0 }] }
    const { user, initial_password } = await org.createUser(body)
    geng = user
    expect(user).toMatchObject({ display_name: NAME, username: NO, state: 'not_activated', source: 'manual', depts: [{ dept_id: dept, primary: true }] })
    expect(await failure(org.createUser({ ...body, phone: '10000000008' }))).toMatchObject({ status: 409, code: 'username_taken' })
    expect(await failure(org.createUser({ ...body, employee_no: 'TEST008' }))).toMatchObject({ status: 409, code: 'conflict', details: { field: 'phone' } })

    await seen('新部门和新人员', () => names(dept).length > 0)
    expect(book.dept(dept)).toMatchObject({ name: '联调三部', parent_id: DEPTS.root.id })
    expect(names(dept)).toEqual([NAME])

    const t = await Terminal.browser()
    expect(await t.login({ no: NO }, initial_password)).toBe('must-change-password')
    await t.client.changePassword(initial_password, password)
    await t.online()
    expect((await t.client.org.me()).depts).toMatchObject([{ dept_id: dept, title: '测试员' }])
    expect((await org.getUser(geng.id)).state).toBe('active')
    expect((await org.listUsers({ q: NO })).items.map((u) => u.id)).toEqual([geng.id])
    await t.close()
  })

  it('修改部门：改名、把人调走，同事的通讯录跟着变；还有人的部门删不掉，空了才能删', async () => {
    await org.updateDept(dept, { name: '联调四部' })
    expect(await failure(org.deleteDept(dept))).toMatchObject({ status: 409, code: 'dept_not_empty', details: { members: 1 } })
    // 没有人的部门同事看不到，所以先留一个兼任，核对改名和新的归属
    const main = { dept_id: DEPTS.two.id, title: '测试组长', primary: true, sort: 0 }
    const both = await org.updateUser(geng.id, { depts: [{ dept_id: dept, title: '测试员', primary: false, sort: 0 }, main] })
    expect(both.depts).toMatchObject([{ dept_id: DEPTS.two.id, title: '测试组长', primary: true }, { dept_id: dept }])
    expect(both.depts[1]!.primary ?? false).toBe(false) // 不是主部门时响应里没有这个字段
    await seen('部门改名、人调到测试二部', () => book.dept(dept)?.name === '联调四部' && names(DEPTS.two.id).includes(NAME))
    expect(names(DEPTS.two.id)).toEqual([ACCOUNTS.bing.name, ACCOUNTS.locked.name, NAME]) // 没填排序的排在最后
    expect(names(dept)).toEqual([NAME])

    await org.updateUser(geng.id, { depts: [main] })
    await org.deleteDept(dept) // 同事那边在下一条用例里核对
    expect((await org.listDepts()).map((d) => d.id).sort()).toEqual([DEPTS.root.id, DEPTS.one.id, DEPTS.two.id])
  })

  it('停用人员：两个终端都立刻下线并说明原因，不能再登录、不能恢复登录；同事看到已停用，单聊不能再发；恢复后原密码能登录', async () => {
    const web = await (await Terminal.browser()).ready({ no: NO }, password)
    const app = await (await Terminal.desktop()).ready({ no: NO }, password)
    const { id: conv } = await yi.client.convs.direct({ user_id: geng.id })
    const hello = await yi.sendText(conv, '停用之前')
    for (const t of [web, app]) await t.received(conv, hello)
    const cookies = web.profile.copy() // 下线时客户端会清掉登录信息：留一份，验证令牌在服务端也失效了

    expect(await failure(org.disableUser(ACCOUNTS.jia.id, ''))).toMatchObject({ status: 409, code: 'last_sysadmin' }) // 唯一的系统管理员，包括自己
    expect((await org.disableUser(geng.id, '离职')).user).toMatchObject({ id: geng.id, state: 'disabled', disabled_reason: '离职' })
    for (const t of [web, app]) {
      await until('被强制下线', () => t.kicked.length > 0)
      expect(t.kicked).toEqual([expect.objectContaining({ code: 'account_disabled' })])
      expect(t.client.state).toBe('anonymous')
      expect(t.client.user).toBeUndefined()
    }
    const again = await Terminal.browser()
    expect(await failure(again.login({ no: NO }, password))).toMatchObject({ status: 403, code: 'account_disabled' })
    expect(await (await Terminal.browser(cookies)).loadSession()).toBe('anonymous')

    await seen('已停用', () => book.user(geng.id)?.disabled)
    expect(book.childrenOf(DEPTS.root.id).map((d) => d.id)).toEqual([DEPTS.one.id, DEPTS.two.id]) // 上一条删除的部门也没有了
    expect(names(DEPTS.two.id)).toEqual([ACCOUNTS.bing.name, ACCOUNTS.locked.name])
    expect((await yi.client.convs.get(conv)).readonly_reason).toBe('peer_disabled')
    const late = await yi.sendText(conv, '停用之后')
    const failed = await until('发送失败', async () => (await yi.messages(conv)).find((m) => m.id === late && m.local?.status === 'failed'))
    expect(failed.seq).toBeUndefined()

    expect((await org.enableUser(geng.id)).state).toBe('active')
    expect(await again.login({ no: NO }, password)).toBe('ok')
    await again.online()
    await org.disableUser(geng.id, '') // 别的用例按固定的几个人核对通讯录
    await until('再次下线', () => again.kicked.length > 0)
  })
})

describe('应用', () => {
  it('登记应用：密钥只给一次；接入系统凭它发消息给范围内的人和选定的群，范围外的拒绝；停用后立刻不能发', async () => {
    const group = await yi.client.convs.createGroup({ name: '联调应用群', user_ids: [ACCOUNTS.bing.id] })
    expect((await open.searchGroups('联调应用群')).map((g) => g.id)).toEqual([group.id])
    const req = {
      name: '联调巡检',
      desc: '巡检结果',
      scopes: ['msg:send'],
      visible_scope: { all: false, dept_ids: [DEPTS.one.id], user_ids: [] },
      group_ids: [group.id],
      ip_allowlist: ['127.0.0.1'],
    }
    expect(await failure(open.createApp({ ...req, ip_allowlist: [] }))).toMatchObject({ code: 'invalid_request', details: { fields: { ip_allowlist: 'required' } } })
    const { app, app_secret }: OpenAppCreateResponse = await open.createApp(req)
    expect(app).toMatchObject({ name: '联调巡检', status: 'active', kinds: ['server'], groups: [{ id: group.id, name: '联调应用群' }], secret_last4: app_secret.slice(-4) })
    expect(JSON.stringify(await open.getApp(app.id))).not.toContain(app_secret)
    expect((await open.listApps()).map((a) => a.id)).toContain(app.id)
    expect(await failure(open.createApp(req))).toMatchObject({ status: 409, code: 'conflict' })

    const auth = (secret: string) => post('/open/v1/auth/token', { app_id: app.app_id, app_secret: secret })
    expect(await auth(`${app_secret}x`)).toMatchObject({ status: 401, body: { code: 'invalid_credentials' } })
    const token = String((await auth(app_secret)).body.access_token)
    const send = (request_id: string, type: string, id: number, kind: string, content: unknown, by = token) =>
      post('/open/v1/messages', { request_id, to: { type, id }, kind, content }, by)

    const one = await send('itest-1', 'user', ACCOUNTS.yi.id, 'text', { text: '备份完成' })
    expect(one).toMatchObject({ status: 201, body: { duplicate: false } })
    const toYi = await yi.received(Number(one.body.conv_id), String(one.body.message_id))
    expect(toYi).toMatchObject({ sender_kind: 'app', sender_id: app.id, content: { text: '备份完成' } })
    expect(await yi.client.convs.get(toYi.conv_id)).toMatchObject({ type: 'app', peer_app_id: app.id, readonly_reason: 'app_notice' })
    expect(await send('itest-1', 'user', ACCOUNTS.yi.id, 'text', { text: '备份完成' })).toMatchObject({ status: 200, body: { duplicate: true, message_id: toYi.id } })

    const card = { title: '磁盘使用率超过 90%', status: { text: '严重', tone: 'bad' }, fields: [{ label: '主机', value: 'db-01' }], buttons: [] }
    const two = await send('itest-2', 'group', group.id, 'card', card)
    expect((await bing.received(group.id, String(two.body.message_id))).content).toMatchObject({ title: card.title, status: card.status, fields: card.fields })
    expect((await bing.client.apps.lookup([app.id], [])).apps).toMatchObject([{ id: app.id, name: '联调巡检', status: 'active' }])
    // 丙在选定的群里，但不在可见范围内
    expect(await send('itest-3', 'user', ACCOUNTS.bing.id, 'text', { text: '发不到' })).toMatchObject({ status: 403, body: { code: 'receiver_not_allowed' } })

    expect((await open.updateApp(app.id, { group_ids: [] })).groups).toEqual([])
    expect(await send('itest-4', 'group', group.id, 'text', { text: '群去掉了' })).toMatchObject({ status: 403, body: { code: 'receiver_not_allowed' } })

    expect((await open.switchApp(app.id, false)).status).toBe('disabled')
    expect(await send('itest-5', 'user', ACCOUNTS.yi.id, 'text', { text: '停用了' })).toMatchObject({ status: 403, body: { code: 'app_disabled' } })
    expect(await auth(app_secret)).toMatchObject({ status: 403, body: { code: 'app_disabled' } })
    expect((await yi.client.apps.lookup([app.id], [])).apps[0]?.status).toBe('disabled')
  })
})

describe('群机器人', () => {
  it('群主添加机器人，脚本带签名往群里发消息并提醒人；停用、全局关闭、重置地址、删除后都发不出', async () => {
    const group = await yi.client.convs.createGroup({ name: '联调告警群', user_ids: [ACCOUNTS.jia.id, ACCOUNTS.bing.id] })
    const form = { name: '告警机器人', desc: '巡检脚本', format: 'native', sign_enabled: true }
    expect(await failure(bing.client.convs.addRobot(group.id, form))).toMatchObject({ status: 403, code: 'forbidden' })
    const { robot, credentials } = await yi.client.convs.addRobot(group.id, form)
    const listed = await bing.client.convs.robots(group.id)
    expect(listed).toMatchObject({ can_manage: false, items: [{ id: robot.id, name: '告警机器人', status: 'active' }] })
    expect(JSON.stringify(listed)).not.toContain(credentials.sign_secret)

    let url = credentials.webhook_url!
    const push = (text: string, secret = credentials.sign_secret!) => {
      const ts = String(Date.now())
      const sign = createHmac('sha256', secret).update(`${ts}\n${secret}`).digest('base64')
      return post(`${url}?timestamp=${ts}&sign=${encodeURIComponent(sign)}`, { kind: 'text', content: { text }, mention_employee_nos: [ACCOUNTS.bing.username, 'TEST999'] })
    }
    const refused = (status: number, code: string) => ({ status, body: { errcode: status, code } })

    const sent = await push('磁盘使用率超过 90%')
    expect(sent).toMatchObject({ status: 200, body: { errcode: 0, errmsg: 'ok' } })
    for (const t of [jia, yi, bing]) {
      expect(await t.received(group.id, String(sent.body.message_id))).toMatchObject({
        sender_kind: 'robot',
        sender_id: robot.id,
        content: { text: '磁盘使用率超过 90%', mentions: [ACCOUNTS.bing.id] }, // 对不上的工号忽略
      })
    }
    const { seq } = await bing.received(group.id, String(sent.body.message_id))
    expect((await bing.engine.getConversation(group.id))?.mention_seq).toBe(seq)
    expect((await yi.engine.getConversation(group.id))?.mention_seq ?? 0).toBe(0)
    expect((await bing.client.apps.lookup([], [robot.id])).robots).toMatchObject([{ id: robot.id, name: '告警机器人', desc: '巡检脚本' }])

    expect(await push('签名不对', 'SEC0')).toMatchObject(refused(401, 'robot_sign_invalid'))
    expect(await post(url, { kind: 'text', content: { text: '没有签名' } })).toMatchObject(refused(401, 'robot_sign_invalid'))

    // 系统管理员停用的，群主不能自己启用
    expect((await open.listRobots()).items.map((r) => r.robot.id)).toContain(robot.id)
    expect(await open.switchRobot(robot.id, false)).toMatchObject({ status: 'disabled', disabled_by_admin: true })
    expect(await push('停用了')).toMatchObject(refused(403, 'robot_disabled'))
    expect(await failure(yi.client.convs.enableRobot(group.id, robot.id, true))).toMatchObject({ status: 403, code: 'robot_disabled_by_admin' })
    expect((await open.switchRobot(robot.id, true)).status).toBe('active')

    const settings = await open.getRobotSettings()
    await open.putRobotSettings({ ...settings, enabled: false })
    try {
      expect(await push('全局关闭')).toMatchObject(refused(403, 'feature_disabled'))
      expect((await yi.client.convs.robots(group.id)).blocked_reason).toBe('feature_disabled')
    } finally {
      await open.putRobotSettings(settings)
    }

    const old = url
    url = (await yi.client.convs.resetRobotKey(group.id, robot.id)).webhook_url!
    const after = await push('换了地址')
    expect(after.status).toBe(200)
    await bing.received(group.id, String(after.body.message_id))
    const current = url
    url = old
    expect(await push('旧地址')).toMatchObject(refused(404, 'not_found'))
    url = current
    await yi.client.convs.removeRobot(group.id, robot.id)
    expect(await push('删除了')).toMatchObject(refused(404, 'not_found'))

    // 被拒绝的一条都没进群
    const texts = (await bing.messages(group.id)).filter((m) => m.sender_kind === 'robot').map((m) => (m.content as { text: string }).text)
    expect(texts).toEqual(['磁盘使用率超过 90%', '换了地址'])
  })
})

describe('撤回时限', () => {
  it('后台改了：在线的终端马上收到新值，之后登录的一开始就是新值', async () => {
    const minutes = (t: Terminal) => {
      const seen: number[] = []
      t.client.onRecallWindow((ms) => seen.push(ms / 60_000))
      return seen
    }
    const online = [minutes(yi), minutes(bing)]
    const { settings: before } = await settings.getMessages()
    expect(online).toEqual([[before.recall_window / 60], [before.recall_window / 60]])
    await settings.putMessages({ ...before, recall_window: 5400 })
    const later = await Terminal.browser() // 同类终端只能登录一台：原来的丙会下线，所以这一组放在最后
    try {
      for (const seen of online) await until('收到新的撤回时限', () => seen.at(-1) === 90)
      await later.ready('bing')
      expect(minutes(later)).toEqual([90])
    } finally {
      await later.close()
      await settings.putMessages(before)
    }
    await until('收到改回去的', () => online[0]!.at(-1) === before.recall_window / 60)
  })
})
