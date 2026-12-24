import { ApiError } from '@im/core'
import type { AdminRegistration } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import UsersPage from '../org/UsersPage.vue'
import { DEPTS, byText, click, fill, open, pageText, reset, settle, shows, user } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const reg = (over: Partial<AdminRegistration> = {}): AdminRegistration => ({
  id: 7, version: 2, status: 'pending', name: '郑浩', username: 'CW0021', dept: { id: 33, name: '网络与安全组' }, title: '会计', phone: '13900000021',
  note: '新入职', platform: 'windows', ip: '192.0.2.47', submitted_at: '2026-12-20T01:12:00Z', ...over,
})
const done = reg({ id: 5, name: '吕佳', status: 'rejected', reviewer: { id: 9, display_name: '王强' }, reviewed_at: '2026-12-11T01:41:00Z', reject_reason: '重复注册' })
const tab = (label: string): HTMLElement => [...document.querySelectorAll<HTMLElement>('[role="tab"]')].find((t) => t.textContent!.trim().startsWith(label))!
const show = async (): Promise<void> => {
  tab('注册审核').click()
  await settle()
}
const inDialog = (text: string): Promise<void> => click('.el-dialog button', text)

describe('注册审核', () => {
  beforeEach(() => {
    reset()
    on('GET /admin/depts', () => ({ items: DEPTS }))
    on('GET /admin/users', () => ({ items: [user()], total: 1 }))
    on('GET /admin/registrations', () => ({ items: [reg(), done], total: 2, pending_count: 1 }))
  })

  it('页签上显示待审核数；手机号打码；待审核和处理过的分开列；切换页签不重新查', async () => {
    await open(UsersPage)
    expect([tab('人员').textContent!.trim(), tab('注册审核').textContent!.trim()]).toEqual(['人员8', '注册审核1'])
    await show()
    for (const part of ['1 条待审核', '信息技术部 / 网络与安全组', '139****0021', 'CW0021', '近 30 天 · 1 条', '已拒绝', '重复注册', '查看操作日志']) expect(pageText()).toContain(part)
    expect(pageText()).not.toContain('13900000021')
    tab('人员').click()
    await show()
    expect(sent('GET /admin/registrations')).toEqual([{ page: 1, page_size: 100 }])
    expect(sent('GET /admin/users')).toHaveLength(1)
  })

  it('通过：带上看到的版本，之后人员列表和申请都重新取', async () => {
    on('POST /admin/registrations/7/approve', () => reg({ status: 'approved' }))
    await open(UsersPage)
    await show()
    on('GET /admin/registrations', () => ({ items: [reg({ status: 'approved' }), done], total: 2, pending_count: 0 }))
    await click('button', '通过')
    expect(sent('POST /admin/registrations/7/approve')).toEqual([{ version: 2 }])
    await shows('已通过郑浩的申请，账号已开通')
    expect(pageText()).toContain('没有待审核的申请')
    expect(tab('注册审核').textContent!.trim()).toBe('注册审核')
    expect(sent('GET /admin/users')).toHaveLength(2)
  })

  it('拒绝：先弹窗，可以写原因', async () => {
    on('POST /admin/registrations/7/reject', () => reg({ status: 'rejected' }))
    await open(UsersPage)
    await show()
    await click('button', '拒绝')
    await shows('申请 信息技术部 / 网络与安全组 · 会计 · 139****0021')
    expect(sent('POST /admin/registrations/7/reject')).toEqual([])
    await fill('例如：部门信息不符，请先联系人事部核实', ' 请先联系人事部 ')
    await inDialog('拒绝申请')
    expect(sent('POST /admin/registrations/7/reject')).toEqual([{ version: 2, reason: '请先联系人事部' }])
    await shows('已拒绝郑浩的申请')
  })

  it('申请人刚改过：提示并换成最新内容；其他错误留在原处', async () => {
    on('POST /admin/registrations/7/approve', () => {
      throw new ApiError(409, 'registration_reviewed', '申请已被处理或刚修改过，请刷新')
    })
    await open(UsersPage)
    await show()
    on('GET /admin/registrations', () => ({ items: [reg({ version: 3, title: '出纳' })], total: 1, pending_count: 1 }))
    await click('button', '通过')
    await shows('申请已被处理或刚修改过，请刷新')
    expect(pageText()).toContain('出纳')
    on('POST /admin/registrations/7/reject', () => {
      throw new ApiError(500, 'internal', '服务器出错了，请稍后再试')
    })
    await click('button', '拒绝')
    await inDialog('拒绝申请')
    await shows('服务器出错了，请稍后再试')
    expect(byText('.el-dialog button', '拒绝申请')).toBeTruthy()
    expect(document.querySelector<HTMLTextAreaElement>('.el-dialog textarea')!.disabled).toBe(false)
    expect(sent('GET /admin/registrations')).toHaveLength(2)
  })

  it('超过一页：这一页没有的写明在哪一页，不说没有；处理时关不掉弹窗', async () => {
    on('GET /admin/registrations', (q: { page: number }) => (q.page === 1 ? { items: [reg()], total: 160, pending_count: 120 } : { items: [done], total: 160, pending_count: 120 }))
    let finish: (v: unknown) => void = () => undefined
    on('POST /admin/registrations/7/reject', () => new Promise((r) => (finish = r)))
    await open(UsersPage)
    await show()
    await shows('处理过的在后面的页，请往后翻')
    await click('button', '拒绝')
    await inDialog('拒绝申请')
    expect((byText('.el-dialog button', '取消') as HTMLButtonElement).disabled).toBe(true)
    expect(document.querySelector<HTMLTextAreaElement>('.el-dialog textarea')!.disabled).toBe(true)
    finish(reg({ status: 'rejected' }))
    await shows('已拒绝郑浩的申请')
    await click('.panel .el-pager li', '2')
    await shows('待审核的申请在前面的页，请往前翻')
    expect(pageText()).not.toContain('近 30 天没有处理过申请')
  })

  it('没有取到：不说没有申请，可以重新加载；翻页没取到时不留上一页的', async () => {
    const down = (): never => {
      throw new ApiError(429, 'rate_limited', '操作太频繁，请稍后再试')
    }
    on('GET /admin/registrations', down)
    await open(UsersPage)
    await show()
    expect(pageText()).toContain('没有取到注册申请')
    for (const wrong of ['没有待审核的申请', '近 30 天没有处理过申请', '0 条']) expect(pageText()).not.toContain(wrong)
    on('GET /admin/registrations', () => ({ items: [reg()], total: 160, pending_count: 120 }))
    await click('button', '重新加载')
    expect(pageText()).toContain('120 条待审核')
    on('GET /admin/registrations', down)
    await click('.panel .el-pager li', '2')
    expect(pageText()).not.toContain('郑浩')
    expect(sent('GET /admin/registrations')).toHaveLength(3)
  })

  it('部门管理员看不到操作日志的入口', async () => {
    await open(UsersPage, {}, 'dept_admin', [3])
    await show()
    expect(pageText()).toContain('自助注册申请')
    expect(pageText()).not.toContain('查看操作日志')
  })
})
