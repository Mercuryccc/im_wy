import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { SearchFileHit, SearchMessageHit } from '@im/protocol'
import { ApiError } from './rest'
import { SearchApi } from './search-api'
import type { StoredConversation } from './store-adapter'
import {
  SearchRunner,
  customTimeRange,
  formatResultTime,
  formatTotal,
  keywordProblem,
  localHighlight,
  markKeyword,
  presetTimeRange,
  searchGroups,
  splitHighlight,
  type SearchCriteria,
  type SearchPage,
  type SearchSnapshot,
  type SearchSource,
} from './search'

const S = '\uE000'
const E = '\uE001'

// ---- 高亮与关键词 ----

describe('高亮片段', () => {
  it('标记之间的加高亮，其余按纯文本，相邻的同类的合并', () => {
    expect(splitHighlight(`明天上午十点${S}评审${E}，地点三楼 301。`)).toEqual([
      { text: '明天上午十点', hit: false },
      { text: '评审', hit: true },
      { text: '，地点三楼 301。', hit: false },
    ])
    expect(splitHighlight(`${S}评审${E}${S}意见${E}好了`)).toEqual([
      { text: '评审意见', hit: true },
      { text: '好了', hit: false },
    ])
    expect(splitHighlight('没有命中')).toEqual([{ text: '没有命中', hit: false }])
    expect(splitHighlight('')).toEqual([])
  })

  it('片段里的尖括号不转义：它本来就不是 HTML', () => {
    expect(splitHighlight(`<b>${S}a<b${E}</b>`)).toEqual([
      { text: '<b>', hit: false },
      { text: 'a<b', hit: true },
      { text: '</b>', hit: false },
    ])
  })

  it('缺少结束标记时剩下的当普通文字，不吞字；原文里混进来的标记被去掉', () => {
    expect(splitHighlight(`前${S}评审，地点${E}`)).toEqual([
      { text: '前', hit: false },
      { text: '评审，地点', hit: true },
    ])
    expect(splitHighlight(`前${S}评审，地点`)).toEqual([{ text: '前评审，地点', hit: false }])
    expect(splitHighlight(`a${S}b${E}c${S}`)).toEqual([
      { text: 'a', hit: false },
      { text: 'b', hit: true },
      { text: 'c', hit: false },
    ])
  })

  it('整条消息里给关键词的每处出现加标记：多个词、不区分大小写、特殊字符不当正则', () => {
    expect(markKeyword('评审会后再评审一次', '评审')).toEqual([
      { text: '评审', hit: true },
      { text: '会后再', hit: false },
      { text: '评审', hit: true },
      { text: '一次', hit: false },
    ])
    expect(markKeyword('V1 Review 和 v1 方案', '  v1  review ')).toEqual([
      { text: 'V1', hit: true },
      { text: ' ', hit: false },
      { text: 'Review', hit: true },
      { text: ' 和 ', hit: false },
      { text: 'v1', hit: true },
      { text: ' 方案', hit: false },
    ])
    expect(markKeyword('C++ 是 C. 的', 'C.')).toEqual([
      { text: 'C++ 是 ', hit: false },
      { text: 'C.', hit: true },
      { text: ' 的', hit: false },
    ])
    expect(markKeyword('没有出现', '评审')).toEqual([{ text: '没有出现', hit: false }])
    expect(markKeyword('', '评审')).toEqual([])
  })
})

describe('关键词与数量', () => {
  it('去掉首尾空白后 1–100 个字', () => {
    expect(keywordProblem('   ')).toBe('empty')
    expect(keywordProblem('  评审  ')).toBeUndefined()
    expect(keywordProblem('字'.repeat(100))).toBeUndefined()
    expect(keywordProblem('字'.repeat(101))).toBe('too-long')
  })

  it('命中数达到上限显示 10000+', () => {
    expect(formatTotal(6)).toBe('6')
    expect(formatTotal(10000, true)).toBe('10000+')
    expect(formatTotal(undefined)).toBe('')
  })

  it('结果里的时间：今天带“今天”，其余同会话列表', () => {
    const now = new Date(2027, 0, 13, 12, 0).getTime() // 周三
    expect(formatResultTime(new Date(2027, 0, 13, 10, 42).getTime(), now)).toBe('今天 10:42')
    expect(formatResultTime(new Date(2027, 0, 12, 9, 0).getTime(), now)).toBe('昨天')
    expect(formatResultTime(new Date(2027, 0, 11, 9, 0).getTime(), now)).toBe('周一')
    expect(formatResultTime(new Date(2027, 0, 5, 9, 0).getTime(), now)).toBe('1 月 5 日')
    expect(formatResultTime(new Date(2026, 11, 12, 9, 0).getTime(), now)).toBe('2026 年 12 月 12 日')
  })
})

describe('全局搜索里的群', () => {
  const conv = (id: number, type: string, name?: string): StoredConversation => ({ id, type, name, max_seq: 1 })
  const list = [conv(1024, 'group', '信息技术部'), conv(1030, 'group', '项目周会'), conv(1025, 'direct'), conv(1026, 'self')]

  it('会话列表里群名包含关键词的群，不区分大小写；不是群的不算', () => {
    expect(searchGroups('项目', list).map((c) => c.id)).toEqual([1030])
    expect(searchGroups('  信息技术部  ', list).map((c) => c.id)).toEqual([1024])
    expect(searchGroups('李娜', list)).toEqual([])
  })

  it('关键词为空时没有结果', () => {
    expect(searchGroups('   ', list)).toEqual([])
  })
})

// ---- 时间范围 ----

describe('时间筛选换算', () => {
  const now = new Date(2027, 0, 13, 15, 30).getTime() // 2027-01-13 15:30（本地时间）

  it('今天、最近 7 天、最近 30 天：从本地日界算，含今天，只有起点', () => {
    expect(presetTimeRange('today', now)).toEqual({ from: new Date(2027, 0, 13).toISOString(), to: undefined })
    expect(presetTimeRange('7d', now)).toEqual({ from: new Date(2027, 0, 7).toISOString(), to: undefined })
    expect(presetTimeRange('30d', now)).toEqual({ from: new Date(2026, 11, 15).toISOString(), to: undefined })
  })

  it('自定义：起始日 0 点（含）到截止日之后一天的 0 点（不含）', () => {
    expect(customTimeRange('2026-12-01', '2026-12-12')).toEqual({
      from: new Date(2026, 11, 1).toISOString(),
      to: new Date(2026, 11, 13).toISOString(),
    })
    expect(customTimeRange('', '2026-12-12')).toEqual({ from: undefined, to: new Date(2026, 11, 13).toISOString() })
    expect(customTimeRange('2026-12-01', '')).toEqual({ from: new Date(2026, 11, 1).toISOString(), to: undefined })
  })

  it('自定义：不是真实日期或起始晚于截止时不能用', () => {
    expect(customTimeRange('2026-02-30', '')).toBeUndefined()
    expect(customTimeRange('2026/12/01', '')).toBeUndefined()
    expect(customTimeRange('2026-12-13', '2026-12-12')).toBeUndefined()
  })
})

// ---- 接口 ----

describe('SearchApi', () => {
  it('三个接口的路径和参数；signal 原样交给 RestClient', async () => {
    const get = vi.fn().mockResolvedValue({ items: [], total: 0 })
    const api = new SearchApi({ get } as unknown as ConstructorParameters<typeof SearchApi>[0])
    const signal = new AbortController().signal
    await api.messages({ q: '评审', conv_id: 1024, from: '2026-12-01T00:00:00.000Z' }, signal)
    await api.files({ q: '评审', scope: 'chat' }, signal)
    await api.notices({ q: '评审' }, signal)
    expect(get.mock.calls).toEqual([
      ['/search/messages', { q: '评审', conv_id: 1024, from: '2026-12-01T00:00:00.000Z' }, signal],
      ['/search/files', { q: '评审', scope: 'chat' }, signal],
      ['/search/notices', { q: '评审' }, signal],
    ])
  })
})

// ---- 调度 ----

interface Call {
  kind: 'messages' | 'files' | 'spaces' | 'notices'
  query: Record<string, unknown>
  signal: AbortSignal | undefined
}

type Handler = (call: Call) => Promise<unknown>

/** 记下每次调用，结果由 handler 决定；默认返回空页。 */
function fakeSearch() {
  const calls: Call[] = []
  let handler: Handler = () => Promise.resolve({ items: [], total: 0 })
  const run = (kind: Call['kind'], query: Record<string, unknown>, signal?: AbortSignal) => {
    const call = { kind, query, signal }
    calls.push(call)
    return handler(call)
  }
  return {
    calls,
    on(h: Handler) {
      handler = h
    },
    api: {
      messages: (query: Record<string, unknown>, signal?: AbortSignal) => run('messages', query, signal),
      files: (query: Record<string, unknown> & { scope: string }, signal?: AbortSignal) => run(query.scope === 'chat' ? 'files' : 'spaces', query, signal),
      notices: (query: Record<string, unknown>, signal?: AbortSignal) => run('notices', query, signal),
    },
  }
}

function hit(seq: number, text: string): SearchMessageHit {
  return {
    message: { conv_id: 1024, seq, id: `m${seq}`, sender_kind: 'user', sender_id: 21, kind: 'text', content: { text }, hlc: String(seq), created_at: '2027-01-11T02:42:12.345Z', origin: 'online' },
    highlight: text,
  } as unknown as SearchMessageHit
}

function fileHit(id: number): SearchFileHit {
  return { file: { id, name: `f${id}.docx`, size: 1, mime: 'application/octet-stream' }, name_highlight: `f${id}.docx`, conv_id: 1024, msg_id: 'm1', seq: 1 } as unknown as SearchFileHit
}

/** 手动决定什么时候返回的 Promise。 */
function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('SearchRunner', () => {
  let snapshots: SearchSnapshot[]

  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2027, 0, 13, 10, 42))
    snapshots = []
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  function runner(fake: ReturnType<typeof fakeSearch>, options = {}) {
    const r = new SearchRunner(fake.api as unknown as SearchSource, options)
    r.subscribe((s) => snapshots.push(s))
    return r
  }

  const criteria = (patch: Partial<SearchCriteria> = {}): SearchCriteria => ({ keyword: '评审', from: '2026-12-15T00:00:00.000Z', ...patch })

  it('停顿 300 毫秒后才发请求：选了会话或发送人时是消息、聊天文件、文件库文件三个查询，不查公告', async () => {
    const fake = fakeSearch()
    const r = runner(fake)
    r.search(criteria({ convId: 1024, senderId: 21 }))
    expect(fake.calls).toHaveLength(0)
    await vi.advanceTimersByTimeAsync(299)
    expect(fake.calls).toHaveLength(0)
    await vi.advanceTimersByTimeAsync(1)
    expect(fake.calls.map((c) => c.kind)).toEqual(['messages', 'files', 'spaces'])
    // 会话、发送人只对消息和聊天文件有效；关键词去掉首尾空白
    expect(fake.calls[0]!.query).toEqual({ q: '评审', from: '2026-12-15T00:00:00.000Z', to: undefined, conv_id: 1024, sender_id: 21, limit: 50 })
    expect(fake.calls[1]!.query).toEqual({ q: '评审', from: '2026-12-15T00:00:00.000Z', to: undefined, conv_id: 1024, sender_id: 21, scope: 'chat', limit: 50 })
    expect(fake.calls[2]!.query).toEqual({ q: '评审', from: '2026-12-15T00:00:00.000Z', to: undefined, scope: 'space', limit: 50 })
    expect(snapshots[0]?.messages.status).toBe('loading')
    expect(fake.calls.every((c) => c.signal)).toBe(true)
    expect(snapshots[0]?.notices.status).toBe('idle')
    r.search(criteria({ senderId: 21 }))
    await vi.advanceTimersByTimeAsync(1200)
    expect(fake.calls.slice(3).map((c) => c.kind)).toEqual(['messages', 'files', 'spaces'])
    expect(r.current.notices.status).toBe('idle')
  })

  it('搜全部会话时一起查公告：只带关键词和时间；翻页带游标，接在后面', async () => {
    const fake = fakeSearch()
    let page = 0
    fake.on((call) => Promise.resolve(call.kind !== 'notices' ? { items: [], total: 0 } : ++page === 1 ? { items: [{ notice_id: 88 }], total: 2, next_cursor: 'n2' } : { items: [{ notice_id: 87 }], total: 2 }))
    const r = runner(fake)
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    expect(fake.calls.map((c) => c.kind)).toEqual(['messages', 'files', 'spaces', 'notices'])
    expect(fake.calls[3]!.query).toEqual({ q: '评审', from: '2026-12-15T00:00:00.000Z', to: undefined, limit: 50 })
    expect(r.current.notices).toMatchObject({ status: 'ready', total: 2, nextCursor: 'n2' })
    await r.loadMore('notices')
    expect(fake.calls[4]).toMatchObject({ kind: 'notices', query: { q: '评审', cursor: 'n2', limit: 50 } })
    expect(r.current.notices.items.map((n) => n.notice_id)).toEqual([88, 87])
    expect(r.current.notices.nextCursor).toBeUndefined()
  })

  it('结果回来后每一类各有自己的状态、条数和下一页游标', async () => {
    const fake = fakeSearch()
    fake.on((call) => {
      if (call.kind === 'messages') return Promise.resolve({ items: [hit(356, '评审')], total: 6, next_cursor: 'c2', degraded: true, scanned: 9000 })
      if (call.kind === 'files') return Promise.resolve({ items: [fileHit(1)], total: 1 })
      return Promise.resolve({ items: [], total: 0 })
    })
    const r = runner(fake)
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    expect(r.current.messages).toMatchObject({ status: 'ready', total: 6, nextCursor: 'c2', degraded: true, scanned: 9000 })
    expect(r.current.messages.items).toHaveLength(1)
    expect(r.current.files).toMatchObject({ status: 'ready', total: 1, nextCursor: undefined, degraded: false })
    expect(r.current.spaces).toMatchObject({ status: 'ready', total: 0, items: [] })
  })

  it('连续输入：每轮至少隔 1.2 秒，中间的条件只搜最后一次', async () => {
    const fake = fakeSearch()
    const r = runner(fake)
    r.search(criteria({ keyword: '评' }))
    await vi.advanceTimersByTimeAsync(300) // 第一轮发出
    expect(fake.calls).toHaveLength(4)
    r.search(criteria({ keyword: '评审' })) // 200 毫秒后又改了
    await vi.advanceTimersByTimeAsync(200)
    r.search(criteria({ keyword: '评审意见' }))
    await vi.advanceTimersByTimeAsync(300) // 停顿够了，但离上一轮才 500 毫秒
    expect(fake.calls).toHaveLength(4)
    await vi.advanceTimersByTimeAsync(700) // 满 1.2 秒
    expect(fake.calls).toHaveLength(8)
    expect(fake.calls.slice(4).every((c) => c.query.q === '评审意见')).toBe(true)
  })

  it('关键词为空或超长时不发请求，回到空状态', async () => {
    const fake = fakeSearch()
    const r = runner(fake)
    r.search(criteria({ keyword: '   ' }))
    await vi.advanceTimersByTimeAsync(2000)
    expect(fake.calls).toHaveLength(0)
    expect(r.current).toMatchObject({ keyword: '', messages: { status: 'idle', items: [] } })
    r.search(criteria({ keyword: '字'.repeat(101) }))
    await vi.advanceTimersByTimeAsync(2000)
    expect(fake.calls).toHaveLength(0)
  })

  it('条件变了以后，旧一轮迟到的结果丢弃', async () => {
    const fake = fakeSearch()
    const first = deferred<unknown>()
    let round = 0
    fake.on(() => (++round <= 4 ? first.promise : Promise.resolve({ items: [hit(2, '新')], total: 1 })) as Promise<unknown>)
    const r = runner(fake)
    r.search(criteria({ keyword: '旧' }))
    await vi.advanceTimersByTimeAsync(300)
    r.search(criteria({ keyword: '新' }))
    await vi.advanceTimersByTimeAsync(1200) // 第二轮发出并返回
    first.resolve({ items: [hit(1, '旧')], total: 99 })
    await vi.advanceTimersByTimeAsync(0)
    expect(r.current.keyword).toBe('新')
    expect(r.current.messages.total).toBe(1)
    expect(r.current.messages.items[0]?.message.seq).toBe(2)
  })

  it('结果过多、服务不可用、不在会话里：各自的状态和建议的筛选', async () => {
    const fake = fakeSearch()
    fake.on((call) => {
      if (call.kind === 'messages') return Promise.reject(new ApiError(422, 'search_too_broad', '结果过多，请缩小范围', { suggest: ['conv_id', 'time'] }))
      if (call.kind === 'files') return Promise.reject(new ApiError(503, 'unavailable', '搜索服务暂不可用'))
      return Promise.reject(new ApiError(403, 'not_member', '不在会话里'))
    })
    const r = runner(fake)
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    expect(r.current.messages).toMatchObject({ status: 'too-broad', suggest: ['conv_id', 'time'] })
    expect(r.current.files).toMatchObject({ status: 'unavailable' })
    expect(r.current.spaces).toMatchObject({ status: 'not-member' })
  })

  it('其他失败记下原因；网络直接断开也算失败', async () => {
    const fake = fakeSearch()
    let n = 0
    fake.on(() => {
      n++
      if (n === 1) return Promise.reject(new ApiError(500, 'internal', '服务器开小差了'))
      return Promise.reject(new TypeError('Failed to fetch'))
    })
    const r = runner(fake)
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    expect(r.current.messages).toMatchObject({ status: 'failed', error: '服务器开小差了' })
    expect(r.current.files).toMatchObject({ status: 'failed', error: '搜索没有完成，请稍后再试' })
  })

  it('响应结构不对（比如 200 但 items 不是数组）：按失败处理，坏数据不进结果，也不拖住下一轮', async () => {
    const fake = fakeSearch()
    let n = 0
    fake.on((call) => {
      if (call.kind !== 'messages') return Promise.resolve({ items: [], total: 0 })
      n++
      if (n === 1) return Promise.resolve({ err: { code: 'internal' } } as unknown as SearchPage)
      if (n === 2) return Promise.resolve({ items: [hit(2, 'b')], total: 2, next_cursor: 'c2' })
      return Promise.resolve({ total: 2 } as unknown as SearchPage)
    })
    const r = runner(fake)
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    expect(r.current.messages).toMatchObject({ status: 'failed', items: [], error: '搜索没有完成，请稍后再试' })

    r.search(criteria({ senderId: 21 }))
    await vi.advanceTimersByTimeAsync(1200)
    expect(r.current.messages.items.map((h) => h.message.seq)).toEqual([2])
    await r.loadMore('messages')
    expect(r.current.messages).toMatchObject({ status: 'ready', moreError: '没有取到更多结果', nextCursor: 'c2' })
    expect(r.current.messages.items.map((h) => h.message.seq)).toEqual([2])
  })

  it('搜索过于频繁：隔 800 毫秒重试一次，成功就照常显示；再被拒才提示', async () => {
    const fake = fakeSearch()
    let files = 0
    let spaces = 0
    fake.on((call) => {
      if (call.kind === 'messages') return Promise.resolve({ items: [], total: 0 })
      if (call.kind === 'files') return ++files === 1 ? Promise.reject(new ApiError(429, 'rate_limited', '搜索过于频繁')) : Promise.resolve({ items: [fileHit(1)], total: 1 })
      return ++spaces <= 2 ? Promise.reject(new ApiError(429, 'rate_limited', '搜索过于频繁')) : Promise.reject(new ApiError(429, 'rate_limited', '搜索过于频繁'))
    })
    const r = runner(fake)
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    expect(r.current.files.status).toBe('loading') // 等着重试，不先报错
    await vi.advanceTimersByTimeAsync(799)
    expect(r.current.files.status).toBe('loading')
    await vi.advanceTimersByTimeAsync(1)
    expect(r.current.files).toMatchObject({ status: 'ready', total: 1 })
    await vi.advanceTimersByTimeAsync(800)
    expect(r.current.spaces).toMatchObject({ status: 'rate-limited' })
    expect(fake.calls.filter((c) => c.kind === 'spaces')).toHaveLength(2)
  })

  it('加载更多：带上一页的游标，结果接在后面；没有下一页时不再请求', async () => {
    const fake = fakeSearch()
    let n = 0
    fake.on((call) => {
      if (call.kind !== 'messages') return Promise.resolve({ items: [], total: 0 })
      n++
      return Promise.resolve(n === 1 ? { items: [hit(3, 'c'), hit(2, 'b')], total: 3, next_cursor: 'c2' } : { items: [hit(1, 'a')], total: 3, total_capped: true })
    })
    const r = runner(fake)
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    await r.loadMore('messages')
    expect(fake.calls.at(-1)?.query).toMatchObject({ cursor: 'c2', q: '评审' })
    expect(r.current.messages.items.map((h) => h.message.seq)).toEqual([3, 2, 1])
    expect(r.current.messages).toMatchObject({ total: 3, totalCapped: true, nextCursor: undefined, loadingMore: false })
    await r.loadMore('messages')
    await r.loadMore('files')
    expect(fake.calls).toHaveLength(5)
  })

  it('加载更多失败：留在当前结果上给出提示，再点一次重试', async () => {
    const fake = fakeSearch()
    let page = 0
    fake.on((call) => {
      if (call.kind !== 'messages') return Promise.resolve({ items: [], total: 0 })
      page++
      if (page === 2) return Promise.reject(new ApiError(500, 'internal', '服务器开小差了'))
      return Promise.resolve(page === 1 ? { items: [hit(2, 'b')], total: 2, next_cursor: 'c2' } : { items: [hit(1, 'a')], total: 2 })
    })
    const r = runner(fake)
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    await r.loadMore('messages')
    expect(r.current.messages).toMatchObject({ status: 'ready', moreError: '服务器开小差了', loadingMore: false, nextCursor: 'c2' })
    expect(r.current.messages.items.map((h) => h.message.seq)).toEqual([2])
    await r.loadMore('messages')
    expect(r.current.messages).toMatchObject({ moreError: undefined, nextCursor: undefined })
    expect(r.current.messages.items.map((h) => h.message.seq)).toEqual([2, 1])
  })

  it('翻页的 cursor 失效：点一次就换成新的首页，再点取第二页；重新取也失败时不留着坏的 cursor', async () => {
    const fake = fakeSearch()
    let down = false
    fake.on((call) => {
      const { cursor } = call.query as { cursor?: string }
      if (call.kind !== 'messages') return Promise.resolve({ items: [], total: 0 })
      if (cursor === 'scan') return Promise.reject(new ApiError(400, 'invalid_request', '参数不对', { fields: { cursor: 'invalid' } }))
      if (down) return Promise.reject(new ApiError(503, 'unavailable', ''))
      if (cursor === 'es') return Promise.resolve({ items: [hit(1, 'a')], total: 3 })
      if (fake.calls.filter((c) => c.kind === 'messages').length === 1) return Promise.resolve({ items: [hit(3, 'c')], total: 1, degraded: true, scanned: 5000, next_cursor: 'scan' })
      return Promise.resolve({ items: [hit(3, 'c'), hit(2, 'b')], total: 3, next_cursor: 'es' })
    })
    const r = runner(fake)
    r.search(criteria({ convId: 7 }))
    await vi.advanceTimersByTimeAsync(300)
    expect(r.current.messages).toMatchObject({ degraded: true, nextCursor: 'scan' })
    await r.loadMore('messages')
    expect(fake.calls.at(-1)?.query).toMatchObject({ q: '评审', conv_id: 7, cursor: undefined })
    expect(r.current.messages).toMatchObject({ status: 'ready', total: 3, degraded: false, scanned: undefined, nextCursor: 'es', loadingMore: false, moreError: undefined })
    expect(r.current.messages.items.map((h) => h.message.seq)).toEqual([3, 2])
    await r.loadMore('messages')
    expect(r.current.messages.items.map((h) => h.message.seq)).toEqual([3, 2, 1])

    fake.calls.length = 0
    r.search(criteria({ convId: 7 }))
    await vi.advanceTimersByTimeAsync(1200)
    down = true
    await r.loadMore('messages')
    expect(r.current.messages).toMatchObject({ status: 'unavailable', items: [], nextCursor: undefined, loadingMore: false })
  })

  it('cancel：不再发还没发出的那一轮，在途请求作废，当前结果保留', async () => {
    const fake = fakeSearch()
    const r = runner(fake)
    r.search(criteria({ keyword: '第一次' }))
    await vi.advanceTimersByTimeAsync(300)
    r.search(criteria({ keyword: '第二次' })) // 还在等间隔
    r.cancel()
    await vi.advanceTimersByTimeAsync(3000)
    expect(fake.calls).toHaveLength(4)
    expect(r.current.keyword).toBe('第一次')
    // 每次通知都是新的快照对象，界面的浅层监听才看得到变化
    expect(new Set(snapshots).size).toBe(snapshots.length)
  })

  it('桌面端先显示本机结果，服务端结果回来后整体替换；本机没有结果时接着等服务端', async () => {
    const fake = fakeSearch()
    const server = deferred<SearchPage>()
    fake.on((call) => (call.kind === 'messages' ? server.promise : Promise.resolve({ items: [], total: 0 })))
    const local = { searchMessages: vi.fn(async () => ({ items: [{ message: hit(3, '').message, text: '明天评审' }], total: 1 })) }
    const r = runner(fake, { local })
    r.search(criteria({ convId: 1024 }))
    await vi.advanceTimersByTimeAsync(300)
    expect(local.searchMessages).toHaveBeenCalledWith({ q: '评审', conv_id: 1024, sender_id: undefined, from: '2026-12-15T00:00:00.000Z', to: undefined, offset: 0, limit: 50 })
    expect(r.current.messages).toMatchObject({ status: 'ready', local: true, total: 1, fallback: undefined })
    expect(r.current.messages.items[0]!.highlight).toBe(`明天${S}评审${E}`)
    server.resolve({ items: [hit(356, '评审'), hit(300, '评审')], total: 2 })
    await vi.advanceTimersByTimeAsync(0)
    expect(r.current.messages).toMatchObject({ status: 'ready', local: false, total: 2 })
    // 本机没有结果：保持“搜索中”，不先显示“没有找到”
    local.searchMessages.mockResolvedValueOnce({ items: [], total: 0 })
    fake.on(() => new Promise(() => {}))
    r.search(criteria({ keyword: '周报' }))
    await vi.advanceTimersByTimeAsync(1200)
    expect(r.current.messages.status).toBe('loading')
  })

  it('服务端搜不了（不可用、连不上）时留着本机结果并标出原因；结果过多以服务端为准', async () => {
    const fake = fakeSearch()
    let error: unknown = new ApiError(503, 'unavailable', '搜索服务暂不可用')
    fake.on((call) => (call.kind === 'messages' ? Promise.reject(error) : Promise.resolve({ items: [], total: 0 })))
    const local = { searchMessages: vi.fn(async () => ({ items: [{ message: hit(3, '').message, text: '评审' }], total: 1 })) }
    const r = runner(fake, { local })
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    expect(r.current.messages).toMatchObject({ status: 'ready', local: true, fallback: 'unavailable' })
    error = new TypeError('Failed to fetch')
    r.search(criteria({ keyword: '评审 纪要' }))
    await vi.advanceTimersByTimeAsync(1200)
    expect(r.current.messages).toMatchObject({ status: 'ready', local: true, fallback: 'failed' })
    error = new ApiError(400, 'search_too_broad', '结果过多', { suggest: ['time'] })
    r.search(criteria({ keyword: '评' }))
    await vi.advanceTimersByTimeAsync(1200)
    expect(r.current.messages).toMatchObject({ status: 'too-broad', local: false, items: [] })
    // 本机也没有结果：照常提示服务端的失败
    local.searchMessages.mockResolvedValue({ items: [], total: 0 })
    error = new ApiError(503, 'unavailable', '搜索服务暂不可用')
    r.search(criteria({ keyword: '月报' }))
    await vi.advanceTimersByTimeAsync(1200)
    expect(r.current.messages).toMatchObject({ status: 'unavailable', local: false })
  })

  it('本机结果的下一页从本地库取，游标是本地偏移', async () => {
    const fake = fakeSearch()
    fake.on((call) => (call.kind === 'messages' ? Promise.reject(new TypeError('Failed to fetch')) : Promise.resolve({ items: [], total: 0 })))
    const local = {
      searchMessages: vi.fn(async (q: { offset?: number }) =>
        q.offset ? { items: [{ message: hit(1, '').message, text: '评审' }], total: 2 } : { items: [{ message: hit(2, '').message, text: '评审' }], total: 2, next_offset: 1 },
      ),
    }
    const r = runner(fake, { local, pageSize: 1 })
    r.search(criteria())
    await vi.advanceTimersByTimeAsync(300)
    expect(r.current.messages).toMatchObject({ local: true, nextCursor: '1', fallback: 'failed' })
    await r.loadMore('messages')
    expect(local.searchMessages).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 1, limit: 1 }))
    expect(r.current.messages.items.map((h) => h.message.seq)).toEqual([2, 1])
    expect(r.current.messages.nextCursor).toBeUndefined()
  })
})

describe('本机结果的高亮片段', () => {
  it('从第一个命中前 20 字开始取 100 字，命中处加标记；不截断表情', () => {
    expect(localHighlight('明天上午十点评审', '评审 十点')).toBe(`明天上午${S}十点${E}${S}评审${E}`)
    const long = '前'.repeat(50) + '评审' + '后'.repeat(200)
    const snippet = localHighlight(long, '评审')
    expect(snippet).toBe('…' + '前'.repeat(20) + `${S}评审${E}` + '后'.repeat(78) + '…')
    expect(localHighlight('😀'.repeat(30) + 'Review', 'review', 10)).toBe('…' + '😀'.repeat(4) + `${S}Review${E}`)
    expect(localHighlight('没有命中', '评审')).toBe('没有命中')
  })
})
