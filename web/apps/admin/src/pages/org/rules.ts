/** 可见性规则的中文说法（文字照原型 AdminVisibility）。 */
import type { AdminVisibilityRule, UserRef } from '@im/protocol'

export type RuleKind = 'dept_isolation' | 'user_hidden'
export const RULE_KINDS: Array<{ key: RuleKind; label: string; icon: 'swap' | 'eye-off' }> = [
  { key: 'dept_isolation', label: '部门隔离', icon: 'swap' },
  { key: 'user_hidden', label: '人员隐藏', icon: 'eye-off' },
]
export const kindOf = (r: AdminVisibilityRule): (typeof RULE_KINDS)[number] => RULE_KINDS.find((k) => k.key === r.kind) ?? RULE_KINDS[0]!

/** 张伟、李娜；多的写成“张伟、李娜、王强等 5 人”。 */
export function people(list: UserRef[] = [], most = 3): string {
  const names = list.slice(0, most).map((u) => u.display_name).join('、')
  return list.length > most ? `${names}等 ${list.length} 人` : names
}

export const ruleObject = (r: AdminVisibilityRule): string => (r.kind === 'dept_isolation' ? (r.depts ?? []).map((d) => d.name).join(' ↔ ') : people(r.hidden_users))

export function ruleEffect(r: AdminVisibilityRule): string {
  if (r.kind === 'dept_isolation') return '两个部门互相看不到、搜不到，不能发起单聊'
  const scope = [...(r.visible_depts ?? []).map((d) => d.name), people(r.visible_users)].filter(Boolean).join('、')
  return `只对${scope}可见；其他人看不到，也不能主动发起单聊`
}
