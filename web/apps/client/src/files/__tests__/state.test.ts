import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'
import type { Space, SpaceEntriesResponse, SpaceEntry } from '@im/protocol'
import { filesPathOf, parseFilesPath, type FilesRoute } from '../route'

// 连接层和会话换成桩：这里只看文件库自己的取数、丢弃过期结果和推送刷新
vi.mock('../../client', () => ({
  im: {
    onPush: vi.fn(),
    onStateChange: vi.fn(),
    spaces: { list: vi.fn(), sharedWithMe: vi.fn(), recent: vi.fn(), entries: vi.fn(), entry: vi.fn() },
  },
}))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { book: { me: undefined }, filesPath: ref(''), meId: ref(9), view: ref('messages') }
})

const { im } = await import('../../client')
const session = await import('../../im/session')
const state = await import('../state')
const api = vi.mocked(im.spaces)
const meId = session.meId as unknown as { value: number }

const user = { id: 9, display_name: '王强' }
const at = '2026-12-21T02:00:00.000Z'

function space(id: number, kind: string, deptId?: number): Space {
  return {
    id,
    kind,
    name: `空间 ${id}`,
    state: 'active',
    member_count: 3,
    my_perm: 'readwrite',
    quota_bytes: 100,
    used_bytes: 1,
    created_at: at,
    dept: deptId ? { id: deptId, name: '部门' } : undefined,
  }
}
function entry(id: number, partial: Partial<SpaceEntry> = {}): SpaceEntry {
  return { id, space_id: 3, parent_id: 0, kind: 'file', name: `文件 ${id}`, updated_by: user, updated_at: at, ...partial }
}
function dir(items: SpaceEntry[], partial: Partial<SpaceEntriesResponse> = {}): SpaceEntriesResponse {
  return { items, path: [], dir_count: 0, file_count: items.length, my_perm: 'readwrite', ...partial }
}
const settle = () => new Promise((r) => setTimeout(r, 0))
const event = (d: unknown) => state.onFilesPush({ v: 1, t: 'event.push', d } as never)

beforeEach(() => {
  api.list.mockResolvedValue({ items: [space(40, 'personal'), space(3, 'dept', 3)] })
  api.sharedWithMe.mockResolvedValue({ items: [] })
  api.recent.mockResolvedValue({ items: [] })
  api.entries.mockResolvedValue(dir([entry(901)]))
  api.entry.mockResolvedValue(entry(901))
})

afterEach(async () => {
  session.view.value = 'messages'
  meId.value = 0
  await settle()
  meId.value = 9
  vi.clearAllMocks()
})

describe('地址', () => {
  it('往返一致，认不出的按首页', () => {
    const routes: FilesRoute[] = [
      { at: 'home' },
      { at: 'recent' },
      { at: 'shared' },
      { at: 'dir', spaceId: 3, dirId: 0 },
      { at: 'dir', spaceId: 3, dirId: 880 },
      { at: 'trash', spaceId: 3 },
      { at: 'entry', spaceId: 3, entryId: 901 },
    ]
    for (const r of routes) expect(parseFilesPath(filesPathOf(r))).toEqual(r)
    for (const path of ['abc', '0', '-1', '1e3/2']) expect(parseFilesPath(path)).toEqual({ at: 'home' })
  })
})

describe('进入文件库', () => {
  it('不在文件库页时不请求；进来后打开第一个部门空间', async () => {
    expect(api.list).not.toHaveBeenCalled()
    session.view.value = 'files'
    await settle()
    expect(session.filesPath.value).toBe('3')
    expect(api.entries).toHaveBeenLastCalledWith(3, { parent_id: 0, sort: 'updated_at', limit: 50 })
    expect(state.listing.value).toMatchObject({ status: 'ready', perm: 'readwrite' })
    expect(state.currentSpace.value?.id).toBe(3)
  })

  it('首页优先本人主部门的空间，没有部门空间时是我的文件', () => {
    const list = [space(40, 'personal'), space(1, 'dept', 1), space(3, 'dept', 3)]
    expect(state.homeSpace(list, 3)?.id).toBe(3)
    expect(state.homeSpace(list, 99)?.id).toBe(1)
    expect(state.homeSpace([list[0]!], 3)?.id).toBe(40)
  })

  it('链接指向文件时打开所在目录并选中，指向文件夹时进去', async () => {
    api.entry.mockResolvedValue(entry(901, { parent_id: 880 }))
    state.go({ at: 'entry', spaceId: 3, entryId: 901 })
    await settle()
    expect(session.filesPath.value).toBe('3/880')
    expect(state.detail.value).toMatchObject({ entryId: 901, status: 'ready' })
    api.entry.mockResolvedValue(entry(880, { kind: 'dir' }))
    state.go({ at: 'entry', spaceId: 3, entryId: 880 })
    await settle()
    expect(session.filesPath.value).toBe('3/880')
  })

  it('没有权限的链接停在提示上，不跳到别处', async () => {
    api.entry.mockRejectedValue(new ApiError(404, 'not_found', '不存在'))
    state.go({ at: 'entry', spaceId: 7, entryId: 1 })
    await settle()
    expect(state.listing.value).toMatchObject({ status: 'failed', error: '无权访问，或文件已删除' })
    expect(session.filesPath.value).toBe('7/entry/1')
  })
})

describe('目录内容', () => {
  it('换了目录后，前一个目录回来得晚的结果被丢掉', async () => {
    let finish: (v: SpaceEntriesResponse) => void = () => {}
    api.entries.mockImplementationOnce(() => new Promise((r) => (finish = r)))
    state.openDir(3, 880)
    api.entries.mockResolvedValue(dir([entry(2)]))
    state.openDir(3, 881)
    await settle()
    finish(dir([entry(1)]))
    await settle()
    expect(state.listing.value.items.map((e) => e.id)).toEqual([2])
  })

  it('加载更多接在后面，重复的不再列', async () => {
    api.entries.mockResolvedValueOnce(dir([entry(1), entry(2)], { next_cursor: 'c1' }))
    state.openDir(3)
    await settle()
    api.entries.mockResolvedValueOnce(dir([entry(2), entry(5)]))
    await state.loadMore()
    expect(state.listing.value.items.map((e) => e.id)).toEqual([1, 2, 5])
    expect(state.listing.value.cursor).toBe('')
  })

  it('加载更多时 cursor 已经不能用：从第一页重新取，连同下一页；其他错误留着可以再点', async () => {
    const page = Array.from({ length: 50 }, (_, i) => entry(i + 1))
    api.entries.mockResolvedValueOnce(dir(page, { next_cursor: 'old' }))
    state.openDir(3)
    await settle()
    api.entries.mockRejectedValueOnce(new ApiError(400, 'invalid_request', '参数不正确', { fields: { limit: 'invalid' } }))
    await state.loadMore()
    expect([state.listing.value.items.length, state.listing.value.cursor]).toEqual([50, 'old'])
    api.entries.mockClear()
    api.entries.mockRejectedValueOnce(new ApiError(400, 'invalid_request', '参数不正确', { fields: { cursor: 'invalid' } }))
    api.entries.mockResolvedValueOnce(dir([...page, entry(51)], { next_cursor: 'new' }))
    await state.loadMore()
    expect(api.entries.mock.calls.map((c) => c[1])).toEqual([
      { parent_id: 0, sort: 'updated_at', limit: 50, cursor: 'old' },
      { parent_id: 0, sort: 'updated_at', limit: 100 },
    ])
    expect([state.listing.value.items.length, state.listing.value.cursor, state.loadingMore.value]).toEqual([51, 'new', false])
  })

  it('换了排序但没取到：再点“加载更多”不用旧排序的 cursor，从第一页按新排序取', async () => {
    api.entries.mockResolvedValueOnce(dir([entry(1), entry(2)], { next_cursor: 'by-time' }))
    state.openDir(3)
    await settle()
    api.entries.mockRejectedValueOnce(new TypeError('fetch'))
    state.sort.value = 'name'
    await settle()
    api.entries.mockClear()
    api.entries.mockResolvedValueOnce(dir([entry(2), entry(1), entry(5)], { next_cursor: 'by-name' }))
    await state.loadMore()
    await state.loadMore()
    expect(api.entries.mock.calls.map((c) => c[1])).toEqual([
      { parent_id: 0, sort: 'name', limit: 52 },
      { parent_id: 0, sort: 'name', limit: 50, cursor: 'by-name' },
    ])
    expect(state.listing.value.items.map((e) => e.id)).toEqual([2, 1, 5, 901])
    state.sort.value = 'updated_at'
    await settle()
  })

  it('翻到 200 条以后静默刷新：接着取，条数不缩回；中途失败保留原内容', async () => {
    const all = Array.from({ length: 400 }, (_, i) => entry(i + 1))
    const serve = async (_: number, q: { limit?: number; cursor?: string }) => {
      const from = Number(q.cursor ?? 0)
      const to = from + q.limit!
      return dir(all.slice(from, to), { next_cursor: to < all.length ? String(to) : undefined })
    }
    api.entries.mockImplementation(serve as never)
    state.openDir(3)
    await settle()
    for (let i = 0; i < 4; i++) await state.loadMore()
    const now = () => [state.listing.value.items.length, state.listing.value.cursor]
    expect(now()).toEqual([250, '250'])
    api.entries.mockClear()
    event({ kind: 'space_entries_changed', space_id: 3, dir_ids: [0] })
    await settle()
    expect([now(), api.entries.mock.calls.map((c) => c[1]?.limit)]).toEqual([[250, '250'], [200, 50]])
    api.entries.mockImplementationOnce(serve as never).mockRejectedValueOnce(new TypeError('fetch'))
    state.refresh()
    await settle()
    expect(now()).toEqual([250, '250'])
  })

  it('刷新和“加载更多”同时在取：谁先回来都多一页，不缩回，也不白点', async () => {
    const all = Array.from({ length: 400 }, (_, i) => entry(i + 1))
    const waiting: Array<() => void> = []
    let hold = false
    api.entries.mockImplementation((async (_: number, q: { limit?: number; cursor?: string }) => {
      if (hold) await new Promise<void>((r) => waiting.push(r))
      const from = Number(q.cursor ?? 0)
      const to = from + q.limit!
      return dir(all.slice(from, to), { next_cursor: to < all.length ? String(to) : undefined })
    }) as never)
    const now = () => [state.listing.value.items.length, state.listing.value.cursor]
    for (const [first, more] of [['刷新', false], ['加载更多', false], ['刷新', true]] as const) {
      state.openDir(3, first === '刷新' ? 880 : 881) // 换个目录，从 50 条开始
      if (more) state.openDir(3, 882)
      await settle()
      expect(now()).toEqual([50, '50'])
      hold = true
      const acts = [() => state.refresh(), () => void state.loadMore()]
      if (more) acts.reverse() // 先点的加载更多，途中来了推送
      for (const act of acts) act()
      await settle()
      const [refresh, load] = more ? [waiting[1]!, waiting[0]!] : [waiting[0]!, waiting[1]!]
      waiting.length = 0
      hold = false
      for (const go of first === '刷新' ? [refresh, load] : [load, refresh]) {
        go()
        await settle()
      }
      expect([first, more, ...now()]).toEqual([first, more, 100, '100'])
      expect(state.loadingMore.value).toBe(false)
    }
  })

  it('第一页还没取到就换排序，又没取到：说明原因，不一直显示正在读取', async () => {
    api.entries.mockReturnValueOnce(new Promise(() => {}))
    state.openDir(3, 885)
    await settle()
    expect(state.listing.value.status).toBe('loading')
    api.entries.mockRejectedValueOnce(new ApiError(503, 'unavailable', '服务暂时不可用'))
    state.sort.value = 'name'
    await settle()
    expect([state.listing.value.status, state.listing.value.error !== '']).toEqual(['failed', true])
    state.sort.value = 'updated_at'
    await settle()
  })

  it('静默刷新遇到网络问题保留原内容，目录没了才换成提示', async () => {
    state.openDir(3)
    await settle()
    api.entries.mockRejectedValue(new TypeError('fetch'))
    state.refresh()
    await settle()
    expect(state.listing.value.status).toBe('ready')
    api.entries.mockRejectedValue(new ApiError(404, 'not_found', '不存在'))
    state.refresh()
    await settle()
    expect(state.listing.value.status).toBe('failed')
  })
})

describe('推送', () => {
  it('只在正在看的目录有变化时重新取', async () => {
    state.openDir(3, 880)
    await settle()
    api.entries.mockClear()
    event({ kind: 'space_entries_changed', space_id: 3, dir_ids: [0] })
    event({ kind: 'space_entries_changed', space_id: 12, dir_ids: [880] })
    expect(api.entries).not.toHaveBeenCalled()
    event({ kind: 'space_entries_changed', space_id: 3, dir_ids: [0, 880] })
    expect(api.entries).toHaveBeenCalledTimes(1)
  })

  it('不在文件库页时不请求，回来时补一次', async () => {
    state.openDir(3)
    await settle()
    session.view.value = 'messages'
    api.entries.mockClear()
    api.list.mockClear()
    event({ kind: 'space_updated', space_id: 3 })
    expect(api.list).not.toHaveBeenCalled()
    session.view.value = 'files'
    expect(api.list).toHaveBeenCalledTimes(1)
    expect(api.entries).toHaveBeenCalledTimes(1)
  })
})
