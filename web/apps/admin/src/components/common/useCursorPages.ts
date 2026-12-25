/**
 * 游标翻页的列表（操作日志、告警、死信、调用记录）：接口只给下一页的游标，没有总数，不能跳页。
 * 翻过的页留在本机，“上一页”和再往后翻都不重新请求：看到的内容不会跟着新数据错位，也不会多记查看日志。
 */
import { computed, ref, shallowRef, type ComputedRef, type Ref } from 'vue'
import { failResult } from './result'

export interface CursorPage<Row> {
  items: Row[]
  next_cursor?: string
}

export interface CursorPages<Row> {
  rows: ComputedRef<Row[]>
  /** 现在是第几页，从 1 开始。 */
  page: Ref<number>
  hasNext: ComputedRef<boolean>
  loading: Ref<boolean>
  /** 第一页没有取到。 */
  failed: Ref<boolean>
  /** 从第一页重新取；换了条件、点查询时用。 */
  first: () => Promise<void>
  next: () => Promise<void>
  prev: () => void
  /** 改了某一行以后换掉它，留在这一页：给每一行，返回新的或者原样返回。 */
  update: (change: (row: Row) => Row) => void
}

/**
 * fetch 按游标取一页，第一页的游标是 undefined。条件要用点“查询”那一刻的：翻页时条件变了，游标就接不上。
 * onError 默认弹出服务端的说明。
 */
export function useCursorPages<Row>(fetch: (cursor?: string) => Promise<CursorPage<Row>>, onError: (e: unknown) => void = failResult): CursorPages<Row> {
  const pages = shallowRef<CursorPage<Row>[]>([])
  const page = ref(1)
  const loading = ref(false)
  const failed = ref(false)
  const current = computed(() => pages.value[page.value - 1])
  const hasNext = computed(() => !!current.value?.next_cursor)

  let latest = 0
  async function load(cursor: string | undefined, done: (res: CursorPage<Row>) => void, fail?: () => void): Promise<void> {
    const seq = ++latest
    loading.value = true
    try {
      const res = await fetch(cursor)
      if (seq === latest) done(res) // 已经重新查询的，旧的结果不要
    } catch (e) {
      if (seq !== latest) return
      fail?.()
      onError(e)
    } finally {
      if (seq === latest) loading.value = false
    }
  }
  const show = (list: CursorPage<Row>[], bad = false): void => {
    pages.value = list
    page.value = 1
    failed.value = bad
  }

  return {
    rows: computed(() => current.value?.items ?? []),
    page,
    hasNext,
    loading,
    failed,
    first: () => load(undefined, (res) => show([res]), () => show([], true)),
    next: async () => {
      if (loading.value || !hasNext.value) return
      const seen = pages.value.slice(0, page.value)
      if (pages.value.length > seen.length) page.value++
      // 没有取到时留在这一页，可以再点一次
      else await load(current.value!.next_cursor, (res) => {
        pages.value = [...seen, res]
        page.value++
      })
    },
    prev: () => {
      if (!loading.value && page.value > 1) page.value--
    },
    update: (change) => void (pages.value = pages.value.map((p) => ({ ...p, items: p.items.map(change) }))),
  }
}
