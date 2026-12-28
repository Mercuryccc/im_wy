import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { SearchFileHit, SpaceEntry } from '@im/protocol'
import { crumbs, daysLeft, entryRow, fileTime, hitRow, recentRow, sharedRow } from '../rows'

const user = { id: 21, display_name: '李娜' }
const file: SpaceEntry = {
  id: 902,
  space_id: 3,
  parent_id: 0,
  kind: 'file',
  name: '产品需求文档.docx',
  file: { id: 6002, name: '产品需求文档.docx', size: 1153434 },
  kb_status: 'done',
  updated_by: user,
  updated_at: '2026-12-21T02:05:00.000Z',
}
const dir: SpaceEntry = { id: 1201, space_id: 40, parent_id: 0, kind: 'dir', name: '我的文档', file_count: 12, share_count: 2, updated_by: user, updated_at: file.updated_at }

beforeEach(() => vi.useFakeTimers({ now: new Date(2026, 11, 22, 12, 0) }))
afterEach(() => void vi.useRealTimers())

describe('表格的一行', () => {
  it('文件显示大小和知识库状态，文件夹显示里面有多少', () => {
    expect(entryRow(file)).toMatchObject({ dir: false, badge: { cls: 'doc' }, by: '李娜', size: '1.1 MB', last: { text: '已入库', tone: 's-ok' } })
    expect(entryRow({ ...file, kb_status: undefined }).last).toEqual({ text: '—' })
    expect(entryRow(dir)).toMatchObject({ dir: true, size: '—', shares: 2, last: { text: '12 个文件' } })
    expect(entryRow({ ...file, name: '数据', file: { id: 1, size: 0 } })).toMatchObject({ size: '0 B', badge: { cls: 'oth' } })
  })

  it('名称里改变显示方向的控制符去掉', () => {
    const name = '工资表\u202excod.exe'
    expect(entryRow({ ...file, name }).name).toBe('工资表xcod.exe')
    const hit = hitRow({ file: { id: 1, name }, name_highlight: '\uE000工资\uE001表\u202excod.exe' } as never, () => undefined, () => undefined)
    expect([hit.name, hit.parts]).toEqual(['工资表xcod.exe', [{ text: '工资', hit: true }, { text: '表xcod.exe', hit: false }]])
  })

  it('最近使用写所在空间，共享给我写共享人和权限', () => {
    expect(recentRow({ space_name: '信息技术部空间', entry: file }).last).toEqual({ text: '信息技术部空间' })
    const item = { space_id: 40, entry: dir, owner: { id: 9, display_name: '王强' }, shared_at: file.updated_at }
    expect(sharedRow({ ...item, perm: 'edit' })).toMatchObject({ by: '王强', size: '可编辑' })
    expect(sharedRow({ ...item, perm: 'view' }).size).toBe('只能查看')
  })

  it('搜索结果带高亮和位置；看不到的人和空间有说法', () => {
    const hit: SearchFileHit = { file: { id: 6001, name: '技术设计.docx', size: 10 }, name_highlight: '\uE000技术\uE001设计.docx', space_id: 3, entry_id: 901, path: '技术方案/评审', modified_by: 17 }
    const row = hitRow(hit, () => '张伟', () => '信息技术部空间')
    expect(row.parts).toEqual([{ text: '技术', hit: true }, { text: '设计.docx', hit: false }])
    expect(row).toMatchObject({ entryId: 901, by: '张伟', last: { text: '信息技术部空间 / 技术方案 / 评审' } })
    const unknown = hitRow({ ...hit, path: '' }, () => undefined, () => undefined)
    expect(unknown).toMatchObject({ by: '某同事', last: { text: '共享给我' } })
  })

  it('今天、昨天带时刻，更早的只写日期', () => {
    expect(fileTime(new Date(2026, 11, 22, 10, 5).toISOString())).toBe('今天 10:05')
    expect(fileTime(new Date(2026, 11, 21, 18, 30).toISOString())).toBe('昨天 18:30')
    expect(fileTime(new Date(2026, 11, 12, 9, 0).toISOString())).toBe('12 月 12 日')
    expect(fileTime(undefined)).toBe('—')
  })

  it('回收站写还有几天', () => {
    expect(daysLeft(new Date(2027, 0, 21, 12, 0).toISOString())).toBe('30 天后')
    expect(daysLeft(new Date(2026, 11, 23, 11, 0).toISOString())).toBe('不到 1 天')
  })
})

describe('面包屑', () => {
  it('超过三级时收起前面的', () => {
    expect(crumbs([1, 2, 3])).toEqual({ hidden: [], shown: [1, 2, 3] })
    expect(crumbs([1, 2, 3, 4, 5])).toEqual({ hidden: [1, 2, 3], shown: [4, 5] })
  })
})
