/**
 * 公告的数据：我收到的、我发布的、详情，以及没点“已阅”的重要公告（弹窗）。
 * 推送可能丢，登录和每次重连后都重新取一次（notices.md「event.push」）。
 */
import { computed, ref, shallowRef, watch } from 'vue'
import { ApiError, isNoticeGone, noticeErrorText } from '@im/core'
import {
  EventNoticeNew,
  EventNoticeRecalled,
  EventNoticeState,
  type Frame,
  type NoticeComposeOptions,
  type NoticeDetail,
  type NoticeNewEvent,
  type NoticePublishedItem,
  type NoticeReadResponse,
  type NoticeRecalledEvent,
  type NoticeStateEvent,
  type NoticeSummary,
} from '@im/protocol'
import { im } from '../client'
import { toast } from '../im/notify'
import { connection, meId, view } from '../im/session'
import { go, route } from './route'

const PAGE = 30

interface Paged<T> {
  status: 'loading' | 'ready' | 'failed'
  items: T[]
  cursor: string
}
const empty = <T>(): Paged<T> => ({ status: 'loading', items: [], cursor: '' })

export const received = shallowRef<Paged<NoticeSummary>>(empty())
export const published = shallowRef<Paged<NoticePublishedItem>>(empty())
export const loadingMore = ref(false)
export const unreadCount = ref(0)
/** unreadCount 取到过了；在这之前的 0 不作数。 */
export const unreadKnown = ref(false)

function setUnread(n: number): void {
  unreadCount.value = n
  unreadKnown.value = true
}

/** 没点“已阅”的重要公告，新的在前。 */
export const unacked = shallowRef<NoticeSummary[]>([])
/** 发布页的选项；普通用户没有，据此隐藏发布入口。 */
export const composeOptions = shallowRef<NoticeComposeOptions>()

export interface DetailState {
  id: number
  status: 'loading' | 'ready' | 'failed' | 'gone'
  error: string
  notice?: NoticeDetail
}
export const detail = shallowRef<DetailState>()

const active = computed(() => view.value === 'notices' && meId.value > 0)

// ---- 我收到的、我发布的 ----

let listToken = 0

export async function loadReceived(more = false): Promise<void> {
  const r = route.value
  if (r.at !== 'list' || (r.tab !== 'all' && r.tab !== 'unread')) return
  const mine = ++listToken
  const cur = received.value
  loadingMore.value = more
  try {
    const res = await im.notices.list({ filter: r.tab, limit: PAGE, cursor: more ? cur.cursor : undefined })
    if (mine !== listToken) return
    received.value = { status: 'ready', items: more ? [...cur.items, ...res.items] : res.items, cursor: res.next_cursor ?? '' }
    setUnread(res.unread_count)
  } catch {
    if (mine === listToken && !cur.items.length) received.value = { ...empty(), status: 'failed' }
  } finally {
    if (mine === listToken) loadingMore.value = false
  }
}

export async function loadPublished(more = false): Promise<void> {
  const mine = ++listToken
  const cur = published.value
  loadingMore.value = more
  try {
    const res = await im.notices.published({ limit: PAGE, cursor: more ? cur.cursor : undefined })
    if (mine !== listToken) return
    published.value = { status: 'ready', items: more ? [...cur.items, ...res.items] : res.items, cursor: res.next_cursor ?? '' }
  } catch (e) {
    if (mine !== listToken) return
    // 不能发布公告的人打开了别人给的地址：回到收到的公告
    if (e instanceof ApiError && e.code === 'forbidden') go({ at: 'list', tab: 'all' })
    else if (!cur.items.length) published.value = { ...empty(), status: 'failed' }
  } finally {
    if (mine === listToken) loadingMore.value = false
  }
}

async function loadComposeOptions(): Promise<void> {
  const who = meId.value
  try {
    const res = await im.notices.composeOptions()
    if (who === meId.value) composeOptions.value = res
  } catch (e) {
    // 只有明确不能发布时才收起入口；网络问题保留原来的
    if (e instanceof ApiError && e.code === 'forbidden') composeOptions.value = undefined
  }
}

// ---- 详情 ----

export async function loadDetail(id: number): Promise<void> {
  const kept = detail.value?.id === id ? detail.value.notice : undefined
  detail.value = { id, status: kept ? 'ready' : 'loading', error: '', notice: kept }
  try {
    const notice = await im.notices.get(id)
    if (detail.value?.id !== id) return
    detail.value = { id, status: 'ready', error: '', notice }
    if (notice.is_recipient && !notice.read_at && !notice.recalled_at) await markRead(id)
  } catch (e) {
    if (detail.value?.id !== id) return
    if (isNoticeGone(e)) {
      detail.value = { id, status: 'gone', error: noticeErrorText(e) }
      forget(id)
    } else if (!kept) detail.value = { id, status: 'failed', error: noticeErrorText(e, '公告没有取到') }
  }
}

/** 换掉详情里的公告（撤回后服务端给了新的）。 */
export function setNotice(notice: NoticeDetail): void {
  if (detail.value?.id === notice.id) detail.value = { ...detail.value, status: 'ready', notice }
}

async function markRead(id: number): Promise<void> {
  try {
    applyState(id, await im.notices.read(id))
  } catch {
    /* 没记上的，下次打开再记 */
  }
}

/** 点“我已阅读”；返回没成功的原因。公告已经撤回的，直接收起弹窗。 */
export async function ack(id: number): Promise<string | undefined> {
  try {
    applyState(id, await im.notices.ack(id))
    return undefined
  } catch (e) {
    if (!isNoticeGone(e)) return noticeErrorText(e, '没有提交成功，请重试')
    forget(id)
    toast(noticeErrorText(e), 'warn')
    return undefined
  }
}

// ---- 阅读状态同步到各处 ----

function patchReceived(change: (items: NoticeSummary[]) => NoticeSummary[]): void {
  received.value = { ...received.value, items: change(received.value.items) }
}

function applyState(id: number, state: Pick<NoticeReadResponse, 'read_at' | 'acked_at'> | Pick<NoticeStateEvent, 'read_at' | 'acked_at'>): void {
  const { read_at, acked_at } = state
  patchReceived((items) => items.map((n) => (n.id === id ? { ...n, read_at, acked_at } : n)))
  if (acked_at) unacked.value = unacked.value.filter((n) => n.id !== id)
  const d = detail.value
  if (d?.id === id && d.notice) detail.value = { ...d, notice: { ...d.notice, read_at, acked_at } }
  void loadCounts()
}

/** 看不到了的公告：从列表和弹窗里去掉。 */
function forget(id: number): void {
  patchReceived((items) => items.filter((n) => n.id !== id))
  unacked.value = unacked.value.filter((n) => n.id !== id)
  void loadCounts()
}

/** 未读数和要弹窗的重要公告；一次取不完的，点掉一些后再取下一批。 */
let countToken = 0
async function loadCounts(): Promise<void> {
  if (!meId.value) return
  const mine = ++countToken
  try {
    const res = await im.notices.list({ filter: 'unacked', limit: PAGE })
    if (mine !== countToken) return
    setUnread(res.unread_count)
    unacked.value = res.items
  } catch {
    /* 重连后会再取 */
  }
}

/**
 * 现在要弹的重要公告：先弹最新的一条。正在看一条还没点“已阅”的公告全文时先不弹，
 * 全文页里也有“我已阅读”；没点就离开的会再弹出来。
 * 降级时先收起：点“已阅”要服务器，一直挡着就不能聊天。重新连上后按服务端的列表重取，还没点的再弹。
 */
export const popup = computed<NoticeSummary | undefined>(() => {
  if (connection.value === 'degraded') return undefined
  const r = route.value
  if (view.value === 'notices' && r.at === 'detail' && unacked.value.some((n) => n.id === r.id)) return undefined
  return unacked.value[0]
})

// ---- 位置变化、重连、推送 ----

function loadPage(): void {
  const r = route.value
  if (r.at === 'detail') void loadDetail(r.id)
  else if (r.at === 'list' && r.tab === 'published') void loadPublished()
  else void loadReceived()
}

watch([active, route], ([on]) => {
  if (!on) return
  received.value = empty()
  published.value = empty()
  if (route.value.at !== 'detail') detail.value = undefined
  loadPage()
})

watch(
  [connection, meId],
  ([state, me]) => {
    if (state !== 'online' || !me) return
    void loadCounts()
    void loadComposeOptions()
    if (active.value) loadPage()
  },
  { immediate: true },
)

watch(meId, (id) => {
  if (id) return
  listToken++
  countToken++
  received.value = empty()
  published.value = empty()
  detail.value = undefined
  unacked.value = []
  unreadCount.value = 0
  unreadKnown.value = false
  composeOptions.value = undefined
})

export function onNoticePush(frame: Frame): void {
  if (frame.t !== 'event.push') return
  const evt = frame.d as { kind?: string }
  if (evt.kind === EventNoticeNew) {
    const { notice } = evt as NoticeNewEvent
    // 立即弹出，再以服务端的列表为准
    if (notice.important && !notice.acked_at) unacked.value = [notice, ...unacked.value.filter((n) => n.id !== notice.id)]
    if (active.value && route.value.at === 'list') loadPage()
    void loadCounts()
  } else if (evt.kind === EventNoticeRecalled) {
    const { notice_id: id } = evt as NoticeRecalledEvent
    const d = detail.value
    // 发布人自己也可能在接收范围里：他仍能看到
    if (d?.id === id && !d.notice?.published_by_me) detail.value = { id, status: 'gone', error: '这条公告已撤回' }
    else if (d?.id === id) void loadDetail(id)
    forget(id)
  } else if (evt.kind === EventNoticeState) {
    const state = evt as NoticeStateEvent
    applyState(state.notice_id, state)
  }
}

im.onPush(onNoticePush)
