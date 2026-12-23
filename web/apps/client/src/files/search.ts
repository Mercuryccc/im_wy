/**
 * 文件库里的搜索（search.md：scope=space，搜文件名和正文）：左栏搜全部空间，主区搜正在看的空间。
 * 停下输入 300 毫秒后再查；换了位置就结束搜索。
 */
import { computed, ref, shallowRef, watch } from 'vue'
import { ApiError, keywordProblem, normalizeKeyword, staleCursor } from '@im/core'
import type { SearchFileHit } from '@im/protocol'
import { im } from '../client'
import { filesPath } from '../im/session'

export interface FileSearch {
  status: 'idle' | 'loading' | 'ready' | 'failed'
  error: string
  items: SearchFileHit[]
  total: number
  capped: boolean
  cursor: string
}

const IDLE: FileSearch = { status: 'idle', error: '', items: [], total: 0, capped: false, cursor: '' }
const DELAY = 300

export const query = ref('')
/** 限定的空间；0 是全部空间。 */
export const queryScope = ref(0)
export const result = shallowRef<FileSearch>(IDLE)
export const searching = computed(() => normalizeKeyword(query.value) !== '')

let timer: ReturnType<typeof setTimeout> | undefined
let abort: AbortController | undefined

/** 两个搜索框共用一次搜索：在一个里输入时另一个清空。 */
export function setQuery(text: string, spaceId: number): void {
  queryScope.value = spaceId
  query.value = text
}

export function clearQuery(): void {
  query.value = ''
}

function errorText(e: unknown): string {
  if (!(e instanceof ApiError)) return '网络连接失败，请稍后重试'
  if (e.code === 'search_too_broad') return '结果过多，请输入更具体的关键词'
  if (e.code === 'unavailable') return '搜索服务暂不可用，可以在文件夹里直接找'
  if (e.code === 'rate_limited') return '搜索太频繁，请稍后再试'
  return e.message || '搜索失败，请重试'
}

/** keep：失败时留着已有的结果。 */
async function run(cursor = '', keep = cursor !== ''): Promise<void> {
  abort?.abort()
  const ctl = (abort = new AbortController())
  const prev = cursor ? result.value : IDLE
  try {
    const res = await im.search.files(
      { q: normalizeKeyword(query.value), scope: 'space', space_id: queryScope.value || undefined, limit: 50, cursor: cursor || undefined },
      ctl.signal,
    )
    if (ctl !== abort || ctl.signal.aborted) return
    result.value = {
      status: 'ready',
      error: '',
      items: [...prev.items, ...res.items],
      total: res.total,
      capped: res.total_capped,
      cursor: res.next_cursor ?? '',
    }
  } catch (e) {
    if (ctl !== abort || ctl.signal.aborted) return
    if (cursor && staleCursor(e)) return run('', true) // 从第一页重新取
    // 加载更多失败时保留已有的结果，可以再点
    if (!keep) result.value = { ...IDLE, status: 'failed', error: errorText(e) }
  }
}

export function searchMore(): void {
  if (result.value.cursor) void run(result.value.cursor)
}

watch([query, queryScope], () => {
  clearTimeout(timer)
  abort?.abort()
  const problem = keywordProblem(query.value)
  if (problem) {
    result.value = problem === 'empty' ? IDLE : { ...IDLE, status: 'failed', error: '关键词太长，请缩短后再搜' }
    return
  }
  result.value = { ...IDLE, status: 'loading' }
  timer = setTimeout(() => void run(), DELAY)
})
watch(filesPath, clearQuery)
