import { ApiError } from '@im/core'
import type { Space, SpaceQuotaListQuery } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SpaceList from '../org/SpaceList.vue'
import { byText, click, fill, open, pageText, reset, settle, shows, typeConfirm } from './fake'
import { calls, on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const GB = 1024 ** 3
const LIST = 'GET /spaces/quotas'
const space = (id: number, name: string, more: Partial<Space> = {}): Space => ({
  id, name, kind: 'dept', state: 'active', member_count: 23, quota_bytes: 200 * GB, used_bytes: 10 * GB, created_at: new Date(2026, 11, 1, 9).toISOString(), ...more,
})
const personal = (id: number, no: string, more: Partial<Space> = {}): Space =>
  space(id, '王强的个人空间', { kind: 'personal', owner: { id, display_name: '王强' }, owner_username: no, member_count: 1, quota_bytes: 5 * GB, ...more })
const old = personal(66, 'IT0035', { state: 'owner_disabled', used_bytes: 2 * GB })
const row = (text: string): HTMLElement => [...document.querySelectorAll<HTMLElement>('.el-table__row')].find((r) => r.textContent!.includes(text))!
const press = async (text: string, name: string): Promise<void> => {
  [...row(text).querySelectorAll('button')].find((b) => b.textContent!.trim() === name)!.click()
  await settle()
}
const inBox = (text: string): Promise<void> => click('.el-message-box button', text)
const typeName = (text: string): Promise<void> => typeConfirm(text, '彻底删除')

describe('全部空间', () => {
  beforeEach(() => {
    reset()
    on('GET /admin/depts', () => ({ items: [{ id: 1, name: '本单位', parent_id: 0, sort: 0 }, { id: 3, name: '信息技术部', parent_id: 1, sort: 0 }, { id: 5, name: '综合组', parent_id: 3, sort: 0 }] }))
    on(LIST, () => ({ items: [personal(9, 'IT0021', { used_bytes: 5 * GB }), old, space(5, '综合组空间', { dept: { id: 5, name: '综合组' } }), space(3, '信息技术部空间', { dept: { id: 3, name: '信息技术部' }, used_bytes: GB })] }))
  })

  it('同名的写工号或上级部门；写明已满和比例；正常的空间不能删', async () => {
    await open(SpaceList)
    expect(row('IT0021').textContent).toContain('5 GB / 5 GB已满')
    expect(row('IT0035').textContent).toContain('2 GB / 5 GB40%主人已停用')
    expect(row('综合组空间').textContent).toContain('信息技术部 / 综合组')
    expect(row('信息技术部空间').textContent).toContain('1 GB / 200 GB不到 1%正常')
    expect(['IT0021', 'IT0035', '综合组空间'].map((t) => row(t).textContent!.includes('删除'))).toEqual([false, true, false])
    expect(pageText()).toContain('共 4 个')
  })

  it('换条件重新取第一页；加载更多接在后面，重复的只留一行', async () => {
    on<SpaceQuotaListQuery>(LIST, (q) => (q.cursor ? { items: [old, space(8, '第二页空间')] } : { items: [personal(9, 'IT0021'), old], next_cursor: 'c1' }))
    await open(SpaceList)
    await fill('搜索空间', ' 王强 ')
    await click('button', '加载更多')
    expect(sent(LIST)).toEqual([{ limit: 20 }, { limit: 20, keyword: '王强' }, { limit: 20, keyword: '王强', cursor: 'c1' }])
    expect([...document.querySelectorAll('.el-table__row')].map((r) => r.querySelector('.name')!.textContent)).toEqual(['王强的个人空间IT0021', '王强的个人空间IT0035', '第二页空间'])
    expect(pageText()).not.toContain('加载更多')
    on(LIST, () => {
      throw new ApiError(429, 'rate_limited', '操作太频繁，请稍后再试')
    })
    await click('button', '刷新')
    expect(pageText()).toContain('空间没有取到，请点“刷新”重试')
  })

  it('调整容量：没有改不能保存；比已用的小要再确认；没连上时弹窗留着', async () => {
    on<{ quota_bytes: number }>('PUT /spaces/9/quota', (b) => personal(9, 'IT0021', { used_bytes: 5 * GB, quota_bytes: b.quota_bytes }))
    await open(SpaceList)
    await press('IT0021', '调整容量')
    await shows('“王强的个人空间”（IT0021）已用 5 GB，现在的容量是 5 GB')
    expect((byText('.el-dialog button', '调整') as HTMLButtonElement).disabled).toBe(true)
    await fill('新的容量（GB）', '3')
    await click('.el-dialog button', '调整')
    await shows('不能再上传，直到已用降到 3 GB 以下')
    await inBox('取消')
    expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
    on('PUT /spaces/9/quota', () => {
      throw new ApiError(500, 'internal', '服务器出错了，请稍后再试')
    })
    await fill('新的容量（GB）', '20')
    await click('.el-dialog button', '调整')
    await shows('服务器出错了')
    on<{ quota_bytes: number }>('PUT /spaces/9/quota', (b) => personal(9, 'IT0021', { used_bytes: 5 * GB, quota_bytes: b.quota_bytes }))
    await click('.el-dialog button', '调整')
    await shows('容量已调整为 20 GB')
    expect(sent('PUT /spaces/9/quota')).toEqual([{ quota_bytes: 20 * GB }, { quota_bytes: 20 * GB }])
    expect(row('IT0021').textContent).toContain('5 GB / 20 GB25%')
  })

  it('删除无人管理的空间：说明后果，输入名称才能删；做完留在原来的行', async () => {
    on('DELETE /spaces/66', () => undefined)
    await open(SpaceList)
    await press('IT0035', '删除')
    await shows('彻底删除“王强的个人空间”（IT0035）？')
    await shows('现在共 2 GB）从服务器删除，不能恢复')
    await shows('以后恢复这个账号，文件也找不回来')
    await typeName('王强')
    await shows('输入不一致')
    expect(sent('DELETE /spaces/66')).toEqual([])
    await typeName('王强的个人空间')
    await shows('已删除“王强的个人空间”（IT0035）')
    expect(row('IT0035').textContent).toContain('已删除')
    expect(row('IT0035').querySelectorAll('button')).toHaveLength(0)
    expect(pageText()).toContain('共 3 个')
    expect(sent(LIST)).toHaveLength(3) // 打开列表、点“删除”、确认以后各一次
  })

  it('删除前取最新的：确认框写现在的大小；确认框开着时又多了文件、恢复使用、没有了的都不删', async () => {
    let now: Space[] = [{ ...old, used_bytes: 0 }]
    on(LIST, () => ({ items: now }))
    on('DELETE /spaces/66', () => undefined)
    await open(SpaceList)
    now = [{ ...old, used_bytes: 3 * GB }]
    await press('IT0035', '删除')
    await shows('现在共 3 GB）从服务器删除，不能恢复')
    now = [{ ...old, used_bytes: 4 * GB }]
    await typeName('王强的个人空间')
    await shows('“王强的个人空间”（IT0035）里又有了新的文件，现在共 4 GB，请核对后再删除')
    expect(row('IT0035').textContent).toContain('4 GB / 5 GB')
    now = [{ ...old, state: 'active' }]
    await press('IT0035', '删除')
    await shows('“王强的个人空间”（IT0035）已经恢复正常使用，不能删除')
    expect(row('IT0035').textContent).not.toContain('删除')
    now = [old]
    await click('button', '刷新')
    now = []
    await press('IT0035', '删除')
    await shows('没有找到“王强的个人空间”（IT0035）')
    expect(calls.filter((c) => c.method === 'DELETE')).toEqual([])
  })

  it('同名的已解散群空间：列表和确认框都写空间编号、建立时间和成员数，删的是点的那一个', async () => {
    const group = (id: number, day: number, members: number): Space =>
      space(id, '项目  周会群空间', { kind: 'group', conv_id: id + 100, state: 'group_dissolved', member_count: members, used_bytes: 3 * GB, created_at: new Date(2026, 10, day, 9).toISOString() })
    on(LIST, () => ({ items: [group(71, 2, 7), group(72, 9, 5), space(73, '综合组空间', { dept: { id: 50, name: '综合组' }, state: 'dept_deleted' })] }))
    on('DELETE /spaces/72', () => undefined)
    await open(SpaceList)
    expect(row('空间编号 73').textContent).toContain('部门已删除')
    await press('空间编号 72', '删除')
    await shows('彻底删除“项目 周会群空间”（空间编号 72）？')
    await shows('建立于 2026-11-09 09:00，成员 5 人。')
    await typeName('项目 周会群空间') // 网页把连着的空格显示成一个
    await shows('已删除“项目 周会群空间”（空间编号 72）')
    expect(calls.filter((c) => c.method === 'DELETE').map((c) => c.path)).toEqual(['/spaces/72'])
  })

  it('调整容量：打开和提交时都取最新的；已用涨了要确认，别人改过容量就不提交', async () => {
    let now = space(3, '信息技术部空间', { dept: { id: 3, name: '信息技术部' }, used_bytes: 46 * GB })
    on<SpaceQuotaListQuery>(LIST, (q) => (q.limit === 20 ? { items: [now] } : q.cursor ? { items: [now] } : { items: [space(8, '信息技术部空间')], next_cursor: 'c1' }))
    on<{ quota_bytes: number }>('PUT /spaces/3/quota', (b) => (now = { ...now, quota_bytes: b.quota_bytes }))
    await open(SpaceList)
    now = { ...now, used_bytes: 120 * GB }
    await press('信息技术部空间', '调整容量')
    await shows('已用 120 GB，现在的容量是 200 GB')
    expect(sent(LIST).slice(1)).toEqual([{ kind: 'dept', keyword: '信息技术部空间', limit: 200 }, { kind: 'dept', keyword: '信息技术部空间', limit: 200, cursor: 'c1' }])
    await fill('新的容量（GB）', '300')
    now = { ...now, quota_bytes: 500 * GB }
    await click('.el-dialog button', '调整')
    await shows('容量刚被别人改过，现在是 500 GB，请核对后再调整')
    await shows('现在的容量是 500 GB')
    expect(sent('PUT /spaces/3/quota')).toEqual([])
    now = { ...now, used_bytes: 310 * GB }
    await click('.el-dialog button', '调整')
    await shows('已经用了 310 GB')
    expect((byText('.el-dialog button', '取消') as HTMLButtonElement).disabled).toBe(true)
    now = { ...now, quota_bytes: 400 * GB } // 确认框开着时又被改了
    await inBox('仍然调整')
    await shows('现在是 400 GB，请核对后再调整')
    expect(sent('PUT /spaces/3/quota')).toEqual([])
    await click('.el-dialog button', '调整')
    await vi.waitFor(() => inBox('仍然调整'))
    await shows('容量已调整为 300 GB')
    expect(sent('PUT /spaces/3/quota')).toEqual([{ quota_bytes: 300 * GB }])
  })

  it('调整容量：刚改了名或被删除的找不到，提示重新取列表', async () => {
    await open(SpaceList)
    on(LIST, () => ({ items: [] }))
    await press('综合组空间', '调整容量')
    await shows('没有找到“综合组空间”（信息技术部 / 综合组），可能刚改了名或被删除，请点“刷新”重新取列表')
    expect(() => byText('.el-dialog button', '调整')).toThrow()
  })

  it('删除时账号刚恢复：显示服务端的说明，这一行变回正常', async () => {
    on('DELETE /spaces/66', () => {
      throw new ApiError(409, 'conflict', '空间还在正常使用，不能删除', { state: 'active' })
    })
    await open(SpaceList)
    await press('IT0035', '删除')
    await typeName('王强的个人空间')
    await shows('空间还在正常使用，不能删除')
    expect(row('IT0035').textContent).toContain('正常')
    expect(row('IT0035').textContent).not.toContain('删除')
  })
})
