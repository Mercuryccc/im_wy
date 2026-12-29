import { ApiError } from '@im/core'
import type { AdminUser, AdminUserBatchRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { h } from 'vue'
import { RouterView, createMemoryHistory, createRouter } from 'vue-router'
import UsersPage from '../org/UsersPage.vue'
import { DEPTS, byText, click, fill, menuItem, open, pageText, people, reset, settle, shows, user, visible } from './fake'
import { on, sent, signOut } from './fake-client'
import { watchSession } from '../../session'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const li = user({ id: 2, display_name: '李娜', username: 'IT0002', depts: [{ dept_id: 3, title: '副主任', primary: true, sort: 1 }, { dept_id: 4, title: '', primary: false, sort: 1 }] })
const builtin = user({ id: 1, display_name: 'admin', username: 'admin', builtin: true, source: 'builtin', depts: [] })
const left = user({ id: 35, display_name: '陈静', username: 'IT0035', state: 'disabled', disabled_reason: '离职' })
const rows = [user(), li, builtin, left]

const pick = async (name: string, item: string): Promise<void> => {
  ;(await menuItem(`${name}的更多操作`, item)).click()
  await settle()
}
/** 菜单里这几项为什么不能点；能点的是空字符串。 */
async function reasons(name: string, ...items: string[]): Promise<Array<string | null>> {
  const list = []
  for (const i of items) list.push(await menuItem(`${name}的更多操作`, i))
  return list.map((el) => (el.classList.contains('is-disabled') ? el.getAttribute('title') : ''))
}
/** 勾选本页全部人员。 */
async function pickAll(): Promise<void> {
  document.querySelector<HTMLElement>('.el-table__header .el-checkbox input')!.click()
  await settle()
}
const inDialog = (text: string): Promise<void> => click('.el-dialog button, .el-message-box button', text)
/** 在下拉框里选一项。 */
async function choose(label: string, option: string): Promise<void> {
  document.querySelector<HTMLElement>(`.el-dialog [aria-label="${label}"]`)!.click()
  await settle()
  await click('.el-tree-node__content', option)
}

describe('人员的账号操作', () => {
  beforeEach(() => {
    reset()
    on('GET /admin/depts', () => ({ items: DEPTS }))
    people(...rows)
  })

  it('禁用：先说明后果，填原因再确认；没做完时可以接着做', async () => {
    on('POST /admin/users/17/disable', () => ({ user: user({ state: 'disabled', disabled_reason: '离职' }), transferred_groups: 1, untransferred_groups: 0, incomplete: true }))
    on('POST /admin/users/batch', () => ({ items: [{ user_id: 17, ok: true }] }))
    await open(UsersPage)
    await pick('张伟', '禁用账号')
    await shows('文件夹共享删除；恢复账号时，群主、角色和共享都不会恢复')
    await shows('要收回设备的，请先到“登录与终端管控”清除本地数据，再禁用。')
    on('GET /admin/users/17', () => user({ state: 'disabled' }))
    expect(sent('POST /admin/users/17/disable')).toEqual([])
    await fill('例如 离职', ' 离职 ')
    await inDialog('禁用账号')
    expect(sent('POST /admin/users/17/disable')).toEqual([{ reason: '离职' }])
    await shows('没有做完')
    await inDialog('接着做')
    expect(sent('POST /admin/users/batch')).toEqual([{ action: 'disable', user_ids: [17] }])
    await shows('已处理完 1 人')
    expect(sent('GET /admin/users')).toHaveLength(3)
  })

  it('继续处理群和共享：先确认；账号已被别人恢复时不做', async () => {
    on('POST /admin/users/batch', () => ({ items: [{ user_id: 35, ok: false, err: { code: 'conflict', msg: '账号已禁用' } }] }))
    await open(UsersPage)
    await pick('陈静', '继续处理群和共享')
    await shows('账号已经恢复的不处理')
    expect(sent('POST /admin/users/batch')).toEqual([])
    on('GET /admin/users/35', () => ({ ...left, state: 'active' }))
    await inDialog('继续处理')
    await shows('账号已经恢复，没有处理')
    expect(sent('POST /admin/users/batch')).toEqual([])
    on('GET /admin/users/35', () => left)
    await pick('陈静', '继续处理群和共享')
    await inDialog('继续处理')
    expect(sent('POST /admin/users/batch')).toEqual([{ action: 'disable', user_ids: [35] }])
    await shows('没有要补做的')
  })

  it('请求途中：弹窗关不掉，也不能开始别的操作；提示写的是当时那个人', async () => {
    let done: (v: unknown) => void = () => undefined
    on('POST /admin/users/17/disable', () => new Promise((r) => (done = r)))
    await open(UsersPage)
    await pick('张伟', '禁用账号')
    await inDialog('禁用账号')
    expect((byText('.el-dialog button', '取消') as HTMLButtonElement).disabled).toBe(true)
    document.querySelector<HTMLElement>('.el-dialog__headerbtn')!.click()
    await pick('李娜', '重置密码')
    await shows('上一次操作还没有做完')
    expect(byText('.el-dialog button', '取消')).toBeTruthy()
    done({ user: user({ state: 'disabled' }), transferred_groups: 0, untransferred_groups: 0 })
    await shows('已禁用张伟的账号')
  })

  it('批量禁用：跳过不能禁用的人，列出没有成功的原因', async () => {
    on<AdminUserBatchRequest>('POST /admin/users/batch', () => ({ items: [{ user_id: 17, ok: true }, { user_id: 2, ok: false, err: { code: 'last_sysadmin', msg: '至少要保留一名系统管理员' } }] }))
    await open(UsersPage)
    await pickAll()
    await shows('已选 4 人')
    await click('.card-head button', '禁用账号')
    await shows('跳过 2 人：admin（系统内置账号）、陈静（账号已禁用）')
    await inDialog('禁用账号')
    expect(sent('POST /admin/users/batch')).toEqual([{ action: 'disable', user_ids: [17, 2], reason: '' }])
    await shows('已禁用 1 人，1 人没有成功')
    await shows('李娜（IT0002）：至少要保留一名系统管理员')
  })

  it('批量禁用的途中登录失效：结果晚到，登录页上不弹框', async () => {
    let answer = (): void => undefined
    on('POST /admin/users/batch', () => new Promise((resolve) => (answer = () => resolve({ items: [{ user_id: 17, ok: true, incomplete: true }, { user_id: 2, ok: false, err: { code: 'last_sysadmin', msg: '至少要保留一名系统管理员' } }] }))))
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: UsersPage }, { path: '/login', component: { template: '<p>登录页</p>' } }] })
    await router.push('/')
    await open({ render: () => h(RouterView) }, {}, 'sysadmin', [], [router])
    const stop = watchSession(router) // 要在 open 之后：它换了一份登录状态
    await pickAll()
    await click('.card-head button', '禁用账号')
    await inDialog('禁用账号')
    signOut()
    await shows('登录页')
    answer()
    await settle()
    expect([...document.querySelectorAll('.el-message-box')].filter(visible).map((b) => b.textContent)).toEqual([])
    stop()
  })

  it('重置密码：确认后显示一次新密码；恢复账号也要确认', async () => {
    on('POST /admin/users/17/reset-password', () => ({ initial_password: 'Q7#example', must_change_password: true }))
    on('POST /admin/users/2/reset-password', () => ({ initial_password: 'W8#example', must_change_password: true }))
    on('POST /admin/users/35/enable', () => user({ id: 35, state: 'active' }))
    await open(UsersPage)
    await pick('张伟', '重置密码')
    await shows('此人的全部终端立即下线')
    await shows('要收回设备的，请先到“登录与终端管控”清除本地数据，再重置。')
    await inDialog('取消')
    expect(sent('POST /admin/users/17/reset-password')).toEqual([])
    await pick('张伟', '重置密码')
    await inDialog('重置密码')
    expect(byText('code', 'Q7#example')).toBeTruthy()
    // 窗口还没关又重置了一个人：两个密码都在
    await pick('李娜', '重置密码')
    await inDialog('重置密码')
    expect([byText('code', 'Q7#example'), byText('code', 'W8#example'), byText('.el-dialog__title', '初始密码（共 2 人）')]).toHaveLength(3)
    await inDialog('已保存，关闭')
    await pick('陈静', '恢复账号')
    // 不破坏什么，不用红按钮
    await shows('恢复陈静')
    expect(byText('.el-message-box button', '恢复账号').classList.contains('el-button--danger')).toBe(false)
    await inDialog('恢复账号')
    expect(sent('POST /admin/users/35/enable')).toHaveLength(1)
  })

  it('调整部门：默认从当前部门调走，只包含在原部门的人', async () => {
    on('POST /admin/users/batch', () => ({ items: [{ user_id: 2, ok: true }] }))
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await pickAll()
    await click('.card-head button', '调整部门')
    await shows('将调整 1 人：李娜')
    expect((byText('.el-dialog button', '调整部门') as HTMLButtonElement).disabled).toBe(true)
    await choose('选择新部门', '综合办公室')
    await inDialog('调整部门')
    expect(sent('POST /admin/users/batch')).toEqual([{ action: 'move_dept', user_ids: [2], from_dept_id: 3, to_dept_id: 4 }])
  })

  it('部门的最后一位部门管理员被禁用、调走、撤销角色：说明部门群将没有群管理员；还有别人在管就不说', async () => {
    const NOTE = '“信息技术部”的部门群将没有群管理员；如果开着全员禁言，要重新任命部门管理员才能关闭。'
    const admin = { role: 'dept_admin', dept: { id: 3, name: '信息技术部' } }
    const depts = (...ids: number[]) => on('GET /admin/depts', () => ({ items: DEPTS.map((d) => (d.id === 3 ? { ...d, admins: ids.map((id) => ({ id, display_name: '某人' })) } : d)) }))
    const cancel = () => inDialog('取消')
    people({ ...li, roles: [admin] })
    for (const [ids, said] of [[[2], true], [[2, 17], false]] as const) {
      depts(...ids)
      await open(UsersPage)
      const check = () => expect(pageText().includes(NOTE)).toBe(said)
      await pick('李娜', '禁用账号')
      check()
      await cancel()
      await click('.dept', '信息技术部6')
      await pickAll()
      await click('.card-head button', '调整部门')
      check()
      await cancel()
      await pick('李娜', '设置角色')
      expect(pageText()).not.toContain('将没有群管理员')
      await click('.el-dialog .el-checkbox', '部门管理员 · 信息技术部')
      check()
      await cancel()
      document.body.innerHTML = ''
    }
  })

  it('一次禁用部门的全部部门管理员：也要说明；不管部门的人不说', async () => {
    const admin = { role: 'dept_admin', dept: { id: 3, name: '信息技术部' } }
    on('GET /admin/depts', () => ({ items: DEPTS.map((d) => (d.id === 3 ? { ...d, admins: [{ id: 2, display_name: '李娜' }, { id: 17, display_name: '张伟' }] } : d)) }))
    people({ ...li, roles: [admin] }, user({ roles: [admin] }))
    await open(UsersPage)
    await pick('李娜', '禁用账号')
    expect(pageText()).not.toContain('将没有群管理员')
    await inDialog('取消')
    await pickAll()
    await click('.card-head button', '禁用账号')
    await shows('“信息技术部”的部门群将没有群管理员')
  })

  it('调整部门：说明会失去部门管理员角色的人；原部门和新部门不能相同；400 说明原因', async () => {
    people({ ...li, roles: [{ role: 'dept_admin', dept: { id: 3, name: '信息技术部' } }] })
    on('POST /admin/users/batch', () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { to_dept_id: 'not_found' } })
    })
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await pickAll()
    await click('.card-head button', '调整部门')
    await shows('调走后，李娜不再是“信息技术部”的部门管理员')
    await choose('选择新部门', '综合办公室')
    document.querySelector<HTMLElement>('.el-dialog [aria-label="原部门"]')!.click()
    await settle()
    await click('.el-select-dropdown__item', '综合办公室（1 人）')
    expect(pageText()).not.toContain('不再是“信息技术部”')
    expect((byText('.el-dialog button', '调整部门') as HTMLButtonElement).disabled).toBe(true)
    await choose('选择新部门', '信息技术部')
    await inDialog('调整部门')
    await shows('新部门已被删除，请重新选择')
  })

  it('调整部门：列表旧了时先换成最新的让人核对；新部门被删掉就去掉它，重新取部门树', async () => {
    on('POST /admin/users/batch', () => ({ items: [{ user_id: 2, ok: true }] }))
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await pickAll()
    await click('.card-head button', '调整部门')
    await choose('选择新部门', '运维组')
    people(...rows.map((u) => (u.id === 2 ? { ...li, roles: [{ role: 'dept_admin', dept: { id: 3, name: '信息技术部' } }] } : u)))
    await inDialog('调整部门')
    await shows('有人的部门或角色刚被别人改过')
    await shows('调走后，李娜不再是“信息技术部”的部门管理员')
    expect(sent('POST /admin/users/batch')).toEqual([])
    on('POST /admin/users/batch', () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { to_dept_id: 'not_found' } })
    })
    on('GET /admin/depts', () => ({ items: DEPTS.filter((d) => d.id !== 32) }))
    await inDialog('调整部门')
    await shows('新部门已被删除，请重新选择')
    expect((byText('.el-dialog button', '调整部门') as HTMLButtonElement).disabled).toBe(true)
    // 已经被别人调走的，不能算“已调到”
    await choose('选择新部门', '网络与安全组')
    people(...rows.map((u) => (u.id === 2 ? { ...li, depts: li.depts.slice(1) } : u)))
    await inDialog('调整部门')
    await shows('从')
    expect(sent('POST /admin/users/batch')).toHaveLength(1)
  })

  it('调整部门：选中的人都已被别人调走，不会从新部门再调走；兼任的人被移出原部门也一样', async () => {
    on('POST /admin/users/batch', () => ({ items: [{ user_id: 17, ok: true }] }))
    await open(UsersPage)
    const only = async (name: string, now: AdminUser): Promise<void> => {
      people(...rows)
      await click('.dept', '信息技术部6')
      const row = [...document.querySelectorAll('.el-table__row')].find((r) => r.textContent!.includes(name))!
      row.querySelector<HTMLElement>('.el-checkbox input')!.click()
      await settle()
      await click('.card-head button', '调整部门')
      await choose('选择新部门', '综合办公室')
      people(...rows.map((u) => (u.id === now.id ? now : u)))
      await inDialog('调整部门')
      await shows('有人的部门或角色刚被别人改过')
      expect(sent('POST /admin/users/batch')).toEqual([])
      await inDialog('取消')
    }
    await only('张伟', user({ depts: [{ dept_id: 32, title: '', primary: true, sort: 1 }] }))
    await only('李娜', { ...li, depts: li.depts.slice(1) })
  })

  it('失败后重新取列表：恢复账号时别人已经恢复过；被限流时不再多发请求', async () => {
    on('POST /admin/users/35/enable', () => {
      throw new ApiError(409, 'conflict', '账号不是禁用状态')
    })
    await open(UsersPage)
    people({ ...left, state: 'active' })
    await pick('陈静', '恢复账号')
    await inDialog('恢复账号')
    await shows('账号不是禁用状态')
    expect(pageText()).not.toContain('已禁用 · 离职')
    on('POST /admin/users/35/reset-password', () => {
      throw new ApiError(429, 'rate_limited', '操作太频繁，请稍后再试')
    })
    await pick('陈静', '重置密码')
    await inDialog('重置密码')
    expect(sent('GET /admin/users')).toHaveLength(2)
  })

  it('设置角色：部门变了也换成最新的，不提交', async () => {
    await open(UsersPage)
    await pick('李娜', '设置角色')
    people(...rows.map((u) => (u.id === 2 ? { ...li, depts: [{ dept_id: 32, title: '组长', primary: true, sort: 1 }] } : u)))
    await click('.el-dialog .el-checkbox', '部门管理员 · 信息技术部')
    await inDialog('保存')
    await shows('部门管理员 · 信息技术部 / 运维组')
    expect(sent('PUT /admin/users/2/roles')).toEqual([])
    expect(sent('GET /admin/users')).toHaveLength(2)
  })

  it('重置途中、密码还没保存时离开页面：先问，取消就留下', async () => {
    let done: (v: unknown) => void = () => undefined
    on('POST /admin/users/17/reset-password', () => new Promise((r) => (done = r)))
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: UsersPage }, { path: '/other', component: { template: '<p>别的页面</p>' } }] })
    await router.push('/')
    await open({ render: () => h(RouterView) }, {}, 'sysadmin', [], [router])
    await pick('张伟', '重置密码')
    await inDialog('重置密码')
    const leaving = router.push('/other')
    // 浏览器后退时地址先变：询问不能跟着关掉
    await settle()
    window.dispatchEvent(new Event('hashchange'))
    await shows('初始密码还没有保存，离开这个页面？')
    await click('.el-message-box button', '取消')
    await leaving
    done({ initial_password: 'Q7#example', must_change_password: true })
    await settle()
    expect(byText('code', 'Q7#example')).toBeTruthy()
    const unload = new Event('beforeunload', { cancelable: true })
    window.dispatchEvent(unload)
    expect(unload.defaultPrevented).toBe(true)
    await inDialog('已保存，关闭')
    await router.push('/other')
    await shows('别的页面')
    const after = new Event('beforeunload', { cancelable: true })
    window.dispatchEvent(after)
    expect(after.defaultPrevented).toBe(false)
  })

  it('部门管理员调整部门：不会把自己从所管部门调走', async () => {
    const self = user({ id: 9, display_name: '王强', depts: [{ dept_id: 3, title: '科长', primary: true, sort: 1 }], roles: [{ role: 'dept_admin', dept: { id: 3, name: '信息技术部' } }] })
    people(self, { ...li, depts: li.depts.slice(0, 1) })
    on('POST /admin/users/batch', () => ({ items: [{ user_id: 2, ok: true }] }))
    await open(UsersPage, {}, 'dept_admin', [3])
    await pickAll()
    await click('.card-head button', '调整部门')
    await shows('跳过 1 人：王强（自己，调走后会失去管理权限）')
    await choose('选择新部门', '运维组')
    await inDialog('调整部门')
    expect(sent('POST /admin/users/batch')).toEqual([{ action: 'move_dept', user_ids: [2], from_dept_id: 3, to_dept_id: 32 }])
  })

  it('部门管理员调整部门：人已被别人调出管理范围，看不到了，不提交', async () => {
    people({ ...li, depts: li.depts.slice(0, 1) })
    await open(UsersPage, {}, 'dept_admin', [3])
    await pickAll()
    await click('.card-head button', '调整部门')
    await choose('选择新部门', '运维组')
    on('GET /admin/users/2', () => {
      throw new ApiError(403, 'forbidden', '没有权限')
    })
    await inDialog('调整部门')
    await shows('有人的部门或角色刚被别人改过')
    expect(sent('POST /admin/users/batch')).toEqual([])
  })

  it('设置角色：别人刚改过角色时换成最新的，不会盖掉', async () => {
    on('PUT /admin/users/2/roles', () => li)
    await open(UsersPage)
    await pick('李娜', '设置角色')
    on('GET /admin/users/2', () => ({ ...li, roles: [{ role: 'dept_admin', dept: { id: 4, name: '综合办公室' } }] }))
    await click('.el-dialog .el-checkbox', '部门管理员 · 信息技术部')
    await inDialog('保存')
    await shows('此人的部门或角色刚被别人改过')
    expect(sent('PUT /admin/users/2/roles')).toEqual([])
    await click('.el-dialog .el-checkbox', '部门管理员 · 信息技术部')
    await inDialog('保存')
    expect(sent('PUT /admin/users/2/roles')).toEqual([{ roles: [{ role: 'dept_admin', dept_id: 4 }, { role: 'dept_admin', dept_id: 3 }] }])
  })

  it('设置角色：部门管理员只能选本人所在的部门，设系统管理员要再确认', async () => {
    on('PUT /admin/users/2/roles', () => li)
    await open(UsersPage)
    await pick('李娜', '设置角色')
    await shows('部门管理员 · 综合办公室')
    await click('.el-dialog .el-checkbox', '部门管理员 · 信息技术部')
    await inDialog('保存')
    expect(sent('PUT /admin/users/2/roles')).toEqual([{ roles: [{ role: 'dept_admin', dept_id: 3 }] }])
    await pick('李娜', '设置角色')
    await click('.el-dialog .el-checkbox', '系统管理员')
    await inDialog('保存')
    await shows('把李娜（IT0002）设为系统管理员？')
    expect(document.querySelector('.el-message-box__title')!.textContent).toBe('设为系统管理员')
    expect(sent('PUT /admin/users/2/roles')).toHaveLength(1)
    await inDialog('设为系统管理员')
    expect(sent('PUT /admin/users/2/roles').at(-1)).toEqual({ roles: [{ role: 'sysadmin' }] })
  })

  it('撤销系统管理员：标题写的是撤销', async () => {
    people(user({ id: 2, display_name: '李娜', username: 'IT0002', roles: [{ role: 'sysadmin' }] }))
    await open(UsersPage)
    await pick('李娜', '设置角色')
    await click('.el-dialog .el-checkbox', '系统管理员')
    await inDialog('保存')
    await shows('撤销李娜（IT0002）的系统管理员？')
    expect(document.querySelector('.el-message-box__title')!.textContent).toBe('撤销系统管理员')
  })

  it('锁定的账号可以解锁；自己和内置账号不能禁用', async () => {
    people(user({ state: 'locked' }), user({ id: 9, display_name: '王强' }), builtin)
    on('POST /admin/users/17/unlock', () => undefined)
    await open(UsersPage)
    await pick('张伟', '解除锁定')
    expect(sent('POST /admin/users/17/unlock')).toHaveLength(1)
    expect(await reasons('王强', '重置密码', '设置角色', '禁用账号')).toEqual(['自己', '', '自己'])
    expect(await reasons('admin', '重置密码', '设置角色', '禁用账号')).toEqual(['系统内置账号', '系统内置账号', '系统内置账号'])
  })

  it('导出：按当前筛选条件，或只导出选中的人', async () => {
    URL.createObjectURL ??= () => 'blob:test'
    on('POST /admin/users/export', () => undefined)
    await open(UsersPage)
    await fill('姓名、工号、手机号', '张')
    await click('button', '导出')
    expect(sent('POST /admin/users/export').at(-1)).toEqual({ q: '张' })
    await pickAll()
    await click('button', '导出所选')
    expect(sent('POST /admin/users/export').at(-1)).toEqual({ user_ids: [17, 2, 1, 35] })
  })

  it('部门管理员：没有设置角色和解锁；不能动系统管理员和主部门在外面的人', async () => {
    const boss = user({ id: 5, display_name: '赵磊', roles: [{ role: 'sysadmin' }] })
    const guest = user({ id: 6, display_name: '刘芳', depts: [{ dept_id: 4, title: '主任', primary: true, sort: 1 }, { dept_id: 33, title: '', primary: false, sort: 1 }] })
    const wider = user({ id: 7, display_name: '孙强', roles: [{ role: 'dept_admin', dept: { id: 4, name: '综合办公室' } }] })
    people(user({ state: 'locked' }), boss, guest, wider)
    await open(UsersPage, {}, 'dept_admin', [3])
    await menuItem('张伟的更多操作', '重置密码')
    for (const name of ['设置角色', '解除锁定']) expect(() => byText('.el-dropdown-menu__item', name)).toThrow()
    expect(await reasons('赵磊', '禁用账号')).toEqual(['系统管理员'])
    expect(await reasons('刘芳', '禁用账号')).toEqual(['主部门不在你的管理范围内'])
    expect(await reasons('孙强', '重置密码', '禁用账号')).toEqual(['还管理你管理范围外的部门，要由系统管理员重置', ''])
    // 清除本地数据只有系统管理员能做
    await pick('孙强', '禁用账号')
    await shows('要收回设备的，请先联系系统管理员清除本地数据，再禁用。')
    await inDialog('取消')
    await pick('张伟', '重置密码')
    await shows('要收回设备的，请先联系系统管理员清除本地数据，再重置。')
  })

  it('抽屉里的账号状态：关掉开关也走同一个确认，内置账号没有开关', async () => {
    on('POST /admin/users/2/disable', () => ({ user: { ...li, state: 'disabled' }, transferred_groups: 0, untransferred_groups: 2 }))
    people(li)
    await open(UsersPage)
    await click('button', '编辑')
    await shows('启用后可以登录桌面端、手机 App 和网页。')
    document.querySelector<HTMLElement>('.el-drawer .el-switch')!.click()
    await settle()
    await inDialog('禁用账号')
    await shows('2 个群里没有别人能接手，没有转交')
    await shows('禁用后不能登录，历史消息保留。')
    people(builtin)
    await open(UsersPage)
    await click('button', '编辑')
    await shows('始终启用')
    expect(document.querySelector('.el-drawer .el-switch')).toBeNull()
    expect(pageText()).not.toContain('启用后可以登录')
  })
})
