import { ApiError } from '@im/core'
import type { AdminFieldVisibilityList, AdminVisibilityRule } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import VisibilityPage from '../org/VisibilityPage.vue'
import { DEPTS, byText, choose, click, open, pageText, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const isolation: AdminVisibilityRule = { id: 1, kind: 'dept_isolation', enabled: true, depts: [{ id: 3, name: '信息技术部' }, { id: 4, name: '综合办公室' }], updated_at: '2026-12-20T01:12:00Z' }
const hiding: AdminVisibilityRule = {
  id: 2, kind: 'user_hidden', enabled: false, hidden_users: [{ id: 12, display_name: '赵磊' }], visible_depts: [{ id: 3, name: '信息技术部' }], visible_users: [{ id: 41, display_name: '周敏' }], updated_at: '2026-12-20T01:12:00Z',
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
    for (const part of ['2 条，1 条启用', '信息技术部 ↔ 综合办公室', '两个部门互相看不到、搜不到，不能发起单聊', '赵磊', '只对信息技术部、周敏可见；其他人看不到，也不能主动发起单聊', '已停用']) expect(pageText()).toContain(part)
    on('GET /admin/visibility/rules', () => ({ items: [] }))
    await open(VisibilityPage)
    expect(pageText()).toContain('没有例外规则，所有人互相可见')
  })

  it('新增部门隔离：另一边不能选同一个部门、它的上级和下级', async () => {
    on('POST /admin/visibility/rules', () => isolation)
    await open(VisibilityPage)
    await click('button', '保存规则')
    await shows('请选择两个部门')
    await dept('部门 A', '网络与安全组')
    byText('input', '部门 B').closest<HTMLElement>('.el-select__wrapper')!.click()
    await settle()
    const off = [...document.querySelectorAll('.el-popper:not([style*="display: none"]) .el-tree .el-select-dropdown__item.is-disabled')].map((e) => e.textContent!.trim())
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
    await click('button', '保存规则')
    expect(sent('POST /admin/visibility/rules')).toEqual([{ kind: 'user_hidden', hidden_user_ids: [17], visible_dept_ids: [4], visible_user_ids: [] }])
    await shows('有部门已经不存在了，请重新选')
  })

  it('编辑：带出原来的内容，类型不能改；取消回到新增', async () => {
    on('PATCH /admin/visibility/rules/2', () => hiding)
    await open(VisibilityPage)
    await inRow('人员隐藏', '编辑')
    expect(pageText()).toContain('编辑规则')
    expect((byText('.seg button', '部门隔离') as HTMLButtonElement).disabled).toBe(true)
    await click('button', '保存规则')
    expect(sent('PATCH /admin/visibility/rules/2')).toEqual([{ hidden_user_ids: [12], visible_dept_ids: [3], visible_user_ids: [41] }])
    await shows('规则已保存，启用后生效')
    expect(pageText()).toContain('新增规则')
    await inRow('部门隔离', '编辑')
    await click('button', '取消')
    expect(pageText()).toContain('新增规则')
    expect(document.querySelector('.pair .el-select__selected-item:not(.is-transparent) span')?.textContent ?? '').not.toContain('信息技术部')
  })

  it('编辑时别人刚改过这条规则：不提交，换成最新的列表', async () => {
    await open(VisibilityPage)
    await inRow('人员隐藏', '编辑')
    on('GET /admin/visibility/rules', () => ({ items: [isolation, { ...hiding, visible_users: [] }] }))
    await click('button', '保存规则')
    await shows('这条规则刚被别人改过，已换成最新的，请重新编辑')
    expect(sent('PATCH /admin/visibility/rules/2')).toEqual([])
    expect(pageText()).toContain('新增规则')
    expect(row('人员隐藏').textContent).toContain('只对信息技术部可见')
  })

  it('停用和删除先确认，启用不用；出错也重新取列表', async () => {
    on('PATCH /admin/visibility/rules/1', () => ({ ...isolation, enabled: false }))
    on('PATCH /admin/visibility/rules/2', () => ({ ...hiding, enabled: true }))
    on('DELETE /admin/visibility/rules/1', () => {
      throw new ApiError(404, 'not_found', '规则不存在')
    })
    await open(VisibilityPage)
    await inRow('部门隔离', '停用')
    await shows('停用后立即失效：部门隔离 · 信息技术部 ↔ 综合办公室 不再生效，相关人员恢复全员可见。')
    expect(sent('PATCH /admin/visibility/rules/1')).toEqual([])
    await click('.el-message-box button', '停用规则')
    expect(sent('PATCH /admin/visibility/rules/1')).toEqual([{ enabled: false }])
    await inRow('人员隐藏', '启用')
    expect(sent('PATCH /admin/visibility/rules/2')).toEqual([{ enabled: true }])
    await inRow('部门隔离', '删除')
    await shows('删除后立即失效')
    await vi.waitFor(() => click('.el-message-box button', '删除规则'))
    await shows('规则不存在')
    expect(sent('GET /admin/visibility/rules')).toHaveLength(4)
  })

  it('预览：看不到的人、命中的规则；规则变了重算', async () => {
    on('GET /admin/visibility/preview', () => ({
      user: { id: 17, display_name: '张伟' }, visible_count: 184, hidden_users: [{ id: 12, display_name: '赵磊' }], no_chat_users: [{ id: 12, display_name: '赵磊' }], matched_rule_ids: [2],
    }))
    on('PATCH /admin/visibility/rules/2', () => hiding)
    await open(VisibilityPage)
    await choose('预览的人员', '张', '张伟')
    for (const part of ['能看到184 人', '看不到赵磊', '不能主动单聊同上；同在一个群里时可以在群里交流', '命中规则人员隐藏：赵磊']) expect(pageText()).toContain(part)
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
    expect((sent('PUT /admin/visibility/fields').at(-1) as AdminFieldVisibilityList).overrides).toEqual([latest.overrides[1], { user_id: 17, display_name: '张伟', field: 'phone', scope: 'nobody' }])
    await shows('手机号的单独设置已保存')
  })
})
