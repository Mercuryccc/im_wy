/** 公网大模型：总开关的状态怎么写，敏感词怎么整理、怎么和别人刚改的合并。 */
import { ApiError } from '@im/core'
import type { AIPublicSwitch } from '@im/protocol'
import { shortTime } from '../../format'

export const stateOf = ({ enabled }: AIPublicSwitch): { kind: 'warn' | 'neutral'; text: string } =>
  enabled ? { kind: 'warn', text: '已开启，按能力和部门开放' } : { kind: 'neutral', text: '已关闭' }

/** 谁在什么时候开启或关闭的；从来没有开过的返回空字符串。关着时写的文号是上次开启用的。 */
export function changeOf({ enabled, approval_no, changed_by, changed_at }: AIPublicSwitch): string {
  if (!changed_at) return ''
  return `${enabled ? '' : '上次的'}批准文号 ${approval_no || '—'} · ${changed_by?.display_name ?? ''} ${shortTime(changed_at)} ${enabled ? '开启' : '关闭'}`
}

/** 开启、关闭出错时，结果是不是不确定：4xx 是接口明确拒绝的；没有收到回应的、服务端出错的，开关可能已经变了。 */
export const unsure = (e: unknown): boolean => !(e instanceof ApiError) || e.status >= 500

/**
 * 一行一个；写在一行里的按逗号、顿号、分号、制表符分开，数字中间的半角逗号不分（“1,000”）。词里可以有空格。
 * 词两头的引号去掉：按子串匹配，带着引号就只拦同样带引号的内容；只有一头有的（从表格里粘贴来的）也去掉，中间的不动。
 */
export const splitWords = (text: string): string[] =>
  [...new Set((text.match(/(?:\d,(?=\d)|[^\n\t,，、;；])+/g) ?? []).map((s) => s.replace(/^[\s"＂“”「」『』]+|[\s"＂“”「」『』]+$/g, '')).filter(Boolean))]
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
