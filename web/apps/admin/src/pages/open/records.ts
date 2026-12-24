/** 调用记录、最近登录共用：按应用、结果、日期查，按游标翻页，列出一共几条、几条没有成功。 */
import { computed, onMounted, ref, type ComputedRef, type Ref } from 'vue'
import { useCursorPages, type CursorPage, type CursorPages } from '../../components/common'
import { dayTime, exactTime } from '../../format'
import { useWide } from '../../useWide'
import { PERIODS, rangeOf } from './results'

export interface RecordFilter {
  /** 应用的数字 ID，0 是全部。 */
  app: number
  result: string
  period: string
}
export interface RecordQuery {
  app_id?: number
  result?: string
  from: string
  to?: string
  limit: number
  cursor?: string
}
export interface Records<Row> extends CursorPages<Row> {
  filter: Ref<RecordFilter>
  search: () => Promise<void>
  /** 今天 · 6 条，2 条未成功 */
  summary: ComputedRef<string>
  empty: ComputedRef<string>
  /** 只查一天的写到秒，不写日期。 */
  timeOf: (at: string) => string
}

/** bad 是没有成功的条数。 */
export function useRecords<Row>(what: string, fetch: (q: RecordQuery) => Promise<CursorPage<Row> & { total: number; bad: number }>): Records<Row> {
  const wide = useWide()
  const filter = ref<RecordFilter>({ app: 0, result: '', period: 'today' })
  /** 点查询那一刻的条件：翻页时按它查。 */
  let used: RecordQuery
  const counts = ref<{ total: number; bad: number }>()
  const period = ref(PERIODS[0]!)

  const pages = useCursorPages<Row>(async (cursor) => {
    const at = used
    const res = await fetch({ ...at, cursor })
    if (!cursor && at === used) counts.value = { total: res.total, bad: res.bad }
    return res
  })
  async function search(): Promise<void> {
    const f = filter.value
    period.value = PERIODS.find((p) => p.key === f.period)!
    used = { app_id: f.app || undefined, result: f.result || undefined, ...rangeOf(period.value), limit: wide.value ? 50 : 20 }
    counts.value = undefined
    await pages.first()
  }
  onMounted(search)

  const summary = computed(() => [period.value.label, counts.value && `${counts.value.total} 条${counts.value.bad ? `，${counts.value.bad} 条未成功` : ''}`].filter(Boolean).join(' · '))
  const empty = computed(() => (pages.failed.value ? `没有取到${what}，请点“刷新”重试` : `${period.value.label}没有符合条件的${what}`))
  const oneDay = computed(() => ['today', 'yesterday'].includes(period.value.key))
  return { ...pages, filter, search, summary, empty, timeOf: (at) => (oneDay.value ? exactTime(at).slice(11) : dayTime(at)) }
}
