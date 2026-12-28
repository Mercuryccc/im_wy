import { ApiError } from '@im/core'
import type { AdminFieldVisibilityList, AdminVisibilityRule } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import VisibilityPage from '../org/VisibilityPage.vue'
import { DEPTS, byText, choose, click, fill, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const isolation: AdminVisibilityRule = { id: 1, kind: 'dept_isolation', enabled: true, depts: [{ id: 3, name: '信息技术部' }, { id: 4, name: '综合办公室' }], updated_at: '2026-12-20T01:12:00Z' }
const hiding: AdminVisibilityRule = {
  id: 2, kind: 'user_hidden', enabled: false, hidden_users: [{ id: 12, display_name: '赵磊', dept_name: '信息技术部', title: '部门主任' }], visible_depts: [{ id: 3, name: '信息技术部' }], visible_users: [{ id: 41, display_name: '周敏', dept_name: '综合办公室', title: '' }], updated_at: '2026-12-20T01:12:00Z',
}
const fields = (over: Partial<AdminFieldVisibilityList> = {}): AdminFieldVisibilityList => ({
  items: [{ field: 'phone', scope: 'same_dept' }, { field: 'extension', scope: 'all' }, { field: 'office', scope: 'all' }],
  overrides: [{ user_id: 12, display_name: '赵磊', field: 'phone', scope: 'nobody' }], ...over,
})
const hit = (id: number, name: string, state = 'active'): unknown => ({ user: { id, display_name: name }, username: `IT00${id}`, state, depts: [{ id: 3, name: '信息技术部' }] })
const row = (text: string): HTMLElement => [...document.querySelectorAll<HTMLElement>('.el-table__row')].find((r) => r.textContent!.includes(text))!
const inRow = async (text: string, button: string): Promise<void> => {
  ;[...row(text).querySelectorAll('button')].find((b) => b.textContent!.trim() === button)!.click()
  await settle()
}
const dept = async (label: string, name: string): Promise<void> => {
  byText('input', label).closest<HTMLElement>('.el-select__wrapper')!.click()
  await settle()
  await click('.el-tree-node__content', name)
}

describe('通讯录可见性规则', () => {
  beforeEach(() => {
    reset()
    on('GET /admin/depts', () => ({ items: DEPTS }))
    on('GET /admin/visibility/rules', () => ({ items: [isolation, hiding] }))
    on('GET /admin/visibility/fields', () => fields())
    on('GET /admin/user-search', () => ({ items: [hit(17, '张伟'), hit(18, '张停用', 'disabled')] }))
  })

  it('列出规则：对象、效果和状态', async () => {
    await open(VisibilityPage)
    for (const part of ['2 条，1 条启用', '信息技术部 ↔ 综合办公室', '赵磊（信息技术部 · 部门主任）', '两个部门互相看不到、搜不到，不能发起单聊', '赵磊', '只对信息技术部、周敏可见；其他人看不到，也不能主动发起单聊', '已停用']) expect(pageText()).toContain(part)
    on('GET /admin/visibility/rules', () => ({ items: [] }))
    await open(VisibilityPage)
    expect(pageText()).toContain('没有例外规则，所有人互相可见')
  })

  it('规则、字段范围没取到：不能说成没有规则，可以重新加载；预览里写规则编号', async () => {
    const down = (): never => {
      throw new ApiError(429, 'rate_limited', '操作太频繁，请稍后再试')
    }
    on('GET /admin/visibility/rules', down)
    on('GET /admin/visibility/fields', down)
    on('GET /admin/visibility/preview', () => ({ user: { id: 17, display_name: '张伟' }, visible_count: 184, hidden_users: [{ id: 12, display_name: '赵磊' }], no_chat_users: [], matched_rule_ids: [2] }))
    await open(VisibilityPage)
    expect(pageText()).toContain('规则没有取到')
    expect(pageText()).toContain('可见范围没有取到')
    expect(pageText()).not.toContain('没有例外规则')
    await choose('预览的人员', '张', '张伟')
    expect(pageText()).toContain('命中规则规则 #2')
    on('GET /admin/visibility/rules', () => ({ items: [isolation, hiding] }))
    on('GET /admin/visibility/fields', () => fields())
    await click('.el-button', '重新加载')
    await click('.el-button', '重新加载')
    for (const part of ['2 条，1 条启用', '命中规则人员隐藏：赵磊（信息技术部 · 部门主任）', '赵磊：不公开']) expect(pageText()).toContain(part)
  })

  it('新增部门隔离：另一边不能选同一个部门、它的上级和下级', async () => {
    on('POST /admin/visibility/rules', () => isolation)
    await open(VisibilityPage)
    await click('button', '保存规则')
    await shows('请选择两个部门')
    await dept('部门 A', '网络与安全组')
    byText('input', '部门 B').closest<HTMLElement>('.el-select__wrapper')!.click()
    await settle()
    const off = [...document.querySelectorAll('.el-popper .el-tree .el-select-dropdown__item.is-disabled')].filter(visible).map((e) => e.textContent!.trim())
    expect(off).toEqual(['本单位', '信息技术部', '网络与安全组'])
    await click('.el-tree-node__content', '综合办公室')
    await click('button', '保存规则')
    expect(sent('POST /admin/visibility/rules')).toEqual([{ kind: 'dept_isolation', dept_ids: [33, 4] }])
    await shows('规则已保存，1 分钟内在各终端生效')
    expect(sent('GET /admin/visibility/rules')).toHaveLength(2)
  })

  it('新增人员隐藏：要有被隐藏的人和可见范围；检索不列已禁用的账号', async () => {
    on('POST /admin/visibility/rules', () => {
      throw new ApiError(400, 'invalid_request', '参数不对', { fields: { visible_dept_ids: 'not_found' } })
    })
    await open(VisibilityPage)
    await click('.seg button', '人员隐藏')
    await click('button', '保存规则')
    await shows('请选择要隐藏的人员')
    await shows('至少选一个部门或一个人')
    await choose('要隐藏的人员', '张', '张伟')
    expect(pageText()).not.toContain('张停用')
    await dept('可见的部门', '综合办公室')
    on('GET /admin/depts', () => ({ items: DEPTS.filter((d) => d.id !== 4) }))
    await click('button', '保存规则')
    expect(sent('POST /admin/visibility/rules')).toEqual([{ kind: 'user_hidden', hidden_user_ids: [17], visible_dept_ids: [4], visible_user_ids: [] }])
    // 重新取部门树，去掉被删的部门并说明是哪一个，其他内容留着
    await shows('“综合办公室”已被删除，请重新选')
    expect(sent('GET /admin/depts')).toHaveLength(2)
    await dept('可见的部门', '信息技术部')
    await click('button', '保存规则')
    expect(sent('POST /admin/visibility/rules').at(-1)).toEqual({ kind: 'user_hidden', hidden_user_ids: [17], visible_dept_ids: [3], visible_user_ids: [] })
  })

  it('选人：已选的不在下拉里，搜不到时说明，按回车不会去掉已选的人', async () => {
    await open(VisibilityPage)
    await click('.seg button', '人员隐藏')
    await choose('要隐藏的人员', '张', '张伟')
    const input = byText('input', '要隐藏的人员')
    const tags = (): string[] => [...input.closest('.el-select__wrapper')!.querySelectorAll('.el-tag')].map((t) => t.textContent!.trim())
    const enter = async (): Promise<void> => {
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', bubbles: true }))
      await settle()
    }
    await fill('要隐藏的人员', '张')
    await shows('找到的人都已经选了')
    await enter()
    on('GET /admin/user-search', () => ({ items: [] }))
    await fill('要隐藏的人员', '写错的名字')
    await shows('没有找到，换个姓名或工号试试')
    await enter()
    expect(tags()).toEqual(['张伟'])
  })

  it('编辑：带出最新的内容，类型不能改，只提交改过的名单；取消回到新增', async () => {
    on('PATCH /admin/visibility/rules/2', () => hiding)
    await open(VisibilityPage)
    // 打开页面以后别人又藏了一个人：编辑从最新的开始，不会把他去掉
    on('GET /admin/visibility/rules', () => ({ items: [isolation, { ...hiding, hidden_users: [...hiding.hidden_users!, { id: 21, display_name: '李娜' }], updated_at: '2026-12-24T02:00:00Z' }] }))
    await inRow('人员隐藏', '编辑')
    expect(byText('input', '要隐藏的人员').closest('.el-select__wrapper')!.textContent).toContain('李娜')
    expect(pageText()).toContain('编辑规则')
    expect(document.querySelector('.fixed-kind')?.textContent).toBe('人员隐藏')
    expect(() => byText('.seg button', '部门隔离')).toThrow()
    await dept('可见的部门', '综合办公室')
    await click('button', '保存规则')
    expect(sent('PATCH /admin/visibility/rules/2')).toEqual([{ visible_dept_ids: [3, 4] }])
    await shows('规则已保存，启用后生效')
    expect(pageText()).toContain('新增规则')
    await inRow('部门隔离', '编辑')
    await click('button', '取消')
    expect(pageText()).toContain('新增规则')
    expect(document.querySelector('.pair .el-select__selected-item:not(.is-transparent) span')?.textContent ?? '').not.toContain('信息技术部')
  })

  it('打开编辑以后规则被别人停用或启用：提示按保存后的状态写', async () => {
    on('PATCH /admin/visibility/rules/1', () => ({ ...isolation, enabled: false }))
    await open(VisibilityPage)
    await inRow('部门隔离', '编辑')
    // 没有改名单就保存：不发请求，按最新的状态说
    on('GET /admin/visibility/rules', () => ({ items: [{ ...isolation, enabled: false }, hiding] }))
    await click('button', '保存规则')
    expect(sent('PATCH /admin/visibility/rules/1')).toEqual([])
    await shows('规则已保存，启用后生效')
  })

  it('编辑时别人刚改过这条规则：不提交，换成最新的，自己改的留着；被删了就退出编辑', async () => {
    on('PATCH /admin/visibility/rules/2', () => hiding)
    await open(VisibilityPage)
    await inRow('人员隐藏', '编辑')
    await dept('可见的部门', '综合办公室')
    on('GET /admin/visibility/rules', () => ({ items: [isolation, { ...hiding, visible_users: [], updated_at: '2026-12-24T02:00:00Z' }] }))
    await click('button', '保存规则')
    await shows('这条规则刚被别人改过，已换成最新的，你的修改都还在，请核对后再保存')
    expect(sent('PATCH /admin/visibility/rules/2')).toEqual([])
    expect(row('人员隐藏').textContent).toContain('只对信息技术部可见')
    expect(pageText()).toContain('编辑规则')
    await click('button', '保存规则')
    expect(sent('PATCH /admin/visibility/rules/2')).toEqual([{ visible_dept_ids: [3, 4] }])
    await inRow('人员隐藏', '编辑')
    on('GET /admin/visibility/rules', () => ({ items: [isolation] }))
    await click('button', '保存规则')
    await shows('这条规则已被别人删除')
    expect(pageText()).toContain('新增规则')
    expect(pageText()).toContain('1 条，1 条启用')
  })

  it('规则里有刚建的部门：点编辑、保存冲突以后都显示名称；部门没取到时用规则里的名称', async () => {
    const picked = (): string => byText('input', '可见的部门').closest('.el-select__wrapper')!.textContent!
    const more = (id: number, name: string): void => {
      on('GET /admin/depts', () => ({ items: [...DEPTS, { ...DEPTS[2]!, id, name }] }))
      on('GET /admin/visibility/rules', () => ({ items: [{ ...hiding, visible_depts: [{ id, name }], updated_at: `2026-12-24T02:00:${id}Z` }] }))
    }
    await open(VisibilityPage)
    more(51, '新项目部')
    await inRow('人员隐藏', '编辑')
    expect(picked()).toBe('新项目部')
    more(52, '档案室')
    await click('button', '保存规则')
    await shows('这条规则刚被别人改过，已换成最新的，请核对')
    await vi.waitFor(() => expect(picked()).toBe('档案室'))
    on('GET /admin/depts', () => {
      throw new ApiError(429, 'rate_limited', '操作太频繁，请稍后再试')
    })
    await open(VisibilityPage)
    await inRow('人员隐藏', '编辑')
    expect(picked()).toBe('档案室')
  })

  it('保存途中点开了另一条，原来那条又刚被别人改过：说明没有保存，不动正在编辑的', async () => {
    await open(VisibilityPage)
    await inRow('人员隐藏', '编辑')
    await dept('可见的部门', '综合办公室')
    let answer!: () => void
    on('GET /admin/visibility/rules', () => new Promise((r) => (answer = () => r({ items: [isolation, { ...hiding, updated_at: '2026-12-24T02:00:00Z' }] }))))
    await click('button', '保存规则')
    on('GET /admin/visibility/rules', () => ({ items: [isolation, hiding] }))
    await inRow('部门隔离', '编辑')
    answer()
    await shows('刚才那条规则没有保存：它刚被别人改过，请重新打开编辑')
    expect(byText('input', '部门 A').closest('.el-select__wrapper')!.textContent).toBe('信息技术部')
    expect(sent('PATCH /admin/visibility/rules/2')).toEqual([])
  })

  it('保存完之前不能再改：取最新规则、提交途中都锁住，出错以后能接着改', async () => {
    const locked = (): boolean => byText('input', '可见的部门').closest('form')!.hasAttribute('inert')
    await open(VisibilityPage)
    await inRow('人员隐藏', '编辑')
    await dept('可见的部门', '综合办公室')
    const wait = (route: string): ((v: unknown) => void) => {
      let answer!: (v: unknown) => void
      const got = new Promise((r) => (answer = r))
      on(route, () => got)
      return (v) => answer(v)
    }
    const [rules, patch] = [wait('GET /admin/visibility/rules'), wait('PATCH /admin/visibility/rules/2')]
    expect(locked()).toBe(false)
    await click('button', '保存规则')
    expect(locked()).toBe(true)
    rules({ items: [isolation, hiding] })
    await settle()
    expect([locked(), sent('PATCH /admin/visibility/rules/2').length]).toEqual([true, 1])
    patch(Promise.reject(new ApiError(500, 'internal', '服务器出错了，请稍后再试')))
    await shows('服务器出错了')
    expect(locked()).toBe(false)
    expect(pageText()).toContain('编辑规则')
  })

  it('停用和删除先确认，启用不用；出错也重新取列表', async () => {
    on('PATCH /admin/visibility/rules/1', () => ({ ...isolation, enabled: false }))
    on('PATCH /admin/visibility/rules/2', () => ({ ...hiding, enabled: true }))
    on('DELETE /admin/visibility/rules/1', () => {
      throw new ApiError(404, 'not_found', '规则不存在')
    })
    await open(VisibilityPage)
    await inRow('部门隔离', '停用')
    await shows('停用“部门隔离 · 信息技术部 ↔ 综合办公室”后立即失效，相关人员恢复可见；仍被其他启用中的规则限制的除外。')
    expect(sent('PATCH /admin/visibility/rules/1')).toEqual([])
    await click('.el-message-box button', '停用规则')
    expect(sent('PATCH /admin/visibility/rules/1')).toEqual([{ enabled: false }])
    await inRow('人员隐藏', '启用')
    expect(sent('PATCH /admin/visibility/rules/2')).toEqual([{ enabled: true }])
    await inRow('部门隔离', '删除')
    await shows('删除“部门隔离 · 信息技术部 ↔ 综合办公室”后立即失效')
    await vi.waitFor(() => click('.el-message-box button', '删除规则'))
    await shows('规则不存在')
    await vi.waitFor(() => inRow('人员隐藏', '删除'))
    await shows('“人员隐藏 · 赵磊（信息技术部 · 部门主任）”已停用，删除后可见范围不变。')
  })

  it('停用以后部门移到了一起：不能再启用，说明原因', async () => {
    on('GET /admin/visibility/rules', () => ({ items: [{ ...isolation, enabled: false }] }))
    on('PATCH /admin/visibility/rules/1', () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { dept_ids: 'nested' } })
    })
    await open(VisibilityPage)
    await inRow('部门隔离', '启用')
    await shows('两个部门现在是上下级，不能互相隔离，请先编辑或删除这条规则')
  })

  it('预览：看不到的人、命中的规则；规则变了重算', async () => {
    on('GET /admin/visibility/preview', () => ({
      user: { id: 17, display_name: '张伟' }, visible_count: 184, hidden_users: [{ id: 12, display_name: '赵磊' }], no_chat_users: [{ id: 12, display_name: '赵磊' }], matched_rule_ids: [2],
    }))
    on('PATCH /admin/visibility/rules/2', () => hiding)
    await open(VisibilityPage)
    await choose('预览的人员', '张', '张伟')
    // 一次只看一个人：选完就收起，不挡住下面的结果；还能再选别人
    expect(byText('input', '预览的人员').getAttribute('aria-expanded')).toBe('false')
    for (const part of ['能看到184 人', '看不到赵磊', '不能主动单聊同上；同在一个群里时可以在群里交流', '命中规则人员隐藏：赵磊（信息技术部 · 部门主任）']) expect(pageText()).toContain(part)
    on('GET /admin/visibility/preview', () => ({ user: { id: 17, display_name: '张伟' }, visible_count: 185, hidden_users: [], no_chat_users: [], matched_rule_ids: [] }))
    await inRow('人员隐藏', '启用')
    expect(sent('GET /admin/visibility/preview')).toEqual([{ user_id: 17 }, { user_id: 17 }])
    for (const part of ['能看到全部 185 人', '看不到无', '不能主动单聊无', '命中规则无']) expect(pageText()).toContain(part)
  })

  it('字段范围：先取最新的再整体保存；单独设置只换这个字段的', async () => {
    on('PUT /admin/visibility/fields', (d) => d)
    await open(VisibilityPage)
    expect(row('手机号').textContent).toContain('赵磊：不公开')
    const latest = fields({ overrides: [...fields().overrides, { user_id: 21, display_name: '李娜', field: 'office', scope: 'nobody' }] })
    on('GET /admin/visibility/fields', () => latest)
    byText('input', '分机可见范围').closest<HTMLElement>('.el-select__wrapper')!.click()
    await settle()
    await click('.el-select-dropdown__item', '仅本部门')
    expect(sent('PUT /admin/visibility/fields').at(-1)).toEqual({ ...latest, items: latest.items.map((i) => (i.field === 'extension' ? { ...i, scope: 'same_dept' } : i)) })
    await shows('分机的可见范围已改为“仅本部门”')
    await inRow('手机号', '单独设置')
    await click('.el-dialog button', '移除赵磊')
    expect(pageText()).toContain('没有单独设置的人')
    await choose('添加人员', '张', '张伟')
    await click('.el-dialog button', '保存')
    // 去掉“不公开”就是放宽，要确认
    await shows('改完后和他同部门的人都能看到赵磊的手机号。')
    await click('.el-message-box button', '确认放宽')
    expect((sent('PUT /admin/visibility/fields').at(-1) as AdminFieldVisibilityList).overrides).toEqual([latest.overrides[1], { user_id: 17, display_name: '张伟', field: 'phone', scope: 'nobody' }])
    await shows('手机号的单独设置已保存')
  })

  it('字段范围放宽要确认，收窄不用；点取消不保存', async () => {
    on('PUT /admin/visibility/fields', (d) => d)
    await open(VisibilityPage)
    const pick = async (label: string, scope: string): Promise<void> => {
      byText('input', label).closest<HTMLElement>('.el-select__wrapper')!.click()
      await settle()
      await click('.el-select-dropdown__item', scope)
    }
    await pick('手机号可见范围', '全员')
    await shows('改完后全单位都能看到所有人的手机号。')
    await shows('单独设置过的人仍按单独设置。以后可以改回来，但看过的人已经看到了。')
    await click('.el-message-box button', '取消')
    expect(sent('PUT /admin/visibility/fields')).toEqual([])
    expect(row('手机号').querySelector('.el-select')!.textContent).toContain('仅本部门')
    await pick('手机号可见范围', '不公开')
    expect(sent('PUT /admin/visibility/fields')).toHaveLength(1)
  })

  it('单独设置时别人也在改：不同的人合并保存，同一个人不提交、换成最新的', async () => {
    on('PUT /admin/visibility/fields', (d) => d)
    await open(VisibilityPage)
    await inRow('手机号', '单独设置')
    await choose('添加人员', '张', '张伟')
    const list = document.querySelector('.el-dialog .list')!
    const added = { user_id: 21, display_name: '李娜', field: 'phone', scope: 'nobody' }
    let locked: boolean[] = []
    on('GET /admin/visibility/fields', async () => {
      await settle()
      locked = [list.hasAttribute('inert'), (byText('input', '添加人员') as HTMLInputElement).disabled] // 保存完之前不能再改
      return fields({ overrides: [...fields().overrides, added, { user_id: 17, display_name: '张伟', field: 'phone', scope: 'same_dept' }] })
    })
    await click('.el-dialog button', '保存')
    await shows('手机号的可见范围刚被别人改过：“张伟”已换成最新的，你在这一项的修改没有保留，请核对后重新修改')
    expect([...locked, list.hasAttribute('inert')]).toEqual([true, true, false])
    expect(sent('PUT /admin/visibility/fields')).toEqual([])
    await click('.el-dialog button', '取消')
    on('GET /admin/visibility/fields', () => fields())
    await inRow('手机号', '单独设置')
    await choose('添加人员', '张', '张伟')
    on('GET /admin/visibility/fields', () => fields({ overrides: [...fields().overrides, added] }))
    await click('.el-dialog button', '保存')
    expect((sent('PUT /admin/visibility/fields').at(-1) as AdminFieldVisibilityList).overrides.map((o) => o.display_name)).toEqual(['赵磊', '张伟', '李娜'])
  })
})
