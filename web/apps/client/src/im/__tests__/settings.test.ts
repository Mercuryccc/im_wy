// @vitest-environment node
/** 从列表移除、置顶、免打扰：会话列表和正打开着的会话一致，别的终端改了也一样。 */
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import 'vue' // 在下面垫 document 之前加载
import type { StoredConversation } from '@im/core'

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
  const convs = { settings: vi.fn(), get: vi.fn() }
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
const settle = () => new Promise((r) => setTimeout(r, 30))
const conv = (id: number, extra: Partial<StoredConversation> = {}): StoredConversation => ({ id, type: 'group', name: '机房', max_seq: 5, read_seq: 5, status: 'active', pinned: false, muted: false, ...extra })
const listed = () => session.convEntries.value.map((e) => e.conv.id).sort()
const open = () => session.activeConversation.value!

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
