/** 资料里各字段怎么写：通讯录的资料栏和点头像弹出的小资料卡共用。 */
import { primaryMembership } from '@im/core'
import type { OrgContact } from '@im/protocol'
import { presenceText, presenceTone } from '../im/presence'
import { book } from '../im/session'

export const HIDDEN = '按单位规定不公开'

export function titleOf(u: OrgContact): string {
  return primaryMembership(u)?.title || ''
}

export function deptNames(u: OrgContact): string {
  return (u.depts ?? [])
    .map((m) => book.dept(m.dept_id)?.name)
    .filter(Boolean)
    .join('、')
}

export function statusText(u: OrgContact): string {
  if (u.disabled) return '已停用'
  return presenceText(u.id) || '—'
}

export function statusTone(u: OrgContact): string {
  return u.disabled ? 's-neu' : presenceTone(u.id)
}

/** 不公开的写明，没填的写“—”。 */
export function field(u: OrgContact, key: 'phone' | 'extension' | 'office'): string {
  if (u.limited || u.restricted?.includes(key)) return HIDDEN
  return u[key] || '—'
}

/** 个性签名：没填、只有姓名的人不显示。 */
export function signatureOf(u: OrgContact): string {
  return u.limited ? '' : (u.signature?.trim() ?? '')
}
