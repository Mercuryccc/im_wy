import { ApiError } from '@im/core'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import UsersPage from '../org/UsersPage.vue'
import { DEPTS, byText, click, fill, open, pageText, people, reset, settle, shows, user } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const input = (placeholder: string): HTMLInputElement => [...document.querySelectorAll<HTMLInputElement>('.el-drawer input')].find((i) => i.placeholder === placeholder)!

describe('人员与部门页面', () => {
  beforeEach(() => {
    reset()
    on('GET /admin/depts', () => ({ items: DEPTS }))
    people(user())
  })

  it('系统管理员从“本单位”看起；编辑只提交改过的字段，保存后重新取列表', async () => {
    on('PATCH /admin/users/17', (body) => user(body as object))
    await open(UsersPage)
    expect((sent('GET /admin/users')[0] as { dept_id?: number }).dept_id).toBeUndefined()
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
    people(user({ depts: [{ dept_id: 33, title: '网络工程师', primary: true, sort: 1 }, { dept_id: 4, title: '联络员', primary: false, sort: 2 }] }))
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

  it('办公室和每个部门的排序：排序只收数字，清空时排在最后，太大的不提交', async () => {
    const [own, extra] = [{ dept_id: 33, title: '网络工程师', primary: true, sort: 7 }, { dept_id: 4, title: '联络员', primary: false, sort: 2 }]
    people(user({ depts: [own, extra], office: '三楼 307' }))
    on('PATCH /admin/users/17', (body) => user(body as object))
    await open(UsersPage)
    await click('button', '编辑')
    const other = '在“综合办公室”的排序'
    expect([input('例如 三楼 306').value, input('不填排在最后').value]).toEqual(['三楼 307', '7'])
    await fill('例如 三楼 306', ' 二楼 201 ')
    await fill(other, '3a0')
    expect(byText('input', other)).toMatchObject({ value: '30' })
    await fill(other, '1000001')
    await click('button', '保存')
    await shows('排序是 1 到 1000000 的整数')
    expect(sent('PATCH /admin/users/17')).toEqual([])
    await fill(other, '1000000')
    input('不填排在最后').value = ''
    input('不填排在最后').dispatchEvent(new Event('input', { bubbles: true }))
    on('PATCH /admin/users/17', () => {
      throw new ApiError(400, 'invalid_request', '参数不对', { fields: { depts: 'sort_out_of_range', office: 'too_long' } })
    })
    await click('button', '保存')
    expect(sent('PATCH /admin/users/17')).toEqual([{ office: '二楼 201', depts: [{ ...own, sort: 0 }, { ...extra, sort: 1000000 }] }])
    await shows('办公室最多 64 字')
    const item = (label: string): string => [...document.querySelectorAll('.el-drawer .el-form-item')].find((i) => i.querySelector('label')?.textContent === label)!.textContent!
    expect(item('在主部门的排序')).toContain('排序是 1 到 1000000 的整数')
  })

  it('打开时先取最新资料；保存前发现同一项又被改过就不提交，换成最新的', async () => {
    const [own, extra] = [{ dept_id: 33, title: '网络工程师', primary: true, sort: 1 }, { dept_id: 4, title: '联络员', primary: false, sort: 2 }]
    people(user())
    on('GET /admin/users/17', () => user({ depts: [own, extra], phone: '13900000099' }))
    on('PATCH /admin/users/17', (body) => user(body as object))
    await open(UsersPage)
    await click('button', '编辑')
    expect(input('11 位手机号').value).toBe('13900000099')
    await fill('请输入姓名', '张伟伟')
    await fill('例如 运维工程师', '高级工程师')
    on('GET /admin/users/17', () => user({ depts: [own] }))
    await click('button', '保存')
    await shows('此人的资料刚被别人改过：“所属部门、职务和排序”已换成最新的，你在这一项的修改没有保留；其他修改还在，请核对后再保存')
    expect(sent('PATCH /admin/users/17')).toEqual([])
    expect([input('例如 运维工程师').value, input('请输入姓名').value]).toEqual(['网络工程师', '张伟伟'])
    await fill('例如 运维工程师', '高级工程师')
    await click('button', '保存')
    expect(sent('PATCH /admin/users/17')).toEqual([{ display_name: '张伟伟', depts: [{ ...own, title: '高级工程师' }] }])
  })

  it('抽屉开着时资料变了：没改过的字段跟着变，不会按旧值写回', async () => {
    people(user({ state: 'disabled' }))
    on('POST /admin/users/17/enable', () => user({ phone: '13900000099' }))
    on('PATCH /admin/users/17', (body) => user(body as object))
    await open(UsersPage)
    await click('button', '编辑')
    await fill('可不填', 'zw@example.com')
    document.querySelector<HTMLElement>('.el-drawer .el-switch')!.click()
    await settle()
    await click('.el-message-box button', '恢复账号')
    expect([input('11 位手机号').value, input('可不填').value]).toEqual(['13900000099', 'zw@example.com'])
    await click('button', '保存')
    expect(sent('PATCH /admin/users/17')).toEqual([{ email: 'zw@example.com' }])
  })

  it('移出担任部门管理员的部门要先确认；正在保存时关不掉抽屉', async () => {
    people(user({ depts: [{ dept_id: 33, title: '网络工程师', primary: true, sort: 1 }, { dept_id: 4, title: '', primary: false, sort: 2 }], roles: [{ role: 'dept_admin', dept: { id: 4, name: '综合办公室' } }] }))
    let done: (v: unknown) => void = () => undefined
    on('PATCH /admin/users/17', () => new Promise((r) => (done = r)))
    await open(UsersPage)
    await click('button', '编辑')
    await click('button', '移除 综合办公室')
    await click('button', '保存')
    await shows('张伟（IT0012）不再是“综合办公室”的部门管理员。“综合办公室”的部门群将没有群管理员')
    await click('.el-message-box button', '取消')
    expect(sent('PATCH /admin/users/17')).toEqual([])
    await click('button', '保存')
    await click('.el-message-box button', '移出并保存')
    expect(sent('PATCH /admin/users/17')).toHaveLength(1)
    expect((byText('.el-drawer button', '取消') as HTMLButtonElement).disabled).toBe(true)
    expect(document.querySelector('.el-drawer form')!.hasAttribute('inert')).toBe(true) // 这时改的不会提交
    document.querySelector<HTMLElement>('.el-drawer__close-btn')!.click()
    await settle()
    expect(byText('.el-drawer button', '取消')).toBeTruthy()
    done(Promise.reject(new ApiError(500, 'internal', '服务器出错了，请稍后再试')))
    await shows('服务器出错了')
    expect(document.querySelector('.el-drawer form')!.hasAttribute('inert')).toBe(false)
    on('PATCH /admin/users/17', () => user())
    await click('button', '保存')
    await vi.waitFor(() => click('.el-message-box button', '移出并保存'))
    await shows('已保存张伟的修改')
  })

  it('部门管理员：不能改工号，范围外的部门不能动，系统管理员的账号只能看', async () => {
    people(user({ depts: [{ dept_id: 33, title: '网络工程师', primary: true, sort: 1 }, { dept_id: 4, title: '联络员', primary: false, sort: 2 }] }))
    await open(UsersPage, {}, 'dept_admin', [3])
    expect(sent('GET /admin/users')).toMatchObject([{ dept_id: 3 }])
    expect(pageText()).not.toContain('Excel 模板批量导入')
    expect(pageText()).toContain('人员在这里新建和编辑，部门由系统管理员维护；')
    await click('button', '编辑')
    expect(input('例如 IT0046').disabled).toBe(true)
    expect(input('请输入姓名').disabled).toBe(false)
    expect(document.querySelectorAll('.chip .remove')).toHaveLength(1)
    expect(() => byText('button', '设为主部门')).toThrow()

    people(user({ id: 9, roles: [{ role: 'sysadmin' }] }))
    await open(UsersPage, {}, 'dept_admin', [3])
    await click('button', '编辑')
    await shows('系统管理员的账号只能由系统管理员修改')
    expect(input('请输入姓名').disabled).toBe(true)
    expect((byText('button', '保存') as HTMLButtonElement).disabled).toBe(true)
  })

  it('部门管理员：主部门不在范围内的人只能改本部门的职务', async () => {
    people(user({ depts: [{ dept_id: 4, title: '主任', primary: true, sort: 1 }, { dept_id: 33, title: '顾问', primary: false, sort: 2 }] }))
    await open(UsersPage, {}, 'dept_admin', [3])
    await click('button', '编辑')
    await shows('只能修改在你所管部门的职务')
    expect([input('请输入姓名').disabled, input('例如 运维工程师').disabled]).toEqual([true, true])
    const title = [...document.querySelectorAll<HTMLInputElement>('.el-drawer input')].find((i) => i.value === '顾问')!
    expect(title.disabled).toBe(false)
    const sorts = [...document.querySelectorAll<HTMLInputElement>('.el-drawer input')].filter((i) => i.placeholder === '不填排在最后')
    expect(sorts.map((i) => i.disabled)).toEqual([true, false])
    expect(input('例如 三楼 306').disabled).toBe(true)
  })
})
