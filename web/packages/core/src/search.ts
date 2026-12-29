/**
 * 搜索（搜索界面交付项）：关键词规则、高亮片段、时间范围换算，以及带节流和过期丢弃的搜索调度。
 * 规则同 docs/api/http/search.md；界面只管给出条件、收快照，桌面端接入本地库检索时也复用这里的调度。
 *
 * - 全局搜索一轮并发 4 个请求：消息、聊天文件（scope=chat）、文件库文件（scope=space）、公告；
 *   公告接口没有会话、发送人两个条件，选了其中一个就不查公告；
 *   联系人和群不经服务端，由界面在通讯录和会话列表里找；
 * - 频率限制是每人每秒 5 次（几个接口合计），所以连续输入时先等停顿、两轮之间留间隔；
 * - 条件变了之后，旧一轮迟到的结果一律丢弃；
 * - 桌面端先查本地库（只有消息一类），本机结果先显示，服务端结果回来后整体替换；服务端不可用、连不上或
 *   过于频繁时留着本机结果并标出 fallback（「本地加密库、登录态与本地搜索」）。
 */
import type { SearchFileHit, SearchFilesQuery, SearchMessageHit, SearchMessagesQuery, SearchNoticeHit, SearchNoticesQuery } from '@im/protocol'
import type { LocalSearchPage, LocalSearchQuery } from './desktop-store'
import { formatClock, formatListTime, formatMessageTime } from './present'
import { ApiError } from './rest'
import type { StoredConversation } from './store-adapter'

// ---- 关键词 ----

/** 关键词去掉首尾空白后 1–100 个字（search.md「关键词」）。 */
export const SEARCH_MAX_KEYWORD = 100
/** 命中总数只精确统计到这个数，超过时显示“10000+”。 */
export const SEARCH_TOTAL_CAP = 10000

export function normalizeKeyword(keyword: string): string {
  return keyword.trim()
}

/** 关键词能不能拿来搜：空或超长时返回原因，可以搜时返回 undefined。 */
export function keywordProblem(keyword: string): 'empty' | 'too-long' | undefined {
  const length = [...normalizeKeyword(keyword)].length
  return length === 0 ? 'empty' : length > SEARCH_MAX_KEYWORD ? 'too-long' : undefined
}

// ---- 高亮 ----

/** 服务端在片段里标出命中文字用的两个私有区字符：U+E000 开始、U+E001 结束（search.md「命中片段与高亮」）。 */
export const HIGHLIGHT_START = '\uE000'
export const HIGHLIGHT_END = '\uE001'
const MARKER = /[\uE000\uE001]/g

/** 片段切成的小段：hit 为 true 的是命中的文字。 */
export interface HighlightPart {
  text: string
  hit: boolean
}

/**
 * 把带标记的片段切成小段。片段是纯文本：两个标记之间的加高亮样式，其余原样显示，不当作 HTML。
 * 缺少结束标记时，剩下的都当普通文字，不吞字。
 */
export function splitHighlight(text: string): HighlightPart[] {
  const parts: HighlightPart[] = []
  const add = (piece: string, hit: boolean): void => {
    const clean = piece.replace(MARKER, '')
    if (!clean) return
    const last = parts[parts.length - 1]
    if (last && last.hit === hit) last.text += clean
    else parts.push({ text: clean, hit })
  }
  let rest = text
  while (rest) {
    const start = rest.indexOf(HIGHLIGHT_START)
    if (start < 0) {
      add(rest, false)
      break
    }
    if (start > 0) add(rest.slice(0, start), false)
    const end = rest.indexOf(HIGHLIGHT_END, start + 1)
    if (end < 0) {
      add(rest.slice(start + 1), false)
      break
    }
    add(rest.slice(start + 1, end), true)
    rest = rest.slice(end + 1)
  }
  return parts
}

/**
 * 整条消息里给关键词的每处出现加标记。右侧上下文里的命中消息要用：服务端只给片段，不给整条的高亮。
 * 关键词里用空格分开的词各自算，不区分大小写；没有命中的原文原样返回。
 */
export function markKeyword(text: string, keyword: string): HighlightPart[] {
  const terms = [...new Set(normalizeKeyword(keyword).toLowerCase().split(/\s+/).filter(Boolean))]
  const pattern = terms.map(escapeRegExp).join('|')
  if (!text) return []
  if (!pattern) return [{ text, hit: false }]
  const parts: HighlightPart[] = []
  let last = 0
  for (const match of text.matchAll(new RegExp(pattern, 'gi'))) {
    const at = match.index ?? 0
    if (at > last) parts.push({ text: text.slice(last, at), hit: false })
    parts.push({ text: match[0], hit: true })
    last = at + match[0].length
  }
  if (last < text.length) parts.push({ text: text.slice(last), hit: false })
  return parts
}

/**
 * 本地结果的高亮片段：同服务端的格式（search.md「命中片段与高亮」），约 100 字，从第一个命中前 20 字（不超过五分之一）开始；
 * 命中处用 U+E000、U+E001 标出，
 * 前后截掉了的加“…”。按字符（码点）截，不截断表情。
 */
export function localHighlight(text: string, keyword: string, max = 100): string {
  const parts = markKeyword(text, keyword).map((p) => ({ chars: [...p.text], hit: p.hit }))
  const length = parts.reduce((n, p) => n + p.chars.length, 0)
  let first = 0
  for (const p of parts) {
    if (p.hit) break
    first += p.chars.length
  }
  if (first >= length) first = 0
  const start = Math.max(0, Math.min(first - Math.min(20, Math.floor(max / 5)), length - max))
  let out = ''
  let at = 0
  for (const p of parts) {
    const piece = p.chars.slice(Math.max(0, start - at), Math.max(0, start + max - at)).join('')
    if (piece) out += p.hit ? HIGHLIGHT_START + piece + HIGHLIGHT_END : piece
    at += p.chars.length
  }
  return (start > 0 ? '…' : '') + out + (start + max < length ? '…' : '')
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

// ---- 时间 ----

/** 时间筛选：原型里的三个固定范围；自定义由界面给起止日期。 */
export type SearchTimePreset = '30d' | '7d' | 'today'

/** 接口的 from（含）、to（不含），RFC 3339；不出现的表示这一头不限。 */
export interface SearchTimeRange {
  from?: string
  to?: string
}

/** 三个固定范围各往前推几天（含今天）。 */
const PRESET_DAYS: Record<SearchTimePreset, number> = { today: 0, '7d': 6, '30d': 29 }

/**
 * “最近 30 天”“最近 7 天”“今天”换算成接口的时间范围：按本地时间的日界算，含今天，只有起点。
 * 用日期运算而不是减毫秒数，夏令时切换的那天也不会偏一小时。
 */
export function presetTimeRange(preset: SearchTimePreset, now = Date.now()): SearchTimeRange {
  const d = new Date(now)
  return { from: new Date(d.getFullYear(), d.getMonth(), d.getDate() - PRESET_DAYS[preset]).toISOString() }
}

/**
 * 自定义时间：起止日期（YYYY-MM-DD，本地时间），从起始日 0 点（含）到截止日之后一天的 0 点（不含）；
 * 只填一头时另一头不限。日期不是真实日期，或起始晚于截止时返回 undefined。
 */
export function customTimeRange(fromDate: string, toDate: string): SearchTimeRange | undefined {
  const from = parseLocalDate(fromDate)
  const to = parseLocalDate(toDate)
  if ((fromDate && !from) || (toDate && !to)) return undefined
  if (from && to && from > to) return undefined
  return {
    from: from?.toISOString(),
    to: to ? new Date(to.getFullYear(), to.getMonth(), to.getDate() + 1).toISOString() : undefined,
  }
}

function parseLocalDate(text: string): Date | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(text)
  if (!m) return undefined
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  return d.getMonth() === Number(m[2]) - 1 && d.getDate() === Number(m[3]) ? d : undefined
}

/** 搜索结果里的时间：今天 10:42 / 昨天 / 周一 / 12 月 12 日 / 2026 年 12 月 12 日（原型 Search）。 */
export function formatResultTime(ms: number, now = Date.now()): string {
  const clock = formatClock(ms)
  // formatMessageTime 只在今天只给时刻
  return formatMessageTime(ms, now) === clock ? `今天 ${clock}` : formatListTime(ms, now)
}

/** 页签上的数量：命中总数，达到上限时显示“10000+”。 */
export function formatTotal(total: number | undefined, capped?: boolean): string {
  return total === undefined ? '' : capped ? `${SEARCH_TOTAL_CAP}+` : String(total)
}

/**
 * 全局搜索里的群：不经服务端，在本人会话列表的群里按群名找（已退出、已解散的群也在列表里）。
 * 联系人同理，用 OrgBook.search。
 */
export function searchGroups(keyword: string, conversations: StoredConversation[]): StoredConversation[] {
  const q = normalizeKeyword(keyword).toLowerCase()
  return q ? conversations.filter((c) => c.type === 'group' && (c.name ?? '').toLowerCase().includes(q)) : []
}

// ---- 调度 ----

export type SearchKind = 'messages' | 'files' | 'spaces' | 'notices'

/**
 * 一类结果的状态：
 * idle 还没有搜 · loading 搜索中 · ready 有结果（可能是 0 条）· too-broad 结果过多，请缩小范围 ·
 * unavailable 搜索服务暂不可用 · rate-limited 搜索过于频繁 · not-member 已不在这个会话里 · failed 其他失败
 */
export type SearchStatus = 'idle' | 'loading' | 'ready' | 'too-broad' | 'unavailable' | 'rate-limited' | 'not-member' | 'failed'

export interface SearchBucket<T> {
  status: SearchStatus
  items: T[]
  total: number | undefined
  totalCapped: boolean
  /** 下一页游标；没有下一页时为 undefined。 */
  nextCursor: string | undefined
  loadingMore: boolean
  /** 下一页没取到时的提示；再点一次“加载更多”重试。 */
  moreError: string | undefined
  /** 会话内搜索时搜索服务不可用，服务端退回了 MySQL：只搜了这个会话最近 1 万条消息。 */
  degraded: boolean
  scanned: number | undefined
  /** 结果过多时服务端建议加的筛选：conv_id、sender_id、time。 */
  suggest: string[]
  /** 失败原因（status 为 failed 时）。 */
  error: string | undefined
  /** 结果来自本机的本地库（桌面端；服务端结果回来前先显示，或服务端搜不了时留着）。 */
  local: boolean
  /** 显示的是本机结果，因为服务端这次搜不了：unavailable、rate-limited 或 failed（连不上等）。 */
  fallback: SearchStatus | undefined
}

export interface SearchCriteria {
  keyword: string
  /** 会话内搜索：只搜这个会话。 */
  convId?: number
  senderId?: number
  from?: string
  to?: string
}

export interface SearchSnapshot {
  keyword: string
  messages: SearchBucket<SearchMessageHit>
  files: SearchBucket<SearchFileHit>
  spaces: SearchBucket<SearchFileHit>
  /** 公告；选了会话或发送人时不查，停在 idle。 */
  notices: SearchBucket<SearchNoticeHit>
}

export interface SearchRunnerOptions {
  /** 停止输入多久后发出请求。 */
  debounceMs?: number
  /** 两轮搜索起点的最短间隔：一轮并发 4 个请求，频率限制是每人每秒 5 次。 */
  minIntervalMs?: number
  /** 被频率限制拒绝后隔多久重试一次。 */
  retryDelayMs?: number
  pageSize?: number
  /** 桌面端的本地库检索（DesktopSyncStore）；浏览器端不传。 */
  local?: { searchMessages(query: LocalSearchQuery): Promise<LocalSearchPage> }
}

/** 一页结果：消息接口多带 degraded、scanned。 */
export interface SearchPage {
  items: unknown[]
  total: number
  next_cursor?: string
  total_capped?: boolean
  degraded?: boolean
  scanned?: number
}

function emptyBucket<T>(): SearchBucket<T> {
  return {
    status: 'idle',
    items: [],
    total: undefined,
    totalCapped: false,
    nextCursor: undefined,
    loadingMore: false,
    moreError: undefined,
    degraded: false,
    scanned: undefined,
    suggest: [],
    error: undefined,
    local: false,
    fallback: undefined,
  }
}

function emptySnapshot(keyword: string, status: SearchStatus): SearchSnapshot {
  return {
    keyword,
    messages: { ...emptyBucket<SearchMessageHit>(), status },
    files: { ...emptyBucket<SearchFileHit>(), status },
    spaces: { ...emptyBucket<SearchFileHit>(), status },
    notices: { ...emptyBucket<SearchNoticeHit>(), status },
  }
}

function withBucket(snapshot: SearchSnapshot, kind: SearchKind, patch: Partial<SearchBucket<unknown>>): SearchSnapshot {
  const next: SearchSnapshot = { ...snapshot }
  next[kind] = { ...snapshot[kind], ...patch } as never
  return next
}

function isAborted(e: unknown): boolean {
  return (e as { name?: string } | undefined)?.name === 'AbortError'
}

function cursorInvalid(e: unknown): boolean {
  return e instanceof ApiError && e.code === 'invalid_request' && (e.details.fields as Record<string, unknown> | undefined)?.cursor === 'invalid'
}

/** 失败响应对应的状态（search.md 各接口的错误表）。 */
function failure(e: unknown): Pick<SearchBucket<never>, 'status' | 'suggest' | 'error'> {
  const err = e instanceof ApiError ? e : undefined
  const suggest = err?.details.suggest
  switch (err?.code) {
    case 'search_too_broad':
      return { status: 'too-broad', suggest: Array.isArray(suggest) ? suggest.filter((s): s is string => typeof s === 'string') : [], error: undefined }
    case 'unavailable':
      return { status: 'unavailable', suggest: [], error: undefined }
    case 'rate_limited':
      return { status: 'rate-limited', suggest: [], error: undefined }
    case 'not_member':
      return { status: 'not-member', suggest: [], error: undefined }
    default:
      return { status: 'failed', suggest: [], error: err?.msg ?? '搜索没有完成，请稍后再试' }
  }
}

export interface SearchSource {
  messages(query: SearchMessagesQuery, signal?: AbortSignal): Promise<SearchPage>
  files(query: SearchFilesQuery, signal?: AbortSignal): Promise<SearchPage>
  notices(query: SearchNoticesQuery, signal?: AbortSignal): Promise<SearchPage>
}

/** 一页结果里的条目；响应结构不对（items 不是数组，比如网关回了别的东西）时返回 undefined，按失败处理。 */
function itemsOf(page: SearchPage | undefined): unknown[] | undefined {
  return Array.isArray(page?.items) ? page.items : undefined
}

/** 结构不对的一页，抛给调用处的 catch，按失败处理。 */
function checkedItems(page: SearchPage | undefined): unknown[] {
  const items = itemsOf(page)
  if (!items) throw new Error('搜索接口返回的结构不对')
  return items
}

export class SearchRunner {
  private readonly api: SearchSource
  private readonly debounceMs: number
  private readonly minIntervalMs: number
  private readonly retryDelayMs: number
  private readonly pageSize: number
  private readonly local: SearchRunnerOptions['local']
  /** 这一轮的服务端消息结果已经定了（成功或失败），迟到的本机结果不再覆盖。 */
  private messagesSettled = 0
  private readonly listeners = new Set<(snapshot: SearchSnapshot) => void>()
  private snapshotValue: SearchSnapshot = emptySnapshot('', 'idle')
  /** 每发一轮加一；回来的结果序号对不上就说明条件已经变了。 */
  private seq = 0
  private criteria: SearchCriteria | undefined
  private lastStart = Number.NEGATIVE_INFINITY
  private timer: ReturnType<typeof setTimeout> | undefined
  private controller: AbortController | undefined
  private readonly moreTokens: Record<SearchKind, number> = { messages: 0, files: 0, spaces: 0, notices: 0 }

  /** api 一般是 im.search；桌面端要先查本地库时换成自己的实现，形状同 SearchSource。 */
  constructor(api: SearchSource, options: SearchRunnerOptions = {}) {
    this.api = api
    this.debounceMs = options.debounceMs ?? 300
    this.minIntervalMs = options.minIntervalMs ?? 1200
    this.retryDelayMs = options.retryDelayMs ?? 800
    this.pageSize = options.pageSize ?? 50
    this.local = options.local
  }

  get current(): SearchSnapshot {
    return this.snapshotValue
  }

  subscribe(listener: (snapshot: SearchSnapshot) => void): () => void {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  /**
   * 搜一轮。停止输入 debounceMs 毫秒后才发请求，并且两轮的起点至少隔 minIntervalMs；
   * 这期间条件又变了就只搜最后一次的。关键词为空或超长时不发请求，直接回到空状态。
   */
  search(criteria: SearchCriteria): void {
    this.criteria = criteria
    this.clearTimer()
    const keyword = normalizeKeyword(criteria.keyword)
    if (keywordProblem(keyword)) {
      this.controller?.abort()
      this.seq++
      this.criteria = undefined
      this.snapshotValue = emptySnapshot(keyword, 'idle')
      this.emit()
      return
    }
    const wait = Math.max(this.debounceMs, this.minIntervalMs - (Date.now() - this.lastStart))
    this.timer = setTimeout(() => {
      this.timer = undefined
      void this.start()
    }, wait)
  }

  /** 取某一类的下一页；没有下一页或正在取时不做任何事。 */
  async loadMore(kind: SearchKind): Promise<void> {
    const criteria = this.criteria
    const bucket = this.snapshotValue[kind]
    if (!criteria || bucket.status !== 'ready' || !bucket.nextCursor || bucket.loadingMore) return
    const seq = this.seq
    const token = ++this.moreTokens[kind]
    this.patch(kind, { loadingMore: true, moreError: undefined })
    try {
      const page = bucket.local
        ? await this.localPage(criteria, Number(bucket.nextCursor))
        : await this.request(kind, criteria, bucket.nextCursor)
      const items = checkedItems(page)
      if (seq !== this.seq || token !== this.moreTokens[kind]) return
      this.patch(kind, {
        items: [...bucket.items, ...(items as never[])],
        total: page.total,
        totalCapped: !!page.total_capped,
        nextCursor: page.next_cursor || undefined,
        loadingMore: false,
      })
    } catch (e) {
      if (seq !== this.seq || token !== this.moreTokens[kind] || isAborted(e)) return
      // 翻页的凭据失效了（比如首页是降级时搜的，搜索服务又恢复了）：按 search.md 从首页重新搜，整个换掉
      if (cursorInvalid(e)) return this.fill(kind, seq, () => this.request(kind, criteria))
      this.patch(kind, { loadingMore: false, moreError: e instanceof ApiError ? e.msg : '没有取到更多结果' })
    }
  }

  /** 不再等还没发出的那一轮，并丢弃在途请求的结果；当前显示的结果保留。 */
  cancel(): void {
    this.clearTimer()
    this.controller?.abort()
    this.seq++
    this.criteria = undefined
  }

  /** 清空（退出登录时）。 */
  reset(): void {
    this.cancel()
    this.lastStart = Number.NEGATIVE_INFINITY
    this.snapshotValue = emptySnapshot('', 'idle')
    this.emit()
  }

  private async start(): Promise<void> {
    const criteria = this.criteria
    if (!criteria) return
    this.clearTimer()
    this.controller?.abort()
    const controller = new AbortController()
    this.controller = controller
    const seq = ++this.seq
    this.lastStart = Date.now()
    const withNotices = !criteria.convId && !criteria.senderId
    this.snapshotValue = emptySnapshot(normalizeKeyword(criteria.keyword), 'loading')
    if (!withNotices) this.snapshotValue.notices.status = 'idle'
    this.emit()
    const signal = controller.signal
    const scoped = { conv_id: criteria.convId, sender_id: criteria.senderId }
    const local = this.fillLocal(seq, criteria)
    await Promise.all([
      this.fill('messages', seq, () => this.api.messages({ ...this.query(criteria), ...scoped, limit: this.pageSize }, signal), true, local),
      this.fill('files', seq, () => this.api.files({ ...this.query(criteria), ...scoped, scope: 'chat', limit: this.pageSize }, signal)),
      this.fill('spaces', seq, () => this.api.files({ ...this.query(criteria), scope: 'space', limit: this.pageSize }, signal)),
      withNotices && this.fill('notices', seq, () => this.api.notices({ ...this.query(criteria), limit: this.pageSize }, signal)),
    ])
  }

  private query(criteria: SearchCriteria, cursor?: string): { q: string; from?: string; to?: string; cursor?: string } {
    return { q: normalizeKeyword(criteria.keyword), from: criteria.from, to: criteria.to, cursor }
  }

  /** 不带 cursor 是首页。 */
  private request(kind: SearchKind, criteria: SearchCriteria, cursor?: string): Promise<SearchPage> {
    const signal = this.controller?.signal
    const query = this.query(criteria, cursor)
    const scoped = { conv_id: criteria.convId, sender_id: criteria.senderId }
    const limit = this.pageSize
    if (kind === 'messages') return this.api.messages({ ...query, ...scoped, limit }, signal)
    if (kind === 'notices') return this.api.notices({ ...query, limit }, signal)
    return this.api.files({ ...query, ...(kind === 'files' ? scoped : {}), scope: kind === 'files' ? 'chat' : 'space', limit }, signal)
  }

  /** 本地库的一页：命中片段在这里按关键词生成；游标是本地偏移。 */
  private async localPage(criteria: SearchCriteria, offset: number): Promise<SearchPage> {
    const q = normalizeKeyword(criteria.keyword)
    const page = await this.local!.searchMessages({
      q,
      conv_id: criteria.convId,
      sender_id: criteria.senderId,
      from: criteria.from,
      to: criteria.to,
      offset,
      limit: this.pageSize,
    })
    return {
      items: page.items.map((hit) => ({ message: hit.message, highlight: localHighlight(hit.text, q) })),
      total: page.total,
      next_cursor: page.next_offset === undefined ? undefined : String(page.next_offset),
    }
  }

  /** 先显示本机结果（服务端结果还没回来时）；本地库出错不影响服务端搜索。 */
  private async fillLocal(seq: number, criteria: SearchCriteria): Promise<void> {
    if (!this.local) return
    try {
      const page = await this.localPage(criteria, 0)
      // 本机没有结果时不显示“没有找到”，接着等服务端
      if (seq !== this.seq || this.messagesSettled === seq || !page.items.length) return
      this.patch('messages', {
        status: 'ready',
        items: page.items as never[],
        total: page.total,
        nextCursor: page.next_cursor,
        local: true,
      })
    } catch {
      /* 只是少了本机结果 */
    }
  }

  private async fill(
    kind: SearchKind,
    seq: number,
    run: () => Promise<SearchPage>,
    retryOnRateLimit = true,
    local: Promise<void> = Promise.resolve(),
  ): Promise<void> {
    try {
      const page = await run()
      const items = checkedItems(page)
      if (seq !== this.seq) return
      if (kind === 'messages') {
        this.messagesSettled = seq
        this.moreTokens.messages++ // 正在取的本机下一页作废
      }
      this.patch(kind, {
        local: false,
        fallback: undefined,
        status: 'ready',
        items: items as never[],
        total: page.total,
        totalCapped: !!page.total_capped,
        nextCursor: page.next_cursor || undefined,
        loadingMore: false,
        moreError: undefined,
        degraded: !!page.degraded,
        scanned: page.scanned,
      })
    } catch (e) {
      if (seq !== this.seq || isAborted(e)) return
      const result = failure(e)
      // 频率限制：只重试一次，还是不行就提示搜索过于频繁
      if (result.status === 'rate-limited' && retryOnRateLimit) {
        setTimeout(() => {
          if (seq === this.seq) void this.fill(kind, seq, run, false, local)
        }, this.retryDelayMs)
        return
      }
      if (kind === 'messages') {
        await local
        if (seq !== this.seq) return
        this.messagesSettled = seq
        // 服务端搜不了，本机有结果就留着；结果过多、已不在会话里以服务端为准
        const shown = this.snapshotValue.messages
        if (shown.local && shown.items.length && ['unavailable', 'rate-limited', 'failed'].includes(result.status)) {
          this.patch(kind, { fallback: result.status })
          return
        }
      }
      this.patch(kind, { ...result, local: false, items: [], total: undefined, nextCursor: undefined, loadingMore: false })
    }
  }

  private patch(kind: SearchKind, patch: Partial<SearchBucket<unknown>>): void {
    this.snapshotValue = withBucket(this.snapshotValue, kind, patch)
    this.emit()
  }

  private emit(): void {
    for (const listener of this.listeners) listener(this.snapshotValue)
  }

  private clearTimer(): void {
    if (this.timer !== undefined) clearTimeout(this.timer)
    this.timer = undefined
  }
}
