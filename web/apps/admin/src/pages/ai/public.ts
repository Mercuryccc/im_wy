/** 公网大模型：总开关的状态怎么写。 */
import type { AIPublicSwitch } from '@im/protocol'
import { shortTime } from '../../format'

export const stateOf = ({ enabled }: AIPublicSwitch): { kind: 'warn' | 'neutral'; text: string } =>
  enabled ? { kind: 'warn', text: '已开启，按能力和部门开放' } : { kind: 'neutral', text: '已关闭' }

/** 谁在什么时候开启或关闭的；从来没有开过的返回空字符串。关着时写的文号是上次开启用的。 */
export function changeOf({ enabled, approval_no, changed_by, changed_at }: AIPublicSwitch): string {
  if (!changed_at) return ''
  return `${enabled ? '' : '上次的'}批准文号 ${approval_no || '—'} · ${changed_by?.display_name ?? ''} ${shortTime(changed_at)} ${enabled ? '开启' : '关闭'}`
}
