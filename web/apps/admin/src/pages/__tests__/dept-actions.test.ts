import { ApiError } from '@im/core'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import UsersPage from '../org/UsersPage.vue'
import { DEPTS, byText, click, fill, menuItem, open, pageText, reset, settle, shows, user } from './fake'
import { calls, on, sent } from './fake-client'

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
    await shows('在“信息技术部”下新建部门')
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

  it('部门管理员写上部门和职务；没有填的只写姓名', async () => {
    const who = [{ id: 21, display_name: '李娜', dept_name: '信息技术部', title: '部门副主任' }, { id: 17, display_name: '张伟', dept_name: '运维组', title: '' }, { id: 9, display_name: '王强', dept_name: '', title: '' }]
    on('GET /admin/depts', () => ({ items: DEPTS.map((d) => (d.id === 3 ? { ...d, admins: who } : d)) }))
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    expect([...document.querySelectorAll('.admin > span:last-child')].map((e) => [e.firstChild!.textContent, e.querySelector('small')?.textContent])).toEqual([['李娜', '信息技术部 · 部门副主任'], ['张伟', '运维组'], ['王强', undefined]])
  })

  it('编辑只提交改过的字段', async () => {
    const locked: boolean[] = []
    on('PATCH /admin/depts/3', () => {
      locked.push(document.querySelector('.el-dialog form')!.hasAttribute('inert')) // 保存完之前不能再改
      return DEPTS[1]
    })
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await pick('编辑部门')
    await fill('可不填，例如 D-0102', '')
    await click('button', '保存')
    expect(locked).toEqual([true])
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

  it('同级部门或这个部门刚被别人改动：说明原因，重新取部门树', async () => {
    on('POST /admin/depts/sort', () => {
      throw new ApiError(400, 'invalid_request', '排序列表必须正好是该部门的全部直属部门', { fields: { dept_ids: 'mismatch' }, expected: [4, 3, 40] })
    })
    on('PATCH /admin/depts/3', () => {
      throw new ApiError(404, 'not_found', '部门不存在')
    })
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await pick('上移')
    await shows('同级部门有变化，已刷新，请再试一次')
    expect(sent('GET /admin/depts')).toHaveLength(2)
    await pick('编辑部门')
    on('GET /admin/depts', () => ({ items: DEPTS.filter((d) => ![3, 32, 33].includes(d.id)) }))
    await fill('例如 运维组', '技术部')
    await click('button', '保存')
    await shows('这个部门已被删除，已重新取部门')
    expect(sent('PATCH /admin/depts/3')).toEqual([])
    expect(current()).toBe('本单位8')
    expect((sent('GET /admin/users').at(-1) as { dept_id?: number }).dept_id).toBeUndefined()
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
    await shows('“信息技术部”的部门管理员')
    expect(sent('GET /admin/users').at(-1)).toMatchObject({ dept_id: 3, direct_only: true })
    expect(pageText()).not.toContain('将没有群管理员')
    document.querySelector<HTMLElement>('.el-dialog .el-tag__close')!.click()
    await shows('本部门的部门群将没有群管理员；如果开着全员禁言，要重新任命部门管理员才能关闭。')
    await click('button', '保存')
    expect(sent('PUT /admin/depts/3/admins')).toEqual([{ user_ids: [] }])
  })

  it('还没有部门管理员的写“设置”，有了写“更换”', async () => {
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    expect(byText('.admins-head button', '更换')).toBeTruthy()
    await click('.dept', '本单位8')
    await click('.admins-head button', '设置')
    await shows('“本单位”的部门管理员')
  })

  it('更换部门管理员：别人刚换过时换成最新的，不会盖掉', async () => {
    on('PUT /admin/depts/3/admins', () => DEPTS[1])
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await click('button', '更换')
    on('GET /admin/depts', () => ({ items: DEPTS.map((d) => (d.id === 3 ? { ...d, admins: [{ id: 21, display_name: '李娜' }, { id: 17, display_name: '张伟' }] } : d)) }))
    document.querySelector<HTMLElement>('.el-dialog .el-tag__close')!.click()
    await click('button', '保存')
    await shows('这个部门刚被别人改过：“管理员”已换成最新的，你在这一项的修改没有保留，请核对后重新修改')
    expect(sent('PUT /admin/depts/3/admins')).toEqual([])
    document.querySelector<HTMLElement>('.el-dialog .el-tag__close')!.click()
    await click('button', '保存')
    expect(sent('PUT /admin/depts/3/admins')).toEqual([{ user_ids: [21] }])
  })

  it('更换部门管理员：其实已经存上了、只是先后不同，不算被别人改过', async () => {
    const admins = (...ids: number[]): void => on('GET /admin/depts', () => ({ items: DEPTS.map((d) => (d.id === 3 ? { ...d, admins: ids.map((id) => ({ id, display_name: `人员${id}` })) } : d)) }))
    admins(12, 21, 17)
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await click('button', '更换')
    document.querySelector<HTMLElement>('.el-dialog .el-tag__close')!.click()
    admins(17, 21) // 上一次保存的响应丢了，服务器上已经是这两个人
    await click('button', '保存')
    await vi.waitFor(() => expect(() => byText('.el-dialog button', '保存')).toThrow())
    expect(document.body.textContent).not.toContain('刚被别人改过')
    expect(calls.filter((c) => c.method !== 'GET')).toEqual([])
  })

  it('弹窗开着时部门被别人删掉：提示并关掉，不会改到最上级部门', async () => {
    on('GET /admin/depts', () => ({ items: DEPTS.map((d) => (d.id === 4 ? { ...d, leaders: [{ id: 12, display_name: '赵磊' }], admins: [{ id: 21, display_name: '李娜' }] } : d)) }))
    await open(UsersPage)
    const gone = async (start: () => Promise<void>): Promise<void> => {
      const before = DEPTS.map((d) => (d.id === 4 ? { ...d, leaders: [{ id: 12, display_name: '赵磊' }], admins: [{ id: 21, display_name: '李娜' }] } : d))
      on('GET /admin/depts', () => ({ items: before }))
      await open(UsersPage)
      await click('.dept', '综合办公室2')
      await start()
      document.querySelector<HTMLElement>('.el-dialog .el-tag__close')!.click()
      on('GET /admin/depts', () => ({ items: before.filter((d) => d.id !== 4) }))
      await click('.el-dialog button', '保存')
      await shows('这个部门已被删除，已重新取部门')
      expect(current()).toBe('本单位8')
      await vi.waitFor(() => expect(() => byText('.el-dialog button', '保存')).toThrow())
    }
    await gone(() => pick('编辑部门'))
    await gone(() => click('button', '更换'))
    expect(calls.filter((c) => c.method !== 'GET')).toEqual([])
  })

  it('编辑时别人改了别的项：不会改回去；领导两边都改了先核对；先被拒绝再保存也一样', async () => {
    const leaders = [{ id: 12, display_name: '赵磊' }, { id: 17, display_name: '张伟' }]
    const tree = (over: object): void => on('GET /admin/depts', () => ({ items: DEPTS.map((d) => (d.id === 4 ? { ...d, code: 'D-02', leaders, ...over } : d)) }))
    const closeTag = (): void => document.querySelector<HTMLElement>('.el-dialog .el-tag__close')!.click()
    on('PATCH /admin/depts/4', () => DEPTS[2])
    tree({})
    await open(UsersPage)
    await click('.dept', '综合办公室2')
    await pick('编辑部门')
    closeTag()
    tree({ name: '党政办公室', code: 'D-99', parent_id: 3, leaders: [...leaders, { id: 21, display_name: '李娜' }] })
    await click('.el-dialog button', '保存')
    await shows('这个部门刚被别人改过：“领导”已换成最新的')
    expect((byText('.el-dialog input[placeholder="例如 运维组"]', '') as HTMLInputElement).value).toBe('党政办公室')
    closeTag()
    await click('.el-dialog button', '保存')
    expect(sent('PATCH /admin/depts/4')).toEqual([{ leader_ids: [17, 21] }])
    // 第一次因编号重复被拒绝，这时别人已经改了名称
    tree({})
    await open(UsersPage)
    await click('.dept', '综合办公室2')
    await pick('编辑部门')
    await fill('可不填，例如 D-0102', 'D-01')
    tree({ name: '党政办公室' })
    on('PATCH /admin/depts/4', () => {
      throw new ApiError(409, 'conflict', '', { field: 'code' })
    })
    await click('.el-dialog button', '保存')
    await shows('这个编号已被其他部门使用')
    await fill('可不填，例如 D-0102', 'D-03')
    await click('.el-dialog button', '保存')
    expect(sent('PATCH /admin/depts/4').slice(1)).toEqual([{ code: 'D-01' }, { code: 'D-03' }])
  })

  it('选人时先发的检索后返回：不覆盖新结果', async () => {
    let slow: (v: unknown) => void = () => undefined
    on<{ q?: string }>('GET /admin/users', (q) => (q.q === '张' ? new Promise((r) => (slow = r)) : { items: [user({ display_name: q.q ?? '全部', username: 'IT0099' })], total: 1 }))
    await open(UsersPage)
    await click('.dept', '信息技术部6')
    await click('button', '更换')
    const box = document.querySelector<HTMLInputElement>('.el-dialog .el-select__input')!
    const type = async (text: string): Promise<void> => {
      box.value = text
      box.dispatchEvent(new Event('input', { bubbles: true }))
      await vi.waitFor(() => expect(sent('GET /admin/users').at(-1)).toMatchObject({ q: text }))
    }
    await type('张')
    await type('李')
    slow({ items: [user({ display_name: '张三', username: 'IT0098' })], total: 1 })
    await settle()
    expect(pageText()).toContain('李（IT0099）')
    expect(pageText()).not.toContain('张三')
  })

  it('部门管理员没有维护部门和更换管理员的入口', async () => {
    await open(UsersPage, {}, 'dept_admin', [3])
    expect(current()).toBe('信息技术部6')
    expect(pageText()).toContain('李娜')
    for (const name of ['新建部门', '部门操作', '更换']) expect(() => byText('button', name)).toThrow()
  })
})
