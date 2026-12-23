import type { AdminUserBatchRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import UsersPage from '../org/UsersPage.vue'
import { DEPTS, byText, click, fill, menuItem, open, pageText, reset, settle, shows, user } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const li = user({ id: 2, display_name: '李娜', username: 'IT0002', depts: [{ dept_id: 3, title: '副主任', primary: true, sort: 1 }, { dept_id: 4, title: '', primary: false, sort: 1 }] })
const builtin = user({ id: 1, display_name: 'admin', username: 'admin', builtin: true, source: 'builtin', depts: [{ dept_id: 3, primary: true, sort: 1 }] })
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
    on('GET /admin/users', () => ({ items: rows, total: rows.length }))
  })

  it('禁用：先说明后果，填原因再确认；没做完时可以接着做', async () => {
    on('POST /admin/users/17/disable', () => ({ user: user({ state: 'disabled', disabled_reason: '离职' }), transferred_groups: 1, untransferred_groups: 0, incomplete: true }))
    on('POST /admin/users/batch', () => ({ items: [{ user_id: 17, ok: true }] }))
    await open(UsersPage)
    await pick('张伟', '禁用账号')
    await shows('自动转交给群内其他管理员')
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

  it('重置密码：确认后显示一次新密码；恢复账号也要确认', async () => {
    on('POST /admin/users/17/reset-password', () => ({ initial_password: 'Q7#example', must_change_password: true }))
    on('POST /admin/users/35/enable', () => user({ id: 35, state: 'active' }))
    await open(UsersPage)
    await pick('张伟', '重置密码')
    await shows('全部终端立即下线')
    await inDialog('取消')
    expect(sent('POST /admin/users/17/reset-password')).toEqual([])
    await pick('张伟', '重置密码')
    await inDialog('重置密码')
    expect(byText('code', 'Q7#example')).toBeTruthy()
    await inDialog('已保存，关闭')
    await pick('陈静', '恢复账号')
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
    expect(sent('PUT /admin/users/2/roles')).toHaveLength(1)
    await inDialog('设为系统管理员')
    expect(sent('PUT /admin/users/2/roles').at(-1)).toEqual({ roles: [{ role: 'sysadmin' }] })
  })

  it('锁定的账号可以解锁；自己和内置账号不能禁用', async () => {
    on('GET /admin/users', () => ({ items: [user({ state: 'locked' }), user({ id: 9, display_name: '王强' }), builtin], total: 3 }))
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
    expect(sent('POST /admin/users/export').at(-1)).toMatchObject({ dept_id: 1, q: '张' })
    await pickAll()
    await click('button', '导出所选')
    expect(sent('POST /admin/users/export').at(-1)).toEqual({ user_ids: [17, 2, 1, 35] })
  })

  it('部门管理员：没有设置角色和解锁；不能动系统管理员和主部门在外面的人', async () => {
    const boss = user({ id: 5, display_name: '赵磊', roles: [{ role: 'sysadmin' }] })
    const guest = user({ id: 6, display_name: '刘芳', depts: [{ dept_id: 4, title: '主任', primary: true, sort: 1 }, { dept_id: 33, title: '', primary: false, sort: 1 }] })
    on('GET /admin/users', () => ({ items: [user({ state: 'locked' }), boss, guest], total: 3 }))
    await open(UsersPage, {}, 'dept_admin', [3])
    await menuItem('张伟的更多操作', '重置密码')
    for (const name of ['设置角色', '解除锁定']) expect(() => byText('.el-dropdown-menu__item', name)).toThrow()
    expect(await reasons('赵磊', '禁用账号')).toEqual(['系统管理员'])
    expect(await reasons('刘芳', '禁用账号')).toEqual(['主部门不在你的管理范围内'])
  })

  it('抽屉里的账号状态：关掉开关也走同一个确认，内置账号没有开关', async () => {
    on('POST /admin/users/2/disable', () => ({ user: { ...li, state: 'disabled' }, transferred_groups: 0, untransferred_groups: 2 }))
    on('GET /admin/users', () => ({ items: [li], total: 1 }))
    await open(UsersPage)
    await click('button', '编辑')
    await shows('启用后可以登录桌面端、手机 App 和网页。')
    document.querySelector<HTMLElement>('.el-drawer .el-switch')!.click()
    await settle()
    await inDialog('禁用账号')
    await shows('2 个群里没有别人能接手，没有转交')
    await shows('禁用后不能登录，历史消息保留。')
    on('GET /admin/users', () => ({ items: [builtin], total: 1 }))
    await open(UsersPage)
    await click('button', '编辑')
    await shows('始终启用')
    expect(document.querySelector('.el-drawer .el-switch')).toBeNull()
    expect(pageText()).not.toContain('启用后可以登录')
  })
})
