/**
 * 通讯录簿（主界面、通讯录、会话列表与文本聊天交付项）：
 * 保存 GET /api/v1/org/contacts/sync 的全量或增量结果，供通讯录显示、联系人检索、
 * 历史消息与已读名单的姓名显示。浏览器端放内存、不落盘（计划：浏览器端不把消息写进本地存储）；
 * 桌面端的持久化由「本地加密库、登录态与本地搜索」做。
 *
 * 规则（docs/api/http/org.md）：
 * - 检索按姓名、全拼、首字母、工号、分机匹配，拼音由服务端下发，客户端不自己转换；
 * - 已停用的人留在簿里（历史消息要显示姓名），但不出现在成员列表和搜索里，也不能发起单聊；
 * - limited（不在可见范围内、但同在某个会话里）的人只有姓名，同样不进成员列表和搜索。
 */
import type { OrgContact, OrgDept, OrgMembership, OrgSyncResponse } from '@im/protocol'

function compareText(a: string | undefined, b: string | undefined): number {
  const x = a ?? ''
  const y = b ?? ''
  return x < y ? -1 : x > y ? 1 : 0
}

/** 主部门（决定通讯录里的默认位置）。 */
export function primaryMembership(user: OrgContact): OrgMembership | undefined {
  return user.depts?.find((m) => m.primary) ?? user.depts?.[0]
}

/** 在某个部门里的职务与排序；不在这个部门时返回 undefined。 */
export function membershipIn(user: OrgContact, deptId: number): OrgMembership | undefined {
  return user.depts?.find((m) => m.dept_id === deptId)
}

/** 出现在成员列表和搜索里的人（已停用、limited 的不算）。 */
export function isListedUser(user: OrgContact | undefined): user is OrgContact {
  return !!user && !user.disabled && !user.limited
}

export class OrgBook {
  private readonly depts = new Map<number, OrgDept>()
  private readonly users = new Map<number, OrgContact>()
  private versionValue: string | undefined
  private meValue: OrgContact | undefined

  /** 最近一次同步返回的版本；下次同步作为 since 传回。 */
  get version(): string | undefined {
    return this.versionValue
  }

  get me(): OrgContact | undefined {
    return this.meValue
  }

  /** 应用同步结果：全量整体替换，增量按 id 覆盖并删除 removed_*。 */
  apply(res: OrgSyncResponse): void {
    if (res.mode === 'full') {
      this.depts.clear()
      this.users.clear()
    }
    for (const dept of res.depts ?? []) this.depts.set(dept.id, dept)
    for (const user of res.users ?? []) this.users.set(user.id, user)
    for (const id of res.removed_dept_ids ?? []) this.depts.delete(id)
    for (const id of res.removed_user_ids ?? []) this.users.delete(id)
    this.versionValue = res.version
    const meId = this.meValue?.id
    this.meValue = meId === undefined ? undefined : this.users.get(meId)
  }

  /** 本人资料（GET /org/me，不做字段可见范围过滤）；同步结果里的本人以它为准。 */
  setMe(contact: OrgContact | undefined): void {
    this.meValue = contact
    if (contact) this.users.set(contact.id, contact)
  }

  /** 整本导出，桌面端存进本地库；用 apply、setMe 读回来。 */
  dump(): { sync: OrgSyncResponse; me?: OrgContact } | undefined {
    if (this.versionValue === undefined) return undefined
    return { sync: { mode: 'full', version: this.versionValue, depts: [...this.depts.values()], users: [...this.users.values()], removed_dept_ids: [], removed_user_ids: [] }, me: this.meValue }
  }

  /** 登出或远程擦除时清空。 */
  clear(): void {
    this.depts.clear()
    this.users.clear()
    this.versionValue = undefined
    this.meValue = undefined
  }

  dept(id: number): OrgDept | undefined {
    return this.depts.get(id)
  }

  /** 这个群是哪个部门的部门群；不是部门群、或部门对你不可见时没有。 */
  deptOfGroup(convId: number): OrgDept | undefined {
    for (const dept of this.depts.values()) if (dept.group_conv_id === convId) return dept
    return undefined
  }

  user(id: number): OrgContact | undefined {
    return this.users.get(id)
  }

  /** 显示姓名；取不到返回 undefined（调用方决定显示“某同事”）。 */
  userName(id: number): string | undefined {
    return this.users.get(id)?.display_name
  }

  /** 同级部门按 sort 再按 id 排序；顶级部门的 parent_id 为 null 或 undefined。 */
  childrenOf(parentId: number | null): OrgDept[] {
    const out: OrgDept[] = []
    for (const dept of this.depts.values()) {
      if ((dept.parent_id ?? null) === parentId) out.push(dept)
    }
    return out.sort((a, b) => a.sort - b.sort || a.id - b.id)
  }

  /** 从根到本部门的路径（面包屑、群设置的部门群说明）。 */
  deptPath(id: number): OrgDept[] {
    const path: OrgDept[] = []
    const seen = new Set<number>()
    let current = this.depts.get(id)
    while (current && !seen.has(current.id)) {
      seen.add(current.id)
      path.unshift(current)
      current = current.parent_id == null ? undefined : this.depts.get(current.parent_id)
    }
    return path
  }

  /** 本部门和全部下级部门（含自己）；对你不可见的下级不在簿里，所以不会有断开的枝。 */
  deptAndDescendants(id: number): number[] {
    const out: number[] = [id]
    for (let i = 0; i < out.length; i++) {
      for (const child of this.childrenOf(out[i]!)) out.push(child.id)
    }
    return out
  }

  /** 部门的成员（默认连同下级部门，一人多部门只出现一次）：本部门直属的在前，再按部门内排序和拼音；不含已停用和 limited 的人。 */
  membersOf(deptId: number, options: { includeSub?: boolean } = {}): OrgContact[] {
    const scope = new Set(options.includeSub === false ? [deptId] : this.deptAndDescendants(deptId))
    const rows: Array<{ user: OrgContact; direct: boolean; membership: OrgMembership }> = []
    for (const user of this.users.values()) {
      if (!isListedUser(user)) continue
      // 本部门直属的归属优先，否则取范围内第一个归属
      const direct = membershipIn(user, deptId)
      const membership = direct ?? user.depts?.find((m) => scope.has(m.dept_id))
      if (membership) rows.push({ user, direct: !!direct, membership })
    }
    return rows
      .sort(
        (a, b) =>
          Number(b.direct) - Number(a.direct) ||
          a.membership.sort - b.membership.sort ||
          compareText(a.user.pinyin, b.user.pinyin) ||
          a.user.id - b.user.id,
      )
      .map((r) => r.user)
  }

  /** 对当前用户可见的人数（本部门及下级，去重）；原型通讯录部门树与表头的人数。 */
  memberCount(deptId: number): number {
    return this.membersOf(deptId).length
  }

  /** 部门领导（后台维护；第一个是部门负责人）；已停用的跳过。 */
  leaders(deptId: number): OrgContact[] {
    const ids = this.depts.get(deptId)?.leader_ids ?? []
    return ids.map((id) => this.users.get(id)).filter(isListedUser)
  }

  /**
   * 检索联系人：姓名、全拼、首字母、工号、分机。结果按命中方式排序
   * （姓名或拼音靠前的在前），同一种命中按拼音；不含已停用和 limited 的人。
   */
  search(query: string, limit?: number): OrgContact[] {
    const q = query.trim().toLowerCase()
    if (!q) return []
    const hits: Array<{ user: OrgContact; rank: number }> = []
    for (const user of this.users.values()) {
      if (!isListedUser(user)) continue
      const rank = searchRank(user, q)
      if (rank >= 0) hits.push({ user, rank })
    }
    hits.sort((a, b) => a.rank - b.rank || compareText(a.user.pinyin, b.user.pinyin) || a.user.id - b.user.id)
    const list = hits.map((h) => h.user)
    return limit === undefined ? list : list.slice(0, limit)
  }
}

/** 命中方式 → 排序权重；不命中返回 -1。 */
function searchRank(user: OrgContact, q: string): number {
  const name = user.display_name.toLowerCase()
  const pinyin = (user.pinyin ?? '').toLowerCase()
  const initials = (user.pinyin_initials ?? '').toLowerCase()
  if (name.startsWith(q) || pinyin.startsWith(q)) return 0
  if (initials.startsWith(q)) return 1
  if (name.includes(q) || pinyin.includes(q)) return 2
  if ((user.username ?? '').toLowerCase().includes(q)) return 3
  if ((user.extension ?? '').includes(q)) return 4
  return -1
}
