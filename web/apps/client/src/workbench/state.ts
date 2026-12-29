/**
 * 工作台页的数据：我的应用、公告栏、文件库卡片，三块各自读取、各自重试。
 * 每次进入工作台和重新连上时都重新取：接入系统的启用、停用和可登录范围变了没有推送。
 */
import { computed, shallowRef, watch, type ShallowRef } from 'vue'
import { primaryMembership, spaceTitle } from '@im/core'
import {
  EventNoticeNew,
  EventNoticeRecalled,
  EventNoticeState,
  type Frame,
  type NoticeSummary,
  type Space,
  type SpaceRecentItem,
  type WorkbenchAppsResponse,
} from '@im/protocol'
import { im } from '../client'
import { homeSpace } from '../files/state'
import { book, connection, meId, view } from '../im/session'
import { unreadCount } from '../notices/state'

export interface Card<T> {
  status: 'loading' | 'ready' | 'failed'
  data: T
}

interface Source<T> {
  state: ShallowRef<Card<T>>
  load(): Promise<void>
  reset(): void
}

/** 一块内容：刷新时保留已经显示的；取不到且还没有内容时才显示失败；回来得晚的旧结果丢掉。 */
function source<T>(initial: T, fetch: () => Promise<T>): Source<T> {
  const state = shallowRef<Card<T>>({ status: 'loading', data: initial })
  let token = 0
  return {
    state,
    async load() {
      const mine = ++token
      if (state.value.status === 'failed') state.value = { status: 'loading', data: initial }
      try {
        const data = await fetch()
        if (mine === token) state.value = { status: 'ready', data }
      } catch {
        if (mine === token && state.value.status !== 'ready') state.value = { status: 'failed', data: initial }
      }
    },
    reset() {
      token++
      state.value = { status: 'loading', data: initial }
    },
  }
}

const NOTICES = 5
const RECENT = 3

const appSource = source<WorkbenchAppsResponse>({ items: [], passwordless_enabled: false }, () => im.workbench.apps())
const noticeSource = source<{ items: NoticeSummary[]; unread: number }>({ items: [], unread: 0 }, async () => {
  const res = await im.notices.list({ filter: 'all', limit: NOTICES })
  return { items: res.items, unread: res.unread_count }
})
const fileSource = source<{ spaces: Space[]; recent: SpaceRecentItem[] }>({ spaces: [], recent: [] }, async () => {
  const [spaces, recent] = await Promise.all([im.spaces.list(), im.spaces.recent(RECENT)])
  // 本人的个人空间写“我的文件”，和文件库里一样
  const names = new Map(spaces.items.map((s) => [s.id, spaceTitle(s, meId.value)]))
  const named = cardSpaces(spaces.items).map((s) => ({ ...s, name: names.get(s.id)! }))
  return { spaces: named, recent: recent.items.map((r) => ({ ...r, space_name: names.get(r.entry.space_id) ?? r.space_name })) }
})

/** 文件库卡片上显示容量的空间：本人主部门的空间和第一个群空间（原型 Workbench）。 */
export function cardSpaces(list: Space[]): Space[] {
  const mine = book.me
  const home = homeSpace(list, mine && primaryMembership(mine)?.dept_id)
  const group = list.find((s) => s.kind === 'group' && s.state === 'active')
  return [home, group].filter((s, i, all): s is Space => !!s && all.indexOf(s) === i)
}

export const apps = appSource.state
export const notices = noticeSource.state
export const files = fileSource.state
export const loadApps = appSource.load
export const loadNotices = noticeSource.load
export const loadFiles = fileSource.load

function loadAll(): void {
  void loadApps()
  void loadNotices()
  void loadFiles()
}

const active = computed(() => view.value === 'workbench' && meId.value > 0)

watch(
  [active, connection],
  ([on, conn], [was]) => {
    // 正在连接时先等一等；连不上时也去取一次，让页面给出“没有取到”，不一直停在读取中；恢复以后再取一次
    if (!on || conn === 'connecting') return
    if (conn === 'online' || !was || apps.value.status !== 'ready') loadAll()
  },
  { immediate: true },
)

watch(meId, (id) => {
  if (id) return
  for (const s of [appSource, noticeSource, fileSource]) s.reset()
})

// 在本机读了公告或点了“我已阅读”，服务端不会推给自己
watch(unreadCount, (n) => {
  if (active.value && n !== notices.value.data.unread) void loadNotices()
})

export function onWorkbenchPush(frame: Frame): void {
  if (!active.value || frame.t !== 'event.push') return
  const { kind } = frame.d as { kind?: string }
  if (kind === EventNoticeNew || kind === EventNoticeRecalled || kind === EventNoticeState) void loadNotices()
}

im.onPush(onWorkbenchPush)
