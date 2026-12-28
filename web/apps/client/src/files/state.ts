/**
 * 文件库页的数据：空间列表、共享给我、当前目录、选中的文件（docs/api/http/spaces.md）。
 * 位置只有一份，就是地址栏里的 filesPath；左栏、列表、详情都从这里读，自己不请求接口。
 * 收到 space_entries_changed、space_updated 或重新连上时，正在看的内容静默刷新。
 */
import { computed, ref, shallowRef, watch } from 'vue'
import { ApiError, primaryMembership, spaceErrorText, staleCursor } from '@im/core'
import {
  EventSpaceEntriesChanged,
  EventSpaceUpdated,
  type Frame,
  type Space,
  type SpaceEntriesChangedEvent,
  type SpaceEntry,
  type SpacePathItem,
  type SpaceRecentItem,
  type SpaceSharedItem,
} from '@im/protocol'
import { im } from '../client'
import { book, filesPath, meId, view } from '../im/session'
import { PAGE, takePages } from './pages'
import { spaces } from './space-names'
import { filesPathOf, parseFilesPath, type FilesRoute } from './route'

export type LoadStatus = 'loading' | 'ready' | 'failed'

export interface Listing {
  status: LoadStatus
  /** 取不到时给用户看的原因。 */
  error: string
  items: SpaceEntry[]
  path: SpacePathItem[]
  dirCount: number
  fileCount: number
  /** 我在这个目录的权限；取到之前为空字符串。 */
  perm: string
  cursor: string
  /** cursor 是按哪种排序取的，只能配这一种用。 */
  sort: SortKey
}

export type SortKey = 'updated_at' | 'name' | 'size'

const EMPTY: Listing = { status: 'loading', error: '', items: [], path: [], dirCount: 0, fileCount: 0, perm: '', cursor: '', sort: 'updated_at' }

export const route = computed<FilesRoute>(() => parseFilesPath(filesPath.value))
export { spaces }
export const spacesStatus = ref<LoadStatus>('loading')
export const shared = shallowRef<SpaceSharedItem[]>([])
export const sharedStatus = ref<LoadStatus>('loading')
export const recent = shallowRef<SpaceRecentItem[]>([])
export const recentStatus = ref<LoadStatus>('loading')
export const listing = shallowRef<Listing>(EMPTY)
export const loadingMore = ref(false)
export const sort = ref<SortKey>('updated_at')
/** 每次刷新或收到变化就加一：回收站、历史版本自己取数据，跟着它重新取。 */
export const revision = ref(0)

/** 右侧详情里的目录项；status 为 loading 时 entry 是列表里的那一行，path、link 还没有。 */
export const detail = shallowRef<{ status: LoadStatus; error: string; spaceId: number; entryId: number; entry?: SpaceEntry }>()

/** 正在看的空间；在“共享给我”的文件夹里时没有（空间信息只有成员能取）。 */
export const currentSpace = computed(() => {
  const r = route.value
  return 'spaceId' in r ? spaces.value.find((s) => s.id === r.spaceId) : undefined
})
/** 正在看的共享文件夹。 */
export const currentShare = computed(() => {
  const r = route.value
  if (r.at !== 'dir' || currentSpace.value) return undefined
  const root = listing.value.path[0]?.id ?? r.dirId
  return shared.value.find((x) => x.space_id === r.spaceId && x.entry.id === root)
})

export function go(to: FilesRoute): void {
  filesPath.value = filesPathOf(to)
  view.value = 'files'
}

export function openDir(spaceId: number, dirId = 0): void {
  go({ at: 'dir', spaceId, dirId })
}

// ---- 取数据 ----

/** 每次换位置递增；回来得晚的结果对不上就丢掉。 */
let token = 0
let detailToken = 0

/** 取到了返回 true；没取到时原来的不动。 */
export async function loadSpaces(): Promise<boolean> {
  if (!spaces.value.length) spacesStatus.value = 'loading'
  try {
    spaces.value = (await im.spaces.list()).items
    spacesStatus.value = 'ready'
    return true
  } catch {
    if (!spaces.value.length) spacesStatus.value = 'failed'
    return false
  }
}

export async function loadShared(): Promise<void> {
  if (!shared.value.length) sharedStatus.value = 'loading'
  try {
    shared.value = (await im.spaces.sharedWithMe()).items
    sharedStatus.value = 'ready'
  } catch {
    if (!shared.value.length) sharedStatus.value = 'failed'
  }
}

async function loadRecent(): Promise<void> {
  const mine = token
  if (!recent.value.length) recentStatus.value = 'loading'
  try {
    const res = await im.spaces.recent(PAGE)
    if (mine !== token) return
    recent.value = res.items
    recentStatus.value = 'ready'
  } catch {
    if (mine === token && !recent.value.length) recentStatus.value = 'failed'
  }
}

/** 取当前目录；quiet 为静默刷新：保留已经显示的内容，已经翻过页的按翻到的条数重新取，extra 是再多取几条。 */
async function loadDir(spaceId: number, dirId: number, quiet = false, extra = 0): Promise<void> {
  const mine = token
  if (!quiet) listing.value = EMPTY
  const by = sort.value
  const want = () => (quiet ? listing.value.items.length + extra : PAGE)
  try {
    const res = await takePages(
      want,
      (limit, cursor) => im.spaces.entries(spaceId, { parent_id: dirId, sort: by, limit, cursor }),
      (e) => e.id,
      () => mine === token,
    )
    if (!res) return
    listing.value = {
      status: 'ready',
      error: '',
      items: res.items,
      path: res.path,
      dirCount: res.dir_count,
      fileCount: res.file_count,
      perm: res.my_perm,
      cursor: res.next_cursor ?? '',
      sort: by,
    }
  } catch (e) {
    if (mine !== token) return
    // 静默刷新遇到网络问题时保留原来的内容；还没有内容、目录没了、没有权限了要说清楚
    if (quiet && listing.value.status === 'ready' && !(e instanceof ApiError && e.code === 'not_found')) return
    listing.value = { ...EMPTY, status: 'failed', error: spaceErrorText(e, '文件列表没有取到') }
  }
}

export async function loadMore(): Promise<void> {
  const r = route.value
  if (r.at !== 'dir' || !listing.value.cursor || loadingMore.value) return
  const mine = token
  loadingMore.value = true
  const again = () => loadDir(r.spaceId, r.dirId, true, PAGE)
  try {
    // 途中列表被刷新换掉了：取到的这一页接不上，用新列表的 cursor 再取一次，不能当作没点过
    for (let cur = listing.value; mine === token && cur.cursor; cur = listing.value) {
      // 换了排序、新的第一页还没有取到：cursor 是旧排序的，配新排序会漏掉文件
      if (cur.sort !== sort.value) return await again()
      try {
        const res = await im.spaces.entries(r.spaceId, { parent_id: r.dirId, sort: cur.sort, limit: PAGE, cursor: cur.cursor })
        if (mine !== token) return
        if (listing.value !== cur) continue
        const seen = new Set(cur.items.map((e) => e.id))
        listing.value = { ...cur, items: [...cur.items, ...res.items.filter((e) => !seen.has(e.id))], cursor: res.next_cursor ?? '' }
        return
      } catch (e) {
        // cursor 不能用了：再点多少次都一样，从第一页重新取，连同要看的下一页；其他错误保留“加载更多”，可以再点
        if (!staleCursor(e) || mine !== token) return
        if (listing.value === cur) return await again()
      }
    }
  } finally {
    loadingMore.value = false
  }
}

/** 选中一个文件：先用列表里的那一行显示，再取详情（路径、权限、链接）。 */
export async function select(spaceId: number, entryId: number, row?: SpaceEntry): Promise<void> {
  const mine = ++detailToken
  const same = detail.value?.entryId === entryId ? detail.value.entry : undefined
  detail.value = { status: same ? 'ready' : 'loading', error: '', spaceId, entryId, entry: same ?? row }
  try {
    const entry = await im.spaces.entry(spaceId, entryId)
    if (mine === detailToken) detail.value = { status: 'ready', error: '', spaceId, entryId, entry }
  } catch (e) {
    if (mine !== detailToken) return
    if (same && !(e instanceof ApiError && e.code === 'not_found')) return
    detail.value = { status: 'failed', error: spaceErrorText(e, '文件详情没有取到'), spaceId, entryId }
  }
}

export function clearSelection(): void {
  detailToken++
  detail.value = undefined
}

/** 从链接打开：文件夹直接进去；文件打开它所在的目录并选中。没有权限或已删除时停在提示页。 */
async function openEntry(spaceId: number, entryId: number): Promise<void> {
  const mine = token
  listing.value = EMPTY
  try {
    const entry = await im.spaces.entry(spaceId, entryId)
    if (mine !== token) return
    if (entry.kind === 'dir') return openDir(spaceId, entryId)
    openDir(spaceId, entry.parent_id)
    void select(spaceId, entryId, entry)
  } catch (e) {
    if (mine === token) listing.value = { ...EMPTY, status: 'failed', error: spaceErrorText(e, '链接没有打开') }
  }
}

/** 进来先看哪个空间：本人主部门的空间，没有就是第一个部门空间，再没有就是我的文件。 */
export function homeSpace(list: Space[], deptId: number | undefined): Space | undefined {
  const depts = list.filter((s) => s.kind === 'dept')
  return depts.find((s) => s.dept?.id === deptId) ?? depts[0] ?? list[0]
}

function load(quiet = false): void {
  const r = route.value
  switch (r.at) {
    case 'home': {
      const mine = book.me
      const home = homeSpace(spaces.value, mine && primaryMembership(mine)?.dept_id)
      if (home) filesPath.value = String(home.id)
      break
    }
    case 'recent':
      void loadRecent()
      break
    case 'dir':
      void loadDir(r.spaceId, r.dirId, quiet)
      break
    case 'entry':
      if (!quiet) void openEntry(r.spaceId, r.entryId)
      break
    default:
      break
  }
}

/** 重新取左栏和正在看的内容；取不到时页面上的“重试”也用它。 */
export function refresh(quiet = true): void {
  revision.value++
  void loadSpaces()
  void loadShared()
  load(quiet)
  const d = detail.value
  if (d) void select(d.spaceId, d.entryId)
}

const active = computed(() => view.value === 'files' && meId.value !== 0)
/** 左栏取过没有；离开文件库期间错过的变化在回来时补上。 */
let stale = true
/** 页面上正显示的位置。 */
let shownPath: string | undefined

watch(
  [active, filesPath],
  ([on, path]) => {
    if (!on) {
      stale = true
      return
    }
    const moved = path !== shownPath
    if (moved) {
      shownPath = path
      token++
      clearSelection()
    }
    if (stale) {
      stale = false
      refresh(!moved)
    } else if (moved) load()
  },
  { immediate: true, flush: 'sync' },
)

// 首页要等空间列表取到才知道去哪里
watch(spaces, () => active.value && route.value.at === 'home' && load())
watch(sort, () => {
  token++
  if (active.value && route.value.at === 'dir') load(true)
})
watch(meId, (id) => {
  if (id) return
  token++
  clearSelection()
  spaces.value = []
  shared.value = []
  recent.value = []
  listing.value = EMPTY
  filesPath.value = ''
  shownPath = undefined
  stale = true
})

// ---- 推送 ----

export function onFilesPush(frame: Frame): void {
  if (frame.t !== 'event.push') return
  const evt = frame.d as { kind?: string }
  if (evt.kind !== EventSpaceUpdated && evt.kind !== EventSpaceEntriesChanged) return
  if (!active.value) return
  if (evt.kind === EventSpaceUpdated) return refresh()
  const { space_id: spaceId, dir_ids: dirIds } = evt as SpaceEntriesChangedEvent
  revision.value++
  const r = route.value
  // 已用容量随文件变化，但只有空间设置变了才推 space_updated，所以这里也重新取空间列表
  if (spaces.value.some((s) => s.id === spaceId)) void loadSpaces()
  if (r.at === 'recent' || (r.at === 'dir' && r.spaceId === spaceId && dirIds.includes(r.dirId))) load(true)
  if (detail.value?.spaceId === spaceId) void select(spaceId, detail.value.entryId)
}

im.onPush(onFilesPush)
im.onStateChange((s) => {
  if (s !== 'online') return
  if (active.value) refresh()
  else stale = true
})
