import { describe, expect, it } from 'vitest'
import type { OrgContact, OrgSyncResponse } from '@im/protocol'
import { OrgBook, primaryMembership } from './contacts'

function user(partial: Partial<OrgContact> & { id: number; display_name: string }): OrgContact {
  return { username: `IT${String(partial.id).padStart(4, '0')}`, pinyin: partial.display_name, pinyin_initials: 'x', ...partial }
}

// tygo 把可空的 parent_id 生成为可选 number，服务端对顶级部门实际输出 null
const ROOT = null as unknown as number

/** org.md 全量示例的形状：本单位 → 信息技术部 → 运维组；财务部与信息技术部隔离。 */
const FULL: OrgSyncResponse = {
  mode: 'full',
  version: 'o_12873_5f2a',
  depts: [
    { id: 1, parent_id: ROOT, name: '本单位', sort: 0, group_conv_id: 3001 },
    { id: 3, parent_id: 1, name: '信息技术部', sort: 2, leader_ids: [12, 21], group_conv_id: 3003 },
    { id: 32, parent_id: 3, name: '运维组', sort: 2, group_conv_id: 3032 },
    { id: 31, parent_id: 3, name: '网络与安全组', sort: 1 },
  ],
  users: [
    user({ id: 9, display_name: '王强', pinyin: 'wangqiang', pinyin_initials: 'wq', depts: [{ dept_id: 32, title: '系统管理员', primary: true, sort: 1 }], extension: '8021' }),
    user({ id: 21, display_name: '李娜', pinyin: 'lina', pinyin_initials: 'ln', depts: [{ dept_id: 3, title: '部门副主任', primary: true, sort: 2 }, { dept_id: 4, title: '部门副主任', sort: 5 }], restricted: ['phone'] }),
    user({ id: 12, display_name: '赵磊', pinyin: 'zhaolei', pinyin_initials: 'zl', depts: [{ dept_id: 3, title: '部门主任', primary: true, sort: 1 }] }),
    user({ id: 19, display_name: '吴昊', pinyin: 'wuhao', pinyin_initials: 'wh', depts: [{ dept_id: 32, title: '运维工程师', primary: true, sort: 9 }], disabled: true }),
    user({ id: 40, display_name: '同群的人', depts: undefined, limited: true }),
  ],
  removed_dept_ids: [],
  removed_user_ids: [],
}

describe('OrgBook', () => {
  it('全量同步后可以按部门取成员：连同下级、只列直属，不含已停用和 limited 的人', () => {
    const book = new OrgBook()
    book.apply(FULL)
    expect(book.version).toBe('o_12873_5f2a')
    expect(book.membersOf(3).map((u) => u.display_name)).toEqual(['赵磊', '李娜', '王强']) // 直属的在前，再按拼音
    expect(book.membersOf(3, { includeSub: false }).map((u) => u.display_name)).toEqual(['赵磊', '李娜'])
    expect(book.membersOf(1)).toHaveLength(3) // 全单位
    expect(book.memberCount(3)).toBe(3)
    expect(book.leaders(3).map((u) => u.display_name)).toEqual(['赵磊', '李娜'])
  })

  it('兼任的人按在这个部门的排序排，不因为主部门在别处就靠后；按群找到部门', () => {
    const book = new OrgBook()
    book.apply({ ...FULL, users: [
      user({ id: 50, display_name: '戊', depts: [{ dept_id: 32, title: '会计', primary: true, sort: 9 }] }),
      user({ id: 51, display_name: '丁', depts: [{ dept_id: 3, title: '副主任', primary: true, sort: 1 }, { dept_id: 32, title: '主任', sort: 1 }] }),
    ] })
    expect(book.membersOf(32).map((u) => u.display_name)).toEqual(['丁', '戊'])
    expect([book.deptOfGroup(3032)?.name, book.deptOfGroup(99)]).toEqual(['运维组', undefined])
  })

  it('部门树、路径与下级', () => {
    const book = new OrgBook()
    book.apply(FULL)
    expect(book.childrenOf(null).map((d) => d.name)).toEqual(['本单位'])
    expect(book.childrenOf(3).map((d) => d.name)).toEqual(['网络与安全组', '运维组'])
    expect(book.deptPath(32).map((d) => d.name)).toEqual(['本单位', '信息技术部', '运维组'])
    expect(book.deptAndDescendants(1)).toEqual([1, 3, 31, 32])
  })

  it('增量：按 id 覆盖、删除 removed，版本号更新', () => {
    const book = new OrgBook()
    book.apply(FULL)
    book.apply({
      mode: 'delta',
      version: 'o_12880_5f2a',
      depts: [],
      users: [user({ id: 9, display_name: '王强（改名）', pinyin: 'wangqiang', depts: [{ dept_id: 3, title: '部门主任', primary: true, sort: 1 }] })],
      removed_dept_ids: [32],
      removed_user_ids: [12],
    })
    expect(book.version).toBe('o_12880_5f2a')
    expect(book.userName(9)).toBe('王强（改名）')
    expect(book.userName(12)).toBeUndefined()
    expect(book.dept(32)).toBeUndefined()
    expect(book.membersOf(3).map((u) => u.display_name)).toEqual(['王强（改名）', '李娜'])
  })

  it('检索按姓名、全拼、首字母、工号、分机，命中靠前的排在前面；已停用的人搜不到', () => {
    const book = new OrgBook()
    book.apply(FULL)
    expect(book.search('王强').map((u) => u.id)).toEqual([9])
    expect(book.search('wangqiang').map((u) => u.id)).toEqual([9])
    expect(book.search('wq').map((u) => u.id)).toEqual([9])
    expect(book.search('IT0009').map((u) => u.id)).toEqual([9])
    expect(book.search('8021').map((u) => u.id)).toEqual([9])
    expect(book.search('wuhao')).toEqual([]) // 已停用
    expect(book.search('同群')).toEqual([]) // limited
    expect(book.search('  ')).toEqual([])
    // 姓名开头的排在包含的前面
    expect(book.search('娜').map((u) => u.id)).toEqual([21])
  })

  it('本人资料以 /org/me 为准，登出清空', () => {
    const book = new OrgBook()
    book.apply(FULL)
    book.setMe(user({ id: 9, display_name: '王强', phone: '13800001024', depts: [{ dept_id: 32, title: '系统管理员', primary: true, sort: 1 }] }))
    expect(book.me?.phone).toBe('13800001024')
    expect(primaryMembership(book.me!)).toMatchObject({ dept_id: 32, title: '系统管理员', primary: true })
    book.clear()
    expect(book.me).toBeUndefined()
    expect(book.version).toBeUndefined()
    expect(book.user(9)).toBeUndefined()
  })
})
