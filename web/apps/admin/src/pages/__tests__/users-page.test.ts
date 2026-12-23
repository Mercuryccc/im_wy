import { ApiError } from '@im/core'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import UsersPage from '../org/UsersPage.vue'
import { DEPTS, byText, click, fill, open, pageText, reset, shows, user } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const input = (placeholder: string): HTMLInputElement => [...document.querySelectorAll<HTMLInputElement>('.el-drawer input')].find((i) => i.placeholder === placeholder)!

describe('人员与部门页面', () => {
  beforeEach(() => {
    reset()
    on('GET /admin/depts', () => ({ items: DEPTS }))
    on('GET /admin/users', () => ({ items: [user()], total: 1 }))
  })

  it('系统管理员从“本单位”看起；编辑只提交改过的字段，保存后重新取列表', async () => {
    on('PATCH /admin/users/17', (body) => user(body as object))
    await open(UsersPage)
    expect(sent('GET /admin/users')).toMatchObject([{ dept_id: 1 }])
    await click('button', '编辑')
    await shows('登录账号 IT0012 · Excel 导入')
    await fill('11 位手机号', '139')
    await click('button', '保存')
    await shows('手机号是 11 位数字')
    expect(sent('PATCH /admin/users/17')).toEqual([])
    await fill('11 位手机号', '13900000001')
    await click('button', '保存')
    expect(sent('PATCH /admin/users/17')).toEqual([{ phone: '13900000001' }])
    expect(sent('GET /admin/users')).toHaveLength(2)
  })

  it('新建：建在选中的部门，重复的工号显示在工号下面，成功后显示一次初始密码', async () => {
    on('POST /admin/users', () => {
      throw new ApiError(409, 'username_taken', '工号已被占用')
    })
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await click('button', '新建人员')
    await fill('请输入姓名', '唐亮')
    await fill('例如 IT0046', 'IT0041')
    await fill('11 位手机号', '13900000002')
    await click('button', '创建')
    await shows('请填写主部门的职务')
    await fill('例如 运维工程师', '机房值班员')
    await click('button', '创建')
    await shows('这个工号已有账号或待审核的注册申请')
    on('POST /admin/users', () => ({ user: user({ id: 88, display_name: '唐亮', username: 'IT0042' }), initial_password: 'aB3#example' }))
    await fill('例如 IT0046', 'IT0042')
    await click('button', '创建')
    expect(sent('POST /admin/users').at(-1)).toEqual({
      display_name: '唐亮', employee_no: 'IT0042', phone: '13900000002', depts: [{ dept_id: 3, title: '机房值班员', primary: true, sort: 0 }],
    })
    expect(byText('code', 'aB3#example')).toBeTruthy()
    await shows('初始密码只显示这一次')
  })

  it('多个部门：换主部门、移除部门后整体提交', async () => {
    on('GET /admin/users', () => ({ items: [user({ depts: [{ dept_id: 33, title: '网络工程师', primary: true, sort: 1 }, { dept_id: 4, title: '联络员', primary: false, sort: 2 }] })], total: 1 }))
    on('PATCH /admin/users/17', (body) => user(body as object))
    await open(UsersPage)
    await click('button', '编辑')
    expect(input('可不填')).toBeTruthy()
    await click('button', '设为主部门')
    expect(input('例如 运维工程师').value).toBe('联络员')
    await click('button', '移除 信息技术部 / 网络与安全组')
    await click('button', '保存')
    expect(sent('PATCH /admin/users/17')).toEqual([{ depts: [{ dept_id: 4, title: '联络员', primary: true, sort: 2 }] }])
  })

  it('部门管理员：不能改工号，范围外的部门不能动，系统管理员的账号只能看', async () => {
    on('GET /admin/users', () => ({ items: [user({ depts: [{ dept_id: 33, title: '网络工程师', primary: true, sort: 1 }, { dept_id: 4, title: '联络员', primary: false, sort: 2 }] })], total: 1 }))
    await open(UsersPage, {}, 'dept_admin', [3])
    expect(sent('GET /admin/users')).toMatchObject([{ dept_id: 3 }])
    expect(pageText()).not.toContain('Excel 模板批量导入')
    await click('button', '编辑')
    expect(input('例如 IT0046').disabled).toBe(true)
    expect(input('请输入姓名').disabled).toBe(false)
    expect(document.querySelectorAll('.chip .remove')).toHaveLength(1)
    expect(() => byText('button', '设为主部门')).toThrow()

    on('GET /admin/users', () => ({ items: [user({ id: 9, roles: [{ role: 'sysadmin' }] })], total: 1 }))
    await open(UsersPage, {}, 'dept_admin', [3])
    await click('button', '编辑')
    await shows('系统管理员的账号只能由系统管理员修改')
    expect(input('请输入姓名').disabled).toBe(true)
    expect((byText('button', '保存') as HTMLButtonElement).disabled).toBe(true)
  })

  it('部门管理员：主部门不在范围内的人只能改本部门的职务', async () => {
    on('GET /admin/users', () => ({ items: [user({ depts: [{ dept_id: 4, title: '主任', primary: true, sort: 1 }, { dept_id: 33, title: '顾问', primary: false, sort: 2 }] })], total: 1 }))
    await open(UsersPage, {}, 'dept_admin', [3])
    await click('button', '编辑')
    await shows('只能修改在你所管部门的职务')
    expect([input('请输入姓名').disabled, input('例如 运维工程师').disabled]).toEqual([true, true])
    const title = [...document.querySelectorAll<HTMLInputElement>('.el-drawer input')].find((i) => i.value === '顾问')!
    expect(title.disabled).toBe(false)
  })
})
