// @vitest-environment node
/** 从列表移除、置顶、免打扰：会话列表和正打开着的会话一致，别的终端改了也一样。 */
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import 'vue' // 在下面垫 document 之前加载
import { ApiError, type StoredConversation } from '@im/core'

const h = vi.hoisted(() => {
  const on: Record<string, Array<(v: never) => void>> = {}
  /** 没有列出来的接口：on 开头的登记回调，其余一直不返回（像断了网）。 */
  const deep = (name: string, own: Record<string, unknown> = {}): unknown =>
    new Proxy(() => undefined, {
      get: (_, key) => (key in own ? own[key as string] : typeof key === 'string' && key !== 'then' ? deep(`${name}.${key}`) : undefined),
      apply: (_, __, args: never[]) => {
        if (/\.on[A-Z]/.test(name)) (on[name.slice(3)] ??= []).push(args[0] as never)
        return /\.(on[A-Z]|set|now|serverNow)/.test(name) ? () => undefined : new Promise(() => undefined)
      },
    })
  const convs = { settings: vi.fn(), get: vi.fn(), commonGroups: vi.fn(), createGroup: vi.fn(), addMembers: vi.fn() }
  const im = deep('im', { state: 'online', user: { id: 9, username: '', display_name: '林晓' }, deviceId: '90', retries: 0, roles: [], convs: deep('im.convs', convs), wsRequest: vi.fn() })
  return { im: im as Record<string, never>, convs, push: (d: unknown) => on.onPush!.forEach((cb) => cb({ t: 'event.push', d } as never)) }
})
vi.mock('../../client', () => ({ im: h.im, APP_VERSION: '0', MOCK_ENABLED: false }))
vi.mock('@im/ui', () => ({ avatarColorVar: () => '', avatarInitial: () => '' }))

const target = { addEventListener: () => undefined, removeEventListener: () => undefined }
vi.stubGlobal('document', { ...target, visibilityState: 'visible', hasFocus: () => true })
vi.stubGlobal('window', { ...target })
vi.stubGlobal('location', { hash: '', href: 'http://localhost/' })
vi.stubGlobal('history', { replaceState: () => undefined, pushState: () => undefined })

const session = await import('../session')
const { toasts } = await import('../notify')
const settle = () => new Promise((r) => setTimeout(r, 30))
const conv = (id: number, extra: Partial<StoredConversation> = {}): StoredConversation => ({ id, type: 'group', name: '机房', max_seq: 5, read_seq: 5, status: 'active', pinned: false, muted: false, ...extra })
const listed = () => session.convEntries.value.map((e) => e.conv.id).sort()
const open = () => session.activeConversation.value!
const mine = () => session.myGroups.value.map((g) => [g.id, g.name, g.dept_id])

beforeAll(async () => {
  vi.mocked(h.im.wsRequest as never as () => Promise<unknown>).mockImplementation((async (t: string) => (t === 'sync.convs' ? { items: [conv(7)] } : t === 'sync.msgs' ? { items: [], has_more: false } : {})) as never)
  session.start()
  await settle()
})
beforeEach(() => vi.clearAllMocks())
afterAll(async () => {
  session.stop()
  await settle()
  vi.unstubAllGlobals()
})

describe('打开着的会话', () => {
  it('别的终端改了免打扰、置顶：开关跟着变，点一次就能改回来；晚到的旧资料不盖回去', async () => {
    await session.openConversation(7)
    await settle()
    let give!: (c: StoredConversation) => void
    h.convs.get.mockReturnValueOnce(new Promise((r) => (give = r)))
    void session.refreshConversation(7)
    h.push({ kind: 'conv_settings', conv_id: 7, pinned: true, muted: true, hidden_seq: 0 })
    await settle()
    expect(open()).toMatchObject({ pinned: true, muted: true })
    give(conv(7, { name: '新机房' }))
    await settle()
    expect(open()).toMatchObject({ name: '新机房', pinned: true, muted: true })
    h.convs.settings.mockResolvedValue({ pinned: true, muted: false, hidden_seq: 0 })
    await session.setMuted(7, !open().muted)
    expect(h.convs.settings).toHaveBeenCalledWith(7, { muted: false })
    expect(open()).toMatchObject({ pinned: true, muted: false })
  })
})

describe('还没有消息的会话', () => {
  it('打开着时移除：马上从列表消失，聊天区不关，切走再回来也不出现', async () => {
    const empty = conv(8, { type: 'direct', name: undefined, max_seq: 0, read_seq: 0, peer_user: { id: 17, display_name: '张伟' } })
    await session.engine.putConversation(empty)
    h.convs.get.mockResolvedValue(empty)
    await session.openConversation(8)
    await settle()
    expect(listed()).toEqual([7, 8])
    h.convs.settings.mockResolvedValue({ pinned: false, muted: false, hidden_seq: 0 })
    await session.hideConversation(8)
    await settle()
    expect([listed(), open().id]).toEqual([[7], 8])
    session.view.value = 'contacts'
    await settle()
    session.view.value = 'messages'
    await settle()
    expect(listed()).toEqual([7])
  })
})

describe('我的群组', () => {
  it('超过群人数上限：说出后台设置的是多少；别的错误照服务端的说', async () => {
    h.convs.createGroup.mockRejectedValueOnce(new ApiError(409, 'group_full', '群成员超过上限', { max_members: 100 })).mockRejectedValueOnce(new ApiError(404, 'not_found', '有成员不存在'))
    h.convs.addMembers.mockRejectedValue(new ApiError(409, 'group_full', '群成员超过上限', { max_members: 100 }))
    const said = async (run: () => Promise<unknown>) => [!!(await run()), toasts.value.at(-1)?.text]
    expect([await said(() => session.createGroup('群', [1])), await said(() => session.createGroup('群', [1])), await said(() => session.addMembers(7, [1]))]).toEqual([[false, '单个群最多 100 人'], [false, '有成员不存在'], [false, '单个群最多 100 人']])
  })

  it('从列表移除的群还在，列表里的资料优先；没取到就用上次的；退出登录后清掉', async () => {
    h.convs.commonGroups.mockResolvedValue({ items: [{ id: 7, name: '旧名', member_count: 1 }, { id: 8, name: '安静的群', member_count: 3 }, { id: 30, name: '技术部', member_count: 6 }] })
    session.book.apply({ mode: 'full', version: 'v1', depts: [{ id: 3, name: '技术部', sort: 1, group_conv_id: 30 }], users: [], removed_dept_ids: [], removed_user_ids: [] })
    session.view.value = 'contacts'
    await settle()
    expect(h.convs.commonGroups).toHaveBeenCalledWith({ user_id: 9 })
    expect(mine()).toEqual([[7, '新机房', undefined], [8, '安静的群', undefined], [30, '技术部', 3]])
    h.convs.commonGroups.mockRejectedValue(new Error('忙'))
    h.convs.settings.mockResolvedValue({ pinned: false, muted: false, hidden_seq: 5 })
    await session.hideConversation(7)
    await settle()
    expect([listed(), mine().map(([id]) => id), h.convs.commonGroups.mock.calls.length]).toEqual([[], [7, 8, 30], 2])
    session.view.value = 'search'
    await settle()
    expect(h.convs.commonGroups).toHaveBeenCalledTimes(3)
    // 会话列表里写着已经退出的，不因为上次取到的名单又算进来
    await session.engine.putConversation(conv(8, { status: 'left' }))
    await settle()
    expect(mine().map(([id]) => id)).toEqual([7, 30])
    session.stop()
    expect(mine()).toEqual([])
  })
})
