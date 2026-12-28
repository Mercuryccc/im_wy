/** 用量页：按月统计的日期范围、月份怎么写、token 怎么写。日期都按北京时间，和接口一样。 */
import type { AIUsageRow, DeptRef } from '@im/protocol'
import { onBeforeUnmount, ref, type Ref } from 'vue'
import type { UsageGroup, UsageRange } from '../../api/ai'
import { num } from '../overview/kpis'
import { FEATURES, KINDS } from './providers'

const iso = (ms: number): string => new Date(ms).toISOString().slice(0, 10)
export const beijingDay = (now = Date.now()): string => iso(now + 8 * 3600_000)
/** 今天，页面一直开着过了零点也会变。 */
export function useToday(): Ref<string> {
  const today = ref(beijingDay())
  const timer = setInterval(() => (today.value = beijingDay()), 30_000)
  onBeforeUnmount(() => clearInterval(timer))
  return today
}
export const daysBefore = (day: string, n: number): string => iso(Date.parse(day) - n * 86_400_000)

/** 往前数 ago 个月：0 是本月。 */
export function monthOf(today: string, ago: number): string {
  const [y, m] = today.split('-').map(Number) as [number, number]
  return iso(Date.UTC(y, m - 1 - ago, 1)).slice(0, 7)
}
/** 整个月；还没过完的到今天。 */
export function rangeOf(month: string, today: string): UsageRange {
  const [y, m] = month.split('-').map(Number) as [number, number]
  const end = iso(Date.UTC(y, m, 0))
  return { from: `${month}-01`, to: end < today ? end : today }
}
/** 本月、11 月、2025 年 12 月。 */
export function monthName(month: string, today: string): string {
  if (today.startsWith(month)) return '本月'
  const [y, m] = month.split('-')
  return `${today.startsWith(y!) ? '' : `${y} 年 `}${Number(m)} 月`
}

/** 以万为单位：10,860,000 写 1,086，24,000 写 2.4；不到 0.1 万的写明。 */
export function wan(n: number): string {
  if (n > 0 && n < 1000) return '不到 0.1'
  return num(Number((n / 10_000).toFixed(n < 1_000_000 ? 1 : 0)))
}
/** 每人每天的上限：20 万；不是整千的写全。 */
export const limitOf = (n: number): string => (n >= 10_000 && n % 1000 === 0 ? `${num(n / 10_000)} 万` : num(n))
export const percent = (part: number, all: number): string => (part > 0 && part / all < 0.005 ? '不到 1%' : `${Math.round((part / all) * 100)}%`)

/** 横条图的一行。 */
export interface BarRow { key: string; name: string; n: number; value: string; note?: string; title: string; spark?: boolean; rest?: boolean }

const TOP = 5
const sum = (rows: AIUsageRow[], k: 'tokens' | 'requests' | 'quota_hits'): number => rows.reduce((all, r) => all + r[k], 0)
export const hitsOf = (rows: AIUsageRow[]): number => sum(rows, 'quota_hits')
/** 部门怎么写：信息技术部 / 综合组。 */
export type DeptName = (d: DeptRef) => string
/** 图上名称那一列窄，只写部门自己；有同名的加上级，还分不清的写全。 */
function shortNames(paths: string[]): string[] {
  const parts = paths.map((p) => p.split(' / '))
  const tries = [parts.map((p) => p.at(-1)!), parts.map((p) => (p.length > 1 ? `${p.at(-1)}（${p.at(-2)}）` : p[0]!))]
  return paths.map((path, i) => tries.find((names) => names.indexOf(names[i]!) === names.lastIndexOf(names[i]!))?.[i] ?? path)
}
/** 用得最多的 5 个部门，其他的合成一行；一共 6 个就都列出来。 */
export function deptBars(rows: AIUsageRow[], deptName: DeptName): BarRow[] {
  const paths = rows.map((r) => deptName(r.dept!))
  const names = shortNames(paths)
  const top = rows.length > TOP + 1 ? rows.slice(0, TOP) : rows
  const others = rows.slice(top.length)
  const bar = (key: string, name: string, list: AIUsageRow[], full = name): BarRow => {
    const n = sum(list, 'tokens')
    return { key, name, n, value: wan(n), title: `${full}：${num(n)} token，请求 ${num(sum(list, 'requests'))} 次` }
  }
  return [...top.map((r, i) => bar(String(r.dept!.id), names[i]!, [r], paths[i])), ...(others.length ? [{ ...bar('rest', `其他 ${others.length} 个部门`, others), rest: true }] : [])]
}
/** 四项能力都列，没用过的是 0；请求多的在前。 */
export function featureBars(rows: AIUsageRow[]): BarRow[] {
  const all = sum(rows, 'requests')
  return Object.entries(FEATURES).map(([key, name]) => {
    const row = rows.find((r) => r.feature === key)
    const n = row?.requests ?? 0
    return { key, name, n, value: percent(n, all || 1), note: `${num(n)} 次`, title: `${name}：请求 ${num(n)} 次，${num(row?.tokens ?? 0)} token`, spark: true }
  }).sort((a, b) => b.n - a.n)
}
export const requestsOf = (rows: AIUsageRow[]): number => sum(rows, 'requests')

const COUNTS = ['requests', 'tokens_in', 'tokens_out', 'tokens', 'public_requests', 'users', 'quota_hits'] as const
/** 用量明细的一行，数都写好了；more 是人员的部门、模型的提供方。 */
export type DetailRow = Record<(typeof COUNTS)[number] | 'name' | 'more', string> & { id: string; group: UsageGroup }
export function detailOf(r: AIUsageRow, group: UsageGroup, deptName: DeptName): DetailRow {
  const { user, dept, model, feature = '' } = r
  const [id, name, more = ''] = {
    user: [user?.id, user?.display_name, dept && deptName(dept)],
    dept: [dept?.id, dept && deptName(dept)],
    feature: [feature, FEATURES[feature] ?? feature],
    model: [model?.model_id, model?.model, `${model?.provider_name} · ${KINDS.find((k) => k.key === model?.provider_kind)?.label ?? ''}`],
  }[group] as [unknown, string, string?]
  return { id: `${group}:${id}`, group, name, more, ...(Object.fromEntries(COUNTS.map((k) => [k, num(r[k] ?? 0)])) as Record<(typeof COUNTS)[number], string>) }
}
