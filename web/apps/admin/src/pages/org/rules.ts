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

/** 规则里的几份名单在页面上的名称。 */
export const LIST_NAMES = { dept_ids: '部门', hidden_user_ids: '要隐藏的人员', visible_dept_ids: '可见的部门', visible_user_ids: '可见的人员' }
export type RuleLists = Partial<Record<keyof typeof LIST_NAMES, number[]>>

/** 保存、启用规则失败时的字段原因。 */
export const DEPT_GONE = '有部门已经不存在了，请重新选'
export const RULE_ERRORS = {
  'dept_ids.need_two': '请选两个不同的部门',
  'dept_ids.nested': '两个部门是上下级，不能互相隔离',
  'dept_ids.not_found': DEPT_GONE,
  'dept_ids.root': '不能选最上级部门',
  'visible_dept_ids.not_found': DEPT_GONE,
  'visible_dept_ids.required': '至少选一个部门或一个人',
  'hidden_user_ids.required': '请选择要隐藏的人员',
}

export const ruleObject = (r: AdminVisibilityRule): string => (r.kind === 'dept_isolation' ? (r.depts ?? []).map((d) => d.name).join(' ↔ ') : people(r.hidden_users))

export function ruleEffect(r: AdminVisibilityRule): string {
  if (r.kind === 'dept_isolation') return '两个部门互相看不到、搜不到，不能发起单聊'
  const scope = [...(r.visible_depts ?? []).map((d) => d.name), people(r.visible_users)].filter(Boolean).join('、')
  return `只对${scope}可见；其他人看不到，也不能主动发起单聊`
}
