/** 公网大模型：总开关的状态怎么写，敏感词怎么整理、怎么和别人刚改的合并。 */
import type { AIPublicSwitch } from '@im/protocol'
import { shortTime } from '../../format'

export const stateOf = ({ enabled }: AIPublicSwitch): { kind: 'warn' | 'neutral'; text: string } =>
  enabled ? { kind: 'warn', text: '已开启，按能力和部门开放' } : { kind: 'neutral', text: '已关闭' }

/** 谁在什么时候开启或关闭的；从来没有开过的返回空字符串。关着时写的文号是上次开启用的。 */
export function changeOf({ enabled, approval_no, changed_by, changed_at }: AIPublicSwitch): string {
  if (!changed_at) return ''
  return `${enabled ? '' : '上次的'}批准文号 ${approval_no || '—'} · ${changed_by?.display_name ?? ''} ${shortTime(changed_at)} ${enabled ? '开启' : '关闭'}`
}

export const WORDS_MAX = 1000
const WORD_MAX = 32
/** 没有整理好的先指出来：太多、哪一个太长。 */
export function wordsProblem(words: string[]): string {
  if (words.length > WORDS_MAX) return `最多 ${WORDS_MAX} 个，现在有 ${words.length} 个`
  const long = words.find((w) => [...w].length > WORD_MAX)
  return long ? `“${[...long].slice(0, 12).join('')}…”超过 ${WORD_MAX} 个字` : ''
}

export function without(a: string[], b: string[]): string[] {
  const has = new Set(b)
  return a.filter((w) => !has.has(w))
}
/** 词表整份替换：把自己增加、删掉的合到最新的上，别人刚加的不会丢，刚删的不会加回去。 */
export const mergeWords = (base: string[], mine: string[], latest: string[]): string[] =>
  [...without(latest, without(base, mine)), ...without(without(mine, base), latest)]
