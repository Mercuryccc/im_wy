// @vitest-environment node
/** 通讯录同步的时机：每次连上都按上次的版本取一次；没取到时已有的照样显示。发消息带的 @、退出时清草稿也在这里。 */
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import 'vue' // 在下面垫 document 之前加载
import type { OrgSyncResponse } from '@im/protocol'

const h = vi.hoisted(() => {
  const on: Record<string, Set<(v: never) => void>> = {}
  /** 没有列出来的接口：on 开头的登记回调，其余一直不返回。 */
  const deep = (name: string): unknown =>
    new Proxy(() => undefined, {
      get: (_, key) => (typeof key === 'string' && key !== 'then' ? deep(`${name}.${key}`) : undefined),
      apply: (_, __, args: never[]) => {
        if (/\.on[A-Z]/.test(name)) {
          const set = (on[name.slice(3)] ??= new Set())
          set.add(args[0] as never)
          return () => set.delete(args[0] as never)
        }
        return /\.(set|now|serverNow)/.test(name) ? undefined : new Promise(() => undefined)
      },
    })
  const org = { sync: vi.fn(), me: async () => undefined, idle: async () => undefined }
  const own: Record<string, unknown> = { state: 'anonymous', user: { id: 9, username: '', display_name: '林晓' }, deviceId: '90', retries: 0, roles: [], org }
  const im = new Proxy(own, { get: (t, key) => (key in t ? t[key as string] : deep(`im.${String(key)}`)) })
  const setState = (s: string) => {
    own.state = s
    for (const cb of [...(on.onStateChange ?? [])]) cb(s as never)
  }
  const push = (frame: object) => [...(on.onPush ?? [])].forEach((cb) => cb(frame as never))
  return { im, org, setState, push }
})
vi.mock('../../client', () => ({ im: h.im, APP_VERSION: '0', MOCK_ENABLED: false }))
vi.mock('@im/ui', () => ({ avatarColorVar: () => '', avatarInitial: () => '' }))
const target = { addEventListener: () => undefined, removeEventListener: () => undefined }
vi.stubGlobal('document', { ...target, visibilityState: 'visible', hasFocus: () => true })
vi.stubGlobal('window', { ...target })
vi.stubGlobal('location', { hash: '', href: 'http://localhost/' })
vi.stubGlobal('history', { replaceState: () => undefined, pushState: () => undefined })

const session = await import('../session')
const { useDraft } = await import('../../chat/drafts')

const settle = () => new Promise((r) => setTimeout(r, 20))
const full = (version: string, phone: string): OrgSyncResponse =>
  ({ mode: 'full', version, depts: [{ id: 1, name: '本单位', sort: 0 }], users: [{ id: 21, username: 'IT0021', display_name: '李娜', phone, depts: [{ dept_id: 1, primary: true, sort: 1 }] }], removed_dept_ids: [], removed_user_ids: [] }) as never
const since = () => h.org.sync.mock.calls.map(([v]) => v)
const again = async () => {
  h.setState('reconnecting')
  h.setState('online')
  await settle()
}

beforeEach(() => {
  h.org.sync.mockReset()
  session.start()
})
afterEach(async () => {
  h.setState('anonymous')
  await settle()
})

it('重连后带上次的版本再取一次，断线期间的变化马上看到', async () => {
  h.org.sync.mockResolvedValueOnce(full('v1', '139')).mockResolvedValueOnce(full('v2', ''))
  await again()
  expect(session.book.user(21)?.phone).toBe('139')
  await again()
  expect([since(), session.book.user(21)?.phone]).toEqual([[undefined, 'v1'], ''])
})

it('第一次没取到：写明没取到，重连后自动再取；已经有的，没取到也照样显示', async () => {
  h.org.sync.mockRejectedValueOnce(new Error('忙')).mockResolvedValueOnce(full('v1', '139')).mockRejectedValueOnce(new Error('忙'))
  await again()
  expect(session.orgFailed.value).toBe(true)
  await again()
  expect([session.orgFailed.value, session.book.user(21)?.phone]).toEqual([false, '139'])
  await again()
  expect([since(), session.orgFailed.value, session.book.user(21)?.phone]).toEqual([[undefined, undefined, 'v1'], false, '139'])
})

it('正在取的时候又连上一次：取完再取一次，不漏掉', async () => {
  let done = (_: OrgSyncResponse): void => undefined
  h.org.sync.mockReturnValueOnce(new Promise((r) => (done = r))).mockResolvedValue(full('v2', ''))
  await again()
  await again()
  expect(since()).toEqual([undefined])
  done(full('v1', '139'))
  await settle()
  expect([since(), session.book.user(21)?.phone]).toEqual([[undefined, 'v1'], ''])
})

it('连着的时候没取到：隔一会自己再取，一直不成就越隔越久；断线、退出以后不再取', async () => {
  vi.useFakeTimers()
  try {
    const step = (ms: number) => vi.advanceTimersByTimeAsync(ms)
    h.org.sync.mockResolvedValueOnce(full('v1', '139')).mockRejectedValueOnce(new Error('忙')).mockRejectedValueOnce(new Error('忙')).mockResolvedValueOnce(full('v2', ''))
    h.setState('online')
    await step(0)
    h.setState('reconnecting')
    h.setState('online')
    await step(4_900)
    expect(since()).toEqual([undefined, 'v1'])
    await step(2_700) // 5 秒，最多再加一半
    expect(since()).toHaveLength(3)
    await step(9_900 - 2_700)
    expect(since()).toHaveLength(3) // 第二次隔 10 秒
    await step(8_000)
    expect([since().length, session.book.user(21)?.phone, session.orgFailed.value]).toEqual([4, '', false])
    await step(600_000)
    expect(since()).toHaveLength(4)

    // 组织变更后的那次没取到，也一样
    h.org.sync.mockRejectedValueOnce(new Error('忙')).mockResolvedValue(full('v3', '138'))
    h.push({ t: 'event.push', d: { kind: 'org_changed' } })
    await step(18_000)
    expect([since().length, session.book.user(21)?.phone]).toEqual([6, '138'])

    // 正在取的时候断线，随后才失败
    let fail = (_: Error): void => undefined
    h.org.sync.mockReturnValueOnce(new Promise((_, reject) => (fail = reject)))
    h.setState('reconnecting')
    h.setState('online')
    const n = since().length
    h.setState('reconnecting')
    fail(new Error('断了'))
    await step(600_000)
    expect(since()).toHaveLength(n)

    h.org.sync.mockRejectedValue(new Error('忙'))
    for (const gone of ['reconnecting', 'anonymous']) {
      h.setState('reconnecting')
      h.setState('online')
      await step(0)
      const n = since().length
      h.setState(gone)
      await step(600_000)
      expect(since(), gone).toHaveLength(n)
    }
  } finally {
    vi.useRealTimers()
  }
})

it('只有群里带 @；重新编辑拿得到原来的 @ 和引用；退出登录后草稿没有了', async () => {
  h.org.sync.mockResolvedValue(full('v1', ''))
  await again()
  const send = vi.spyOn(session.engine, 'sendMessage').mockResolvedValue('m1')
  for (const [id, type] of [[7, 'direct'], [8, 'group']] as const) {
    await session.engine.putConversation({ id, type, status: 'active', max_seq: 0 } as never)
    void session.openConversation(id)
    await settle()
    await session.sendText('@所有人 开会', { mentions: [21], mentionAll: true, quote: { id: 'q' } as never })
  }
  const inGroup = { text: '@所有人 开会', mentions: [21], mention_all: true, quote: { msg_id: 'q' } }
  expect(send.mock.calls.map((c) => c[2])).toEqual([{ text: '@所有人 开会', quote: { msg_id: 'q' } }, inGroup])
  expect(session.originalContent('m1')).toEqual(inGroup)
  useDraft(7).save({ text: '写了一半', mentions: [], mentionAll: false, mentionAi: false })
  expect(useDraft(7).draft?.text).toBe('写了一半')
  h.setState('anonymous')
  expect(useDraft(7).draft).toBeUndefined()
})
