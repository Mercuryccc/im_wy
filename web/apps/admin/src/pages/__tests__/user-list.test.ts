import { ApiError } from '@im/core'
import type { AdminUserListRequest } from '@im/protocol'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import { shortTime } from '../../format'
import UserList from '../org/UserList.vue'
import { useDepts } from '../org/useDepts'
import { changes, createBody, saveErrors, toForm } from '../org/userForm'
import { DEPTS, byText, click, fill, open, pageText, reset, settle, user } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const deptId = ref(3)
const edited: string[] = []
const gone = ref(0)
const Page = defineComponent({
  setup() {
    const store = useDepts()
    void store.load()
    return () => h(UserList, { store, deptId: deptId.value, blocked: () => undefined, onEdit: (u: { display_name: string }) => edited.push(u.display_name), onDeptGone: () => gone.value++ })
  },
})
const queries = (): AdminUserListRequest[] => sent('GET /admin/users') as AdminUserListRequest[]

describe('人员列表', () => {
  afterEach(() => void vi.unstubAllGlobals())
  beforeEach(() => {
    reset()
    deptId.value = 3
    on('GET /admin/depts', () => ({ items: DEPTS }))
    on('GET /admin/users', () => ({
      items: [
        user({ depts: [{ dept_id: 33, title: '网络工程师', primary: true, sort: 1 }, { dept_id: 4, title: '', primary: false, sort: 1 }] }),
        user({ id: 1, display_name: 'admin', username: 'admin', employee_no: '', builtin: true, source: 'builtin', depts: [] }),
        user({ id: 35, display_name: '陈静', state: 'disabled', disabled_reason: '离职' }),
      ],
      total: 23,
    }))
  })

  it('按选中的部门取第一页，显示部门路径、来源和状态', async () => {
    await open(Page)
    expect(queries()).toEqual([{ dept_id: 3, page: 1, page_size: 10, q: undefined, state: undefined, source: undefined, joined_from: undefined, joined_to: undefined }])
    const text = pageText()
    for (const part of ['信息技术部23 人 · 含下级部门和已禁用的', '信息技术部 / 网络与安全组、综合办公室', '内置管理员', 'Excel 导入', '已禁用 · 离职', '共 23 人 · 每页 10 人']) expect(text).toContain(part)
    await click('button', '编辑')
    expect(edited).toEqual(['陈静'])
  })

  it('系统管理员选最上级部门：不按部门筛选，内置管理员才在里面；部门管理员照常带部门', async () => {
    deptId.value = 1
    await open(Page)
    expect(queries().at(-1)!.dept_id).toBeUndefined()
    expect(pageText()).toContain('23 人 · 含下级部门、已禁用的和内置管理员')
    byText('input', '状态').closest<HTMLElement>('.el-select__wrapper')!.click()
    await settle()
    await click('.el-select-dropdown__item', '正常')
    expect(document.querySelector('.admin-card')!.textContent).toContain('23 人 · 含下级部门')
    expect(document.querySelector('.admin-card')!.textContent).not.toContain('已禁用的')
    on('GET /admin/depts', () => ({ items: DEPTS.filter((d) => d.id === 3).map((d) => ({ ...d, parent_id: undefined })) }))
    deptId.value = 3
    await open(Page, {}, 'dept_admin', [3])
    expect(queries().at(-1)!.dept_id).toBe(3)
  })

  it('宽屏多出来的几列没有值时写“—”；两个下拉和入职日期不选时写明是什么', async () => {
    vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener: () => undefined, removeEventListener: () => undefined }))
    on('GET /admin/users', () => ({ items: [user({ phone: '', email: '', joined_on: undefined })], total: 1 }))
    await open(Page)
    const heads = [...document.querySelectorAll('thead th')].map((e) => e.textContent!.trim())
    const cells = [...document.querySelectorAll('tbody td')].map((e) => e.textContent!.trim())
    expect(['手机号', '邮箱', '入职日期'].map((h) => cells[heads.indexOf(h)])).toEqual(['—', '—', '—'])
    expect(['状态', '账号来源'].map((l) => byText('input', l).closest('.el-select__wrapper')!.textContent)).toEqual([expect.stringContaining('全部状态'), expect.stringContaining('全部账号来源')])
    expect([...document.querySelectorAll('.el-range-input')].map((e) => e.getAttribute('placeholder'))).toEqual(['入职开始日期', '入职结束日期'])
  })

  it('没有取到：清掉上一个部门的人，可以重新加载；部门被删掉时说明并通知页面', async () => {
    await open(Page)
    on('GET /admin/users', () => {
      throw new ApiError(429, 'rate_limited', '操作太频繁')
    })
    deptId.value = 4
    await settle()
    expect(pageText()).toContain('没有取到人员')
    expect(pageText()).not.toContain('陈静')
    on('GET /admin/users', () => ({ items: [user()], total: 1 }))
    await click('button', '重新加载')
    expect(pageText()).toContain('张伟')
    expect(gone.value).toBe(0)
    on('GET /admin/users', () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { dept_id: 'not_found' } })
    })
    deptId.value = 33
    await settle()
    expect(pageText()).toContain('这个部门已被删除')
    expect(gone.value).toBe(1)
  })

  it('翻页后没有取到：只取一次，重新加载取的还是那一页', async () => {
    await open(Page)
    on('GET /admin/users', () => {
      throw new ApiError(429, 'rate_limited', '操作太频繁')
    })
    await click('.el-pager li', '2')
    expect(queries().map((q) => q.page)).toEqual([1, 2])
    expect(pageText()).toContain('没有取到人员')
    expect(pageText()).not.toContain('共 23 人')
    on('GET /admin/users', () => ({ items: [user()], total: 23 }))
    await click('button', '重新加载')
    expect(queries().map((q) => q.page)).toEqual([1, 2, 2])
    expect(document.querySelector('.el-pager .is-active')!.textContent).toBe('2')
  })

  it('翻页带页码；改关键词、换部门回到第一页', async () => {
    await open(Page)
    await click('.el-pager li', '3')
    expect(queries().at(-1)).toMatchObject({ page: 3 })
    await fill('姓名、工号、手机号', ' 张 ')
    expect(queries().at(-1)).toMatchObject({ page: 1, q: '张', dept_id: 3 })
    deptId.value = 33
    await settle()
    expect(queries().at(-1)).toMatchObject({ page: 1, q: '张', dept_id: 33 })
    expect(queries()).toHaveLength(4)
  })

  it('先发的请求后返回：不覆盖新条件的结果', async () => {
    let slow: (v: unknown) => void = () => undefined
    on<AdminUserListRequest>('GET /admin/users', (q) =>
      q.dept_id === 3 ? new Promise((r) => (slow = r)) : { items: [user({ display_name: '新结果' })], total: 1 },
    )
    await open(Page)
    deptId.value = 33
    await settle()
    slow({ items: [user({ display_name: '旧结果' })], total: 1 })
    await settle()
    expect(pageText()).toContain('新结果')
    expect(pageText()).not.toContain('旧结果')
  })

  it('最后一页空了：退回还有人的那一页', async () => {
    await open(Page)
    await click('.el-pager li', '3')
    on<AdminUserListRequest>('GET /admin/users', (q) => ({ items: q.page === 2 ? [user()] : [], total: 12 }))
    await fill('姓名、工号、手机号', '')
    deptId.value = 32
    await settle()
    expect(queries().at(-1)).toMatchObject({ page: 1 })
    await click('.el-pager li', '2')
    on<AdminUserListRequest>('GET /admin/users', () => ({ items: [], total: 0 }))
    deptId.value = 3
    await settle()
    expect(pageText()).toContain('没有符合条件的人员')
  })
})

describe('人员表单', () => {
  const u = user({ email: 'zw@example.com', joined_on: '2016-09-01' })

  it('只发改过的字段；清空邮箱发空字符串；没有改动不发', () => {
    const form = toForm(u)
    expect(changes(u, form)).toBeUndefined()
    form.email = ' '
    form.depts[0]!.title = '安全工程师 '
    expect(changes(u, form)).toEqual({ email: '', depts: [{ dept_id: 33, title: '安全工程师', primary: true, sort: 1 }] })
    expect(u.depts[0]!.title).toBe('网络工程师')
  })

  it('新建时没填的邮箱和入职日期不发', () => {
    const form = Object.assign(toForm(undefined, 3), { display_name: ' 唐亮 ', employee_no: 'IT0041', phone: '13900000000' })
    expect(createBody(form)).toEqual({ display_name: '唐亮', employee_no: 'IT0041', phone: '13900000000', depts: [{ dept_id: 3, title: '', primary: true, sort: 0 }] })
  })

  it('保存失败的原因放到对应字段', () => {
    expect(saveErrors(new ApiError(409, 'username_taken', ''))).toHaveProperty('employee_no')
    expect(saveErrors(new ApiError(409, 'conflict', '', { field: 'email' }))).toEqual({ email: '邮箱和已有人员相同' })
    expect(saveErrors(new ApiError(400, 'invalid_request', '', { fields: { depts: 'title_required' } }))).toMatchObject({ title: '请填写主部门的职务' })
    expect(saveErrors(new ApiError(403, 'forbidden', '', { fields: ['depts'] }))).toEqual({})
    expect(shortTime(undefined)).toBe('—')
  })
})
