import { ApiError } from '@im/core'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import UsersPage from '../org/UsersPage.vue'
import { DEPTS, byText, click, fill, menuItem, open, pageText, reset, settle, shows, user } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const pick = async (text: string): Promise<void> => {
  ;(await menuItem('部门操作', text)).click()
  await settle()
}
const disabled = (text: string): boolean => byText('.el-dropdown-menu__item', text).classList.contains('is-disabled')
const current = (): string => document.querySelector('.dept[aria-selected="true"]')!.textContent!.trim()

describe('部门维护', () => {
  beforeEach(async () => {
    reset()
    on('GET /admin/depts', () => ({ items: DEPTS.map((d) => (d.id === 3 ? { ...d, code: 'D-0102', leaders: [{ id: 12, display_name: '赵磊' }], admins: [{ id: 21, display_name: '李娜' }] } : d)) }))
    on('GET /admin/users', () => ({ items: [user()], total: 1 }))
  })

  it('在选中的部门下新建，成功后选中新部门；重名时说明', async () => {
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await click('button', '新建部门')
    await shows('在「信息技术部」下新建部门')
    on('POST /admin/depts', () => {
      throw new ApiError(409, 'conflict', '', { field: 'name' })
    })
    await fill('例如 运维组', '运维组')
    await click('button', '创建')
    await shows('同一上级下已有这个名称的部门')
    const added = { ...DEPTS[0]!, id: 50, parent_id: 3, name: '应用开发组', total_count: 0 }
    on('POST /admin/depts', () => added)
    on('GET /admin/depts', () => ({ items: [...DEPTS, added] }))
    await fill('例如 运维组', '应用开发组')
    await click('button', '创建')
    expect(sent('POST /admin/depts').at(-1)).toEqual({ parent_id: 3, name: '应用开发组', code: undefined })
    expect(current()).toBe('应用开发组0')
  })

  it('编辑只提交改过的字段', async () => {
    on('PATCH /admin/depts/3', () => DEPTS[1])
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await pick('编辑部门')
    await fill('可不填，例如 D-0102', '')
    await click('button', '保存')
    expect(sent('PATCH /admin/depts/3')).toEqual([{ code: '' }])
  })

  it('上移：提交同级的新顺序；最上级部门不能删除、不能移动', async () => {
    on('POST /admin/depts/sort', () => undefined)
    await open(UsersPage)
    await menuItem('部门操作', '上移')
    expect(['上移', '下移', '删除部门'].map(disabled)).toEqual([true, true, true])
    await click('.dept', '信息技术部6')
    const up = await menuItem('部门操作', '上移')
    expect(['上移', '下移', '删除部门'].map(disabled)).toEqual([false, true, false])
    up.click()
    await settle()
    expect(sent('POST /admin/depts/sort')).toEqual([{ parent_id: 1, dept_ids: [3, 4] }])
  })

  it('删除要二次确认；不是空部门时列出挡住的东西；删掉后选中上级', async () => {
    on('DELETE /admin/depts/3', () => {
      throw new ApiError(409, 'dept_not_empty', '', { members: 6, children: 2 })
    })
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await pick('删除部门')
    await shows('部门空间一并删除，不能恢复')
    expect(sent('DELETE /admin/depts/3')).toEqual([])
    await click('.el-message-box button', '删除')
    await shows('还不能删除，要先处理：6 名人员（含已禁用的）、2 个下级部门')
    on('DELETE /admin/depts/3', () => undefined)
    on('GET /admin/depts', () => ({ items: DEPTS.filter((d) => ![3, 32, 33].includes(d.id)) }))
    await pick('删除部门')
    await click('.el-message-box button', '删除')
    await vi.waitFor(() => expect(current()).toBe('本单位8'))
  })

  it('更换部门管理员：只列本部门的直属人员，可以全部去掉', async () => {
    on('PUT /admin/depts/3/admins', () => DEPTS[1])
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await click('button', '更换')
    await shows('「信息技术部」的部门管理员')
    expect(sent('GET /admin/users').at(-1)).toMatchObject({ dept_id: 3, direct_only: true })
    document.querySelector<HTMLElement>('.el-dialog .el-tag__close')!.click()
    await click('button', '保存')
    expect(sent('PUT /admin/depts/3/admins')).toEqual([{ user_ids: [] }])
  })

  it('部门管理员没有维护部门和更换管理员的入口', async () => {
    await open(UsersPage, {}, 'dept_admin', [3])
    expect(current()).toBe('信息技术部6')
    expect(pageText()).toContain('李娜')
    for (const name of ['新建部门', '部门操作', '更换']) expect(() => byText('button', name)).toThrow()
  })
})
