// @vitest-environment node
// jsdom 的 Blob 读不出内容，算不了要直连发送的文件的校验值
/** 降级直连在界面上的接线：提醒、重连次数、不能直连的原因、成员名单、发文件后的传输列表。 */
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import 'vue' // 在下面垫 document 之前加载
import type { StoredMessage } from '@im/core'

const h = vi.hoisted(() => {
  const on: Record<string, Array<(v: never) => void>> = {}
  const calls: string[] = []
  /** 没有列出来的接口：on 开头的登记回调，其余一直不返回（像断了网）。 */
  const deep = (name: string): unknown =>
    new Proxy(() => undefined, {
      get: (_, key) => (typeof key === 'string' && key !== 'then' ? deep(`${name}.${key}`) : undefined),
      apply: (_, __, args: never[]) => {
        if (/\.on[A-Z]/.test(name)) {
          const list = (on[name.slice(3)] ??= [])
          list.push(args[0] as never)
          return () => list.splice(list.indexOf(args[0] as never), 1)
        }
        if (/\.(set|now|serverNow)/.test(name)) return undefined
        calls.push(name.slice(3))
        return new Promise(() => undefined)
      },
    })
  const own: Record<string, unknown> = { state: 'online', user: { id: 9, username: '', display_name: '林晓' }, deviceId: '90', retries: 0, roles: [] }
  const im = new Proxy(own, { get: (t, key) => (key in t ? t[key as string] : deep(`im.${String(key)}`)) })
  const emit = (name: string, v: unknown) => [...(on[name] ?? [])].forEach((cb) => cb(v as never))
  const setState = (s: string) => {
    own.state = s
    emit('onStateChange', s)
  }
  return { im, own, calls, emit, setState, windowEvents: {} as Record<string, () => void>, shown: [] as string[], notices: [] as Array<{ title: string; body: string; group: boolean; reply: boolean }> }
})
vi.mock('../../client', () => ({ im: h.im, APP_VERSION: '0', MOCK_ENABLED: false }))
vi.mock('@im/ui', () => ({ avatarColorVar: () => '', avatarInitial: () => '' }))

const target = { addEventListener: () => undefined, removeEventListener: () => undefined }
const page = { visibilityState: 'hidden', change: () => undefined as void }
vi.stubGlobal('document', {
  ...target,
  addEventListener: (t: string, cb: () => void) => void (t === 'visibilitychange' && (page.change = cb)),
  get visibilityState() {
    return page.visibilityState
  },
  hasFocus: () => false,
})
vi.stubGlobal('window', { ...target, addEventListener: (t: string, cb: () => void) => void (h.windowEvents[t] = cb) })
vi.stubGlobal('location', { hash: '', href: 'http://localhost/' })
vi.stubGlobal('history', { replaceState: () => undefined, pushState: () => undefined })

const session = await import('../session')
const direct = await import('../direct')
const { dismissToast, toasts } = await import('../notify')
const { systemNotify } = await import('../system-notify')
const { prefs } = await import('../prefs')
const { directSender, sendFiles, transferPanelOpen, uploads } = await import('../transfers')

const clearToasts = () => [...toasts.value].forEach((t) => dismissToast(t.id))
const settle = () => new Promise((r) => setTimeout(r, 30))

const message = (id: string, extra: Partial<StoredMessage> = {}): StoredMessage =>
  ({ id, conv_id: 7, seq: 3, hlc: '118000000000000000', sender_id: 17, sender_kind: 'user', kind: 'text', content: { text: '在吗' }, origin: 'p2p', created_at: '2026-12-24T01:00:00Z', ...extra }) as StoredMessage

beforeAll(async () => {
  systemNotify.current = { available: () => true, show: (n: (typeof h.notices)[number] & { key: string }) => !!h.shown.push(n.key) && !!h.notices.push(n) } as never
  await session.engine.store.putConversation({ id: 7, type: 'direct', max_seq: 2, peer_user: { id: 17, display_name: '张伟' } } as never)
  await session.engine.store.putConversation({ id: 8, type: 'group', name: '机房', max_seq: 2, status: 'active' } as never)
  session.start()
  await settle()
})
beforeEach(() => {
  h.shown.length = 0
  h.notices.length = 0
  h.calls.length = 0
})
afterAll(async () => {
  session.stop()
  await settle() // 清地址栏的那一步是异步的
  vi.unstubAllGlobals()
})

describe('降级直连的界面接线', () => {
  it('直连时提醒过的消息，补传后服务端再推来不重复提醒；没直连收到过的照常提醒', async () => {
    await session.engine.store.putMessage(message('m-direct', { seq: undefined, p2p: { state: 'pending', raw: 'x', received_at: '2026-12-24T01:00:01Z' } }))
    h.emit('onPush', { t: 'msg.push', d: message('m-direct') })
    h.emit('onPush', { t: 'msg.push', d: message('m-other', { seq: 4, hlc: '118000000000000001' }) })
    await settle()
    expect(h.shown).toEqual(['m-other'])
    // 编号被别人占用，发送者换了一个再补传：还是同一条，也不提醒
    await session.engine.insertDirect(message('m-old', { seq: undefined, hlc: '118000000000000009', p2p: { state: 'pending', raw: 'x', received_at: '2026-12-24T01:00:02Z' } }))
    h.shown.length = 0
    h.emit('onPush', { t: 'msg.push', d: message('m-new', { seq: 5, hlc: '118000000000000009' }) })
    h.emit('onPush', { t: 'msg.push', d: message('m-more', { seq: 6, hlc: '118000000000000010' }) })
    await settle()
    expect(h.shown).toEqual(['m-more'])
  })

  it('大群的成员角色：建一次表，不是每条消息都把成员读一遍；换了成员跟着变', async () => {
    let reads = 0
    const people = Array.from({ length: 500 }, (_, i) => {
      const m = { role: i === 499 ? 'owner' : 'member' }
      return Object.defineProperty(m, 'user', { enumerable: true, get: () => (reads++, { id: 1000 + i, display_name: '某人' }) })
    })
    const conv = { id: 13, type: 'group', name: '大群', status: 'active', max_seq: 0, joined_seq: 0, read_seq: 0, unread: 0 }
    h.own.wsRequest = async (t: string) => (t === 'sync.msgs' ? { items: [], has_more: false } : {})
    h.own.convs = { get: async () => conv, history: async () => ({ items: [], has_more: false }), members: async () => ({ items: people }), reads: async () => ({ items: [] }) }
    await session.engine.putConversation(conv as never)
    await session.openConversation(13)
    await vi.waitFor(() => expect(session.activeMembers.value.length).toBe(500))
    await settle()
    reads = 0
    const { roleOf } = session.names.value
    for (let i = 0; i < 200; i++) expect(roleOf(1499)).toBe('owner')
    expect([roleOf(1000), roleOf(5)]).toEqual(['member', undefined])
    expect(reads).toBeLessThanOrEqual(1000)
    await session.openConversation(7)
    expect(session.names.value.roleOf(1499)).toBeUndefined()
  })

  it('重连次数跟着每次重试走，浏览器端也一样', () => {
    h.setState('reconnecting')
    h.setState('degraded')
    h.emit('onRetry', 8)
    expect(direct.retries.value).toBe(8)
    h.emit('onRetry', 9)
    expect(direct.retries.value).toBe(9)
  })

  it('降级时命中消息前后的聊天从本机取：只取挨着的几条', async () => {
    const conv = { id: 13, type: 'group', name: '搜索', max_seq: 9, status: 'active' }
    await session.engine.store.putConversation(conv as never)
    for (const seq of [2, 3, 5, 6, 8]) await session.engine.store.putMessage(message(`s${seq}`, { conv_id: 13, seq, hlc: `1180000000000000${seq}0` }))
    await session.engine.store.putMessage(message('s-direct', { conv_id: 13, seq: undefined, p2p: { state: 'pending', raw: 'x', received_at: '2026-12-24T01:00:01Z' } }))
    h.setState('degraded')
    expect((await session.loadMessageContext(13, 5)).map((m) => m.seq)).toEqual([3, 5, 6])
    h.setState('online')
    const convs = h.own.convs
    h.own.convs = { history: async () => ({ items: [message('server')] }) }
    expect((await session.loadMessageContext(13, 5)).map((m) => m.id)).toEqual(['server'])
    h.own.convs = convs
  })

  it('降级时打开群聊：不请求成员和已读，不用等超时', async () => {
    h.setState('degraded')
    await session.openConversation(8)
    await settle()
    expect(h.calls.filter((c) => c === 'convs.members' || c === 'convs.reads')).toEqual([])
    h.setState('online')
  })

  it('直连收到 @ 本人的消息：会话列表有标记，看过就没有', () => {
    const conv = { id: 8, type: 'group', max_seq: 2, read_seq: 2 } as never as StoredMessage
    const shown = (extra: object) => session.convDisplay({ kind: 'conv', conv: { ...conv, ...extra } } as never).mention
    expect([shown({}), shown({ mention_local: true }), shown({ mention_seq: 3 }), shown({ mention_seq: 2 })]).toEqual([false, true, true, false])
  })

  it('会话列表：最后一条没发出去的标出来，发送中和发出的不标', () => {
    const shown = (last_msg?: object) => session.convDisplay({ kind: 'conv', conv: { id: 8, type: 'group', max_seq: 2, last_msg } } as never).failed
    const mine = { id: 'm', hlc: '1', kind: 'text', content: { text: '在吗' }, sender_kind: 'user', sender_id: 9 }
    expect([shown(), shown(mine), shown({ ...mine, local: { status: 'sending' } }), shown({ ...mine, local: { status: 'failed' } })]).toEqual([false, false, false, true])
  })

  it('会话列表的未读：服务端的数加上直连收到、还没有序号的', async () => {
    const unread = () => session.convEntries.value.find((e) => e.conv.id === 8)?.unread
    await session.engine.putConversation({ id: 8, type: 'group', name: '机房', max_seq: 2, status: 'active', unread: 1, unread_local: 2 })
    await vi.waitFor(() => expect(unread()).toBe(3))
    await session.engine.putConversation({ id: 8, type: 'group', name: '机房', max_seq: 2, status: 'active', unread: 0, unread_local: 0 })
    await vi.waitFor(() => expect(unread()).toBe(0))
  })

  it('已直连发出的文件不展开传输列表；排进上传队列的才展开', async () => {
    const file = new File(['x'], '方案.docx')
    vi.spyOn(uploads, 'check').mockResolvedValue(undefined)
    const { active, send } = directSender
    Object.assign(directSender, { active: () => true, send: async () => true })
    expect(await sendFiles(7, [file])).toBe(1)
    expect([transferPanelOpen.value, uploads.list().length]).toEqual([false, 0])
    directSender.send = async () => false
    expect(await sendFiles(7, [file])).toBe(1)
    expect([transferPanelOpen.value, uploads.list().length]).toEqual([true, 1])
    Object.assign(directSender, { active, send })
  })

  it('端口被占用、没有局域网地址的桌面端：不算能直连，写明原因', async () => {
    direct.stopDirect()
    const link = new Proxy({ bind: async () => undefined } as Record<string, unknown>, {
      get: (t, k) => (k in t ? t[k as string] : async () => undefined),
    })
    await direct.installDirect({ link } as never)
    direct.startDirect(session.engine, () => true)
    await settle()
    h.setState('reconnecting')
    h.setState('degraded')
    await settle()
    expect(direct.directOn.value).toBe(false)
    expect(direct.directProblem.value).toBe('这台电脑没有局域网地址，或直连端口被别的程序占用')
    link.bind = async () => ({ lan_addrs: ['10.1.2.3'], p2p_port: 47100 })
    h.emit('onRetry', 1)
    await settle() // 重连前先取到新地址，认证时报给服务器
    // 断线后端口才空出来：监听成功了，但服务器还不知道本机地址
    await vi.waitFor(() => expect(direct.directProblem.value).toBe('上次连接服务器时没有报上这台电脑的局域网地址，恢复后才能直连'))
    h.setState('online')
    await settle()
    h.setState('degraded')
    await settle()
    await vi.waitFor(() => expect(direct.directProblem.value).toBe('这台电脑没有可用的直连证书')) // 界面最多隔 200 毫秒刷新
  })

  it('窗口藏着时恢复连接：打开着的会话里没看过的不算看过，回到前台才算', async () => {
    const { store } = session.engine
    h.setState('degraded')
    await session.openConversation(8)
    await store.putMessage(message('m-at', { conv_id: 8, seq: undefined, p2p: { state: 'pending', raw: 'x', sig: 'x', received_at: '2026-12-24T01:00:01Z', unread: true } }))
    await store.putConversation({ id: 8, unread_local: 1, mention_local: true })
    const conv = async () => {
      const c = await store.getConversation(8)
      return [c?.unread_local, !!c?.mention_local]
    }
    const convs = [7, 8].map((id) => ({ id, type: 'group', status: 'active', max_seq: 2 }))
    h.own.wsRequest = (t: string) => (h.calls.push(t), t === 'sync.offline' ? new Promise(() => undefined) : Promise.resolve({ items: t === 'sync.convs' ? convs : [] }))
    h.setState('resyncing')
    await settle()
    expect(await conv()).toEqual([1, true])
    page.visibilityState = 'visible'
    page.change()
    await vi.waitFor(async () => expect(await conv()).toEqual([0, false]))
    page.visibilityState = 'hidden'
  })

  it('点开后台正在拉的会话：本机消息马上显示；那次拉取失败，成员和已读照样加载', async () => {
    const conv = { id: 9, type: 'group', name: '值班', status: 'active', max_seq: 2, joined_seq: 0, last_msg: message('late', { conv_id: 9, seq: 2 }) }
    await session.engine.store.putConversation(conv as never)
    await session.engine.store.putMessage(message('here', { conv_id: 9, seq: 1, origin: 'online' }))
    await session.engine.store.setLocalMaxSeq(9, 1)
    let fail = (): void => undefined
    let pulls = 0
    h.own.wsRequest = (t: string, d: { conv_id: number }) => {
      if (t === 'sync.convs') return Promise.resolve({ items: [conv] })
      if (t === 'sync.offline') return new Promise(() => undefined)
      if (t !== 'sync.msgs' || d.conv_id !== 9) return Promise.resolve({ items: [] })
      pulls += 1
      return new Promise((_, reject) => (fail = () => reject(new Error('请求超时'))))
    }
    h.own.convs = {
      get: async () => conv,
      members: async () => ({ items: [{ user: { id: 17, display_name: '张伟' }, role: 'member' }] }),
      reads: async () => ({ items: [{ user_id: 17, read_seq: 1, joined_seq: 0 }] }),
    }
    h.setState('reconnecting')
    h.setState('online')
    await settle()
    expect(pulls).toBe(1)
    const opened = session.openConversation(9)
    await settle()
    expect(session.activeMessages.value.map((x) => x.id)).toEqual(['here'])
    fail()
    await opened
    await settle()
    expect(toasts.value.at(-1)?.text).toBe('最新的消息没有取到，再点一次这个会话重试')
    expect([pulls, session.activeMembers.value.length, session.activeReads.value.length]).toEqual([1, 1, 1])
    expect(session.activeMessages.value.map((x) => x.id)).toEqual(['here'])
  })

  it('从通讯录发起单聊时消息没取到：有提示，成员照样加载；再点一次重新拉；跳转的目标没取到时不留着', async () => {
    const conv = { id: 10, type: 'direct', status: 'active', max_seq: 2, joined_seq: 0, peer_user: { id: 17, display_name: '张伟' } }
    let broken = true
    h.own.wsRequest = async (t: string) => {
      if (t !== 'sync.msgs') return {}
      if (broken) throw new Error('服务器忙')
      return { items: [message('a', { conv_id: 10, seq: 1 }), message('b', { conv_id: 10, seq: 2 })], has_more: false }
    }
    h.own.convs = {
      get: async () => conv,
      direct: async () => conv,
      history: async () => ({ items: [], has_more: false }),
      members: async () => ({ items: [{ user: { id: 17, display_name: '张伟' }, role: 'member' }] }),
      reads: async () => ({ items: [] }),
    }
    clearToasts()
    await session.openDirect(17)
    await settle()
    expect([session.activeMessages.value.length, session.activeMembers.value.length]).toEqual([0, 1])
    expect(toasts.value.map((x) => x.text)).toEqual(['消息没有取到，再点一次这个会话重试'])
    await session.locateMessage(10, 2, 'b')
    expect(session.locateTarget.value).toBeUndefined()
    broken = false
    await session.openConversation(10)
    expect(session.activeMessages.value.map((x) => x.id)).toEqual(['a', 'b'])
    clearToasts()
    await session.locateMessage(10, 2, 'b')
    expect(session.locateTarget.value).toEqual({ key: 'b', seq: 2 })
    await session.locateMessage(10, undefined, 'gone')
    expect([session.locateTarget.value, toasts.value.map((x) => x.text)]).toEqual([undefined, ['没有找到这条消息']])
  })

  describe('翻历史和跳转：一条补传消息序号最大、时间最早', () => {
    const total = 2700
    const hour = (n: number) => ((BigInt(Date.UTC(2026, 11, 1)) + BigInt(n) * 1000n) << 16n).toString()
    const all = Array.from({ length: total }, (_, i) => message(`n${i + 1}`, { conv_id: 12, seq: i + 1, hlc: hour(i + 1), origin: 'online' }))
    all[total - 1] = message(`n${total}`, { conv_id: 12, seq: total, hlc: hour(0) })
    const conv = { id: 12, type: 'group', name: '大群', status: 'active', max_seq: total, joined_seq: 0, read_seq: total, unread: 0, last_msg: all[total - 2] }
    const asked: number[] = []
    let failAt = 0
    let hold: Promise<void> | undefined
    const mins = () => Math.min(...session.activeMessages.value.map((m) => m.seq!))
    const texts = () => toasts.value.map((x) => x.text)

    beforeEach(async () => {
      clearToasts()
      asked.length = failAt = 0
      hold = undefined
      h.own.wsRequest = async (t: string, d: { after_seq: number }) => {
        if (t !== 'sync.msgs') return {}
        await hold
        return { items: all.slice(d.after_seq, d.after_seq + 200), has_more: d.after_seq + 200 < total }
      }
      h.own.convs = {
        get: async () => conv,
        history: async (_: number, q: { before_seq: number; limit: number }) => {
          asked.push(q.before_seq)
          if (asked.length === failAt) throw new Error('超时')
          const from = Math.max(0, q.before_seq - 1 - q.limit)
          return { items: all.slice(from, q.before_seq - 1), has_more: from > 0 }
        },
        members: async () => ({ items: [] }),
        reads: async () => ({ items: [] }),
      }
      await session.openConversation(10)
      // 每条用例都从只有最近一页开始
      await session.engine.store.clear()
      await session.engine.store.putConversation(conv as never)
    })

    it('往上翻：从序号最小的往前取，不是显示在最前面的那条', async () => {
      await session.openConversation(12)
      expect([session.activeMessages.value[0]?.seq, mins()]).toEqual([total, 2501])
      await session.loadOlder()
      await session.loadOlder()
      expect([asked, mins()]).toEqual([[2501, 2451], 2401])
    })

    it('跳到较早的一条：能跳到；太早的说还没翻到，再点一次接着找', async () => {
      await session.locateMessage(12, 2200, 'n2200')
      expect([session.locateTarget.value?.key, texts()]).toEqual(['n2200', []])
      await session.locateMessage(12, 10, 'n10')
      expect([session.locateTarget.value, texts()]).toEqual([undefined, ['这条消息比较早，还没有翻到，再点一次继续找']])
      await session.locateMessage(12, 10, 'n10')
      expect(session.locateTarget.value?.key).toBe('n10')
    })

    it('历史没有取到、断线时，不说没有找到', async () => {
      failAt = 1
      await session.locateMessage(12, 2300, 'n2300')
      expect([session.locateTarget.value, texts()]).toEqual([undefined, ['这条消息没有取到，请再试一次']])
      clearToasts()
      h.own.state = 'reconnecting'
      failAt = 2
      await session.locateMessage(12, 2300, 'n2300')
      h.own.state = 'online'
      expect(texts()).toEqual(['正在连接服务器，恢复后再试'])
    })

    it('往上翻没取到、断线时：不当成没有更早的，之后还能翻', async () => {
      await session.openConversation(12)
      failAt = 1
      expect([await session.loadOlder(), session.hasOlder.value]).toEqual([false, true])
      h.own.state = 'reconnecting'
      expect([await session.loadOlder(), session.hasOlder.value, asked.length]).toEqual([false, true, 1])
      h.own.state = 'online'
      expect([await session.loadOlder(), mins()]).toEqual([true, 2451])
    })

    it('最近一页拉到了才算好：没取到时不算，再点一次取到就算', async () => {
      const ready = session.pageReady
      let go = (): void => undefined
      hold = new Promise((r) => (go = r))
      const opened = session.openConversation(12)
      await settle()
      expect(ready.value).toBe(false)
      go()
      await opened
      expect(ready.value).toBe(true)

      await session.engine.store.clear()
      await session.engine.store.putConversation(conv as never)
      await session.openConversation(10)
      hold = Promise.reject(new Error('服务器忙'))
      await session.openConversation(12)
      expect([ready.value, texts()]).toEqual([false, [expect.stringContaining('没有取到，再点一次这个会话重试')]])
      hold = undefined
      await session.openConversation(12)
      expect(ready.value).toBe(true)
    })

    it('最新的本来就在本机、不用拉的：重新打开也算好了', async () => {
      await session.openConversation(12)
      await session.openConversation(10)
      await settle()
      let pulls = 0
      const ws = h.own.wsRequest as (t: string, d: unknown) => Promise<unknown>
      h.own.wsRequest = (t: string, d: unknown) => ((pulls += t === 'sync.msgs' ? 1 : 0), ws(t, d))
      const opened = session.openConversation(12)
      expect(session.pageReady.value).toBe(false)
      await opened
      expect([session.pageReady.value, pulls]).toEqual([true, 0])
    })

    it('切到别的会话以后，前一个会话晚到的结果不算', async () => {
      let go12 = (): void => undefined
      let go13 = (): void => undefined
      const wait12 = new Promise<void>((r) => (go12 = r))
      const wait13 = new Promise<void>((r) => (go13 = r))
      const pull = h.own.wsRequest as (t: string, d: { conv_id: number }) => Promise<unknown>
      h.own.wsRequest = async (t: string, d: { conv_id: number }) => {
        if (t === 'sync.msgs') await (d.conv_id === 12 ? wait12 : wait13)
        return pull(t, d)
      }
      await session.engine.store.putConversation({ ...conv, id: 13, max_seq: 2 } as never)
      const first = session.openConversation(12)
      await settle()
      const second = session.openConversation(13)
      await settle()
      go12()
      await first
      await settle()
      expect([session.activeConvId.value, session.pageReady.value]).toEqual([13, false])
      go13()
      await second
      expect(session.pageReady.value).toBe(true)
    })

    it('打开时没取到、后来由后台补上的：也算拉到了；没补齐、断线时不算', async () => {
      hold = Promise.reject(new Error('服务器忙'))
      await session.openConversation(12)
      expect(session.pageReady.value).toBe(false)
      hold = undefined
      const { store } = session.engine
      const arrive = async (seq: number) => {
        await store.putMessage(all[seq - 1]!)
        await store.setLocalMaxSeq(12, seq)
        ;(session.engine as unknown as { events: { emit: (t: string, v: number) => void } }).events.emit('messages', 12)
        await settle()
      }
      await arrive(total - 1)
      expect(session.pageReady.value).toBe(false)
      h.own.state = 'reconnecting'
      await arrive(total)
      expect(session.pageReady.value).toBe(false)
      h.own.state = 'online'
      await arrive(total)
      expect(session.pageReady.value).toBe(true)
      await session.openConversation(12) // 已经好了：再点不重新拉，也不再提示
      expect(texts()).toEqual(['消息没有取到，再点一次这个会话重试'])
    })

    it('打开时没取到，跳转时补上了：也算拉到了', async () => {
      hold = Promise.reject(new Error('服务器忙'))
      await session.openConversation(12)
      await session.locateMessage(12, undefined)
      expect(session.pageReady.value).toBe(false)
      const pull = h.own.wsRequest as (t: string, d: unknown) => Promise<unknown>
      let left = 1 // 点跳转时重新打开的那次也没取到
      h.own.wsRequest = async (t: string, d: unknown) => {
        if (t === 'sync.msgs' && left-- > 0) throw new Error('服务器忙')
        return pull(t, d)
      }
      hold = undefined
      await session.locateMessage(12, total, `n${total}`)
      expect([session.locateTarget.value?.key, session.pageReady.value]).toEqual([`n${total}`, true])
    })

    /** 清理前后都要对账。 */
    const syncable = () => {
      const pull = h.own.wsRequest as (t: string, d: unknown) => Promise<unknown>
      h.own.wsRequest = async (t: string, d: unknown) => (t === 'sync.convs' ? { items: [conv] } : pull(t, d))
    }

    it('翻到头以后清理缓存：换成重新拉的最近一页，还能往前翻；翻历史途中清理的，取回的那一页不要', async () => {
      syncable()
      const store = session.engine.store
      const max = vi.spyOn(store, 'getLocalMaxSeq')
      store.clearSynced = async () => {
        const list = await store.listMessages(12)
        for (const m of list) await store.removeMessage(12, m.id)
        max.mockResolvedValue(undefined) // 桌面端清完就没有了
        return list.length
      }
      try {
        await session.openConversation(12)
        const convs = h.own.convs as { history: (id: number, q: object) => Promise<{ items: unknown[]; has_more: boolean }> }
        const history = convs.history
        convs.history = async (id, q) => ({ ...(await history(id, q)), has_more: false })
        await session.loadOlder()
        expect([session.hasOlder.value, mins()]).toEqual([false, 2451])
        let go = (): void => undefined
        const wait = new Promise<void>((r) => (go = r))
        convs.history = async (id, q) => (await wait, history(id, q))
        await session.clearMessageCache()
        const older = session.loadOlder()
        await settle() // 请求已经发出去了
        await session.clearMessageCache()
        go()
        expect([await older, session.hasOlder.value, session.activeMessages.value]).toEqual([false, true, []])
      } finally {
        delete store.clearSynced
        max.mockRestore()
      }
    })

    it('还在清理时在旧列表上往前翻：等清完从本机现有的接着取，中间不缺', async () => {
      syncable()
      const store = session.engine.store
      const max = vi.spyOn(store, 'getLocalMaxSeq')
      const wipe = async () => {
        const list = await store.listMessages(12)
        for (const m of list) await store.removeMessage(12, m.id)
        max.mockResolvedValueOnce(undefined)
        return list.length
      }
      try {
        await session.openConversation(12)
        await session.loadOlder()
        await session.loadOlder()
        expect(mins()).toBe(2401)
        let go = (): void => undefined
        const wait = new Promise<void>((r) => (go = r))
        store.clearSynced = async () => (await wait, wipe())
        const cleared = session.clearMessageCache()
        await settle() // 正在删，屏幕上还是旧的
        const older = session.loadOlder()
        await settle()
        go()
        await Promise.all([cleared, older])
        await settle()
        await session.loadOlder()
        const seqs = (await session.engine.listMessages(12)).map((m) => m.seq!).sort((a, b) => a - b)
        expect(seqs).toEqual(Array.from({ length: total - seqs[0]! + 1 }, (_, i) => seqs[0]! + i))
        expect(seqs[0]).toBeGreaterThan(2401)
      } finally {
        delete store.clearSynced
        max.mockRestore()
      }
    })

    it('对账还没成功时，跳到断线期间来的消息：先补拉再跳；没取到时说没有取到', async () => {
      const known = { ...conv, max_seq: 2690 }
      ;(h.own.convs as Record<string, unknown>).get = async () => known
      await session.engine.store.putConversation(known as never)
      await session.engine.store.setLocalMaxSeq(12, 2690)
      await session.openConversation(12)
      hold = Promise.reject(new Error('服务器忙'))
      await session.locateMessage(12, 2695, 'n2695')
      expect([session.locateTarget.value, texts()]).toEqual([undefined, ['这条消息没有取到，请再试一次']])
      clearToasts()
      hold = undefined
      await session.locateMessage(12, 2695, 'n2695')
      expect([session.locateTarget.value?.key, texts(), asked]).toEqual(['n2695', [], []])
    })

    it('先点要往前翻几页的，再点马上能跳到的：停在后点的那条，前一次不再往前取', async () => {
      await session.openConversation(12)
      const convs = h.own.convs as { history: (id: number, q: object) => Promise<unknown> }
      const history = convs.history
      convs.history = async (id, q) => (await settle(), history(id, q))
      const first = session.locateMessage(12, 1900, 'n1900')
      await new Promise((r) => setTimeout(r, 5))
      await session.locateMessage(12, 2600, 'n2600')
      await first
      expect([session.locateTarget.value?.key, texts(), asked.length]).toEqual(['n2600', [], 1])
    })

    it('读本机消息的时候切走：不在别的会话里提示，也不去取历史', async () => {
      const store = session.engine.store
      const read = store.listMessages
      // 从第几次读列表时切走：两次核对都要覆盖到
      for (const at of [1, 2, 3, 4, 5]) {
        await session.openConversation(12)
        await settle()
        asked.length = 0
        clearToasts()
        let n = 0
        let away: Promise<void> | undefined
        store.listMessages = async (id: number) => {
          const list = await read.call(store, id)
          if (id === 12 && ++n === at) {
            away = session.openConversation(10)
            await settle()
          }
          return list
        }
        await session.locateMessage(12, 2650, 'gone')
        store.listMessages = read
        await away
        expect([texts(), asked], `第 ${at} 次`).toEqual(away ? [[], []] : [['没有找到这条消息'], []])
      }
    })

    it('会话还在加载时跳转、连着跳两次：等加载完再找', async () => {
      let go = (): void => undefined
      hold = new Promise((r) => (go = r))
      const opening = session.openConversation(12)
      const jumps = [session.locateMessage(12, 2600, 'n2600'), session.locateMessage(12, 2600, 'n2600')]
      await settle()
      expect(texts()).toEqual([])
      go()
      await Promise.all([opening, ...jumps])
      expect([session.locateTarget.value?.key, texts()]).toEqual(['n2600', []])
    })

    it('打开后去了别的页面，补拉才失败：不在那里弹出提示；回到消息页重新拉', async () => {
      let fail = (): void => undefined
      hold = new Promise((_, reject) => (fail = () => reject(new Error('请求超时'))))
      const opening = session.openConversation(12)
      await settle()
      session.view.value = 'contacts'
      fail()
      await opening
      expect(texts()).toEqual([])
      hold = undefined
      session.view.value = 'messages'
      await settle()
      expect(session.activeMessages.value).toHaveLength(200)
    })

    it('翻历史途中退出、换账号登录：前一个账号取回的不写进来', async () => {
      await session.openConversation(12)
      let go = (): void => undefined
      const wait = new Promise<void>((r) => (go = r))
      const convs = h.own.convs as { history: (id: number, q: object) => Promise<unknown> }
      const history = convs.history
      convs.history = async (id, q) => (await wait, history(id, q))
      const older = session.loadOlder()
      session.stop()
      h.own.user = { id: 21, username: '', display_name: '李娜' }
      session.start()
      go()
      await older
      await settle()
      expect(await session.engine.store.listMessages(12)).toEqual([])
      h.own.user = { id: 9, username: '', display_name: '林晓' }
    })
  })

  it('置顶、移除会话、改资料、换头像的响应在换账号以后才回来：不写进下一个账号，也不弹提示', async () => {
    const mine = { id: 13, type: 'group', name: '两人都在的群', status: 'active', max_seq: 9, joined_seq: 0, read_seq: 5, unread: 4 }
    for (const [ok, relogin] of [[true, true], [false, true], [true, false], [false, false]] as const) {
      await session.engine.putConversation(mine as never)
      let go = (): void => undefined
      const wait = new Promise<void>((r) => (go = r))
      const late = (v: unknown) => async () => {
        await wait
        if (!ok) throw new Error('超时')
        return v
      }
      h.own.convs = { settings: late({ pinned: true, muted: true, hidden_seq: 9 }), update: late({}), get: async () => mine }
      h.own.org = { idle: async () => undefined, updateMe: late({ id: 9, display_name: '林晓' }), uploadAvatar: late({ avatar_ver: 777 }) }
      const { me } = session.book
      clearToasts()
      const all = [session.setPinned(13, true), session.hideConversation(13), session.renameGroup(13, '改名'), session.saveProfile({}), session.uploadMyAvatar(new Blob(['x']))]
      session.stop()
      if (relogin) {
        h.own.user = { id: 21, username: '', display_name: '李娜' }
        session.start()
        await settle()
        await session.engine.putConversation(mine as never)
      }
      go()
      await Promise.all(all)
      await settle()
      const now = await session.engine.getConversation(13)
      expect([now?.pinned, now?.hidden_seq, session.book.me === me, toasts.value.length], `${ok} ${relogin}`).toEqual([undefined, undefined, true, 0])
      if (relogin) session.stop()
      h.own.user = { id: 9, username: '', display_name: '林晓' }
      session.start()
      await settle()
    }
    delete h.own.org
  })

  it('退群的人不再算进已读、未读：以前收到过他的已读位置，之后再来消息也不算', async () => {
    const at = (user_id: number, read_seq: number) => ({ user_id, read_seq, joined_seq: 0 })
    let reads = [at(9, 3), at(12, 2), at(17, 2)]
    const left = message('left', { conv_id: 12, seq: 4, kind: 'system', sender_kind: 'system', content: { event: 'member_left' } })
    const conv = { id: 12, type: 'group', name: '值班', status: 'active', max_seq: 3, joined_seq: 0, read_seq: 3, unread: 0 }
    h.own.wsRequest = async (t: string) => (t === 'sync.msgs' ? { items: [], has_more: false } : {})
    h.own.convs = { get: async () => conv, history: async () => ({ items: [], has_more: false }), members: async () => ({ items: reads.map((r) => ({ user: { id: r.user_id, display_name: '某人' }, role: 'member' })) }), reads: async () => ({ items: reads }) }
    await session.engine.putConversation(conv as never)
    await session.openConversation(12)
    await settle()
    const now = () => session.activeReads.value.map((r) => [r.user_id, r.read_seq])
    h.emit('onPush', { t: 'read.push', d: { conv_id: 12, members: [{ user_id: 17, read_seq: 3 }] } })
    await vi.waitFor(() => expect(now()).toEqual([[9, 3], [12, 2], [17, 3]]))
    reads = reads.slice(0, 2)
    h.emit('onPush', { t: 'msg.push', d: left })
    await vi.waitFor(() => expect(now()).toEqual([[9, 3], [12, 2]]))
    h.emit('onPush', { t: 'msg.push', d: message('next', { conv_id: 12, seq: 5, sender_id: 12 }) })
    h.emit('onPush', { t: 'read.push', d: { conv_id: 12, members: [{ user_id: 12, read_seq: 5 }] } })
    await vi.waitFor(() => expect(now()).toContainEqual([12, 5]))
    expect(now()).toEqual([[9, 3], [12, 5]])
  })

  it('@本人的消息过了保留期，只剩系统提示：打开后按最大序号报一次已读；往前还有普通消息、或没取到时不报', async () => {
    page.visibilityState = 'visible'
    const joined = message('sys', { conv_id: 11, seq: 6, kind: 'system', sender_kind: 'system', content: { event: 'member_joined' } })
    const conv = { id: 11, type: 'group', name: '老群', status: 'active', max_seq: 6, joined_seq: 0, read_seq: 1, mention_seq: 3, unread: 0, last_msg: joined }
    const marks: unknown[] = []
    let older: () => Promise<unknown> = () => Promise.reject(new Error('服务器忙'))
    h.own.wsRequest = async (t: string, d: { conv_id: number; read_seq: number }) => {
      if (t === 'read.mark') return marks.push([d.conv_id, d.read_seq]), { read_seq: d.read_seq, unread: 0 }
      return t === 'sync.msgs' ? { items: [joined], has_more: false } : {}
    }
    h.own.convs = { get: async () => conv, history: () => older(), members: async () => ({ items: [] }), reads: async () => ({ items: [] }) }
    await session.engine.putConversation(conv as never)
    const reopen = async () => {
      await session.openConversation(10)
      await session.openConversation(11)
      await settle()
    }
    await reopen()
    older = async () => ({ items: [message('old', { conv_id: 11, seq: 5 })], has_more: false })
    await reopen()
    older = async () => ({ items: [], has_more: true })
    await reopen()
    expect(marks).toEqual([])
    older = async () => ({ items: [], has_more: false })
    await reopen()
    expect(marks).toEqual([[11, 6]])
    expect((await session.engine.getConversation(11))?.read_seq).toBe(6)
    await reopen()
    expect(marks).toHaveLength(1)
    // 新消息已经算进最大序号、本机还没拉到：不能当成没有
    await session.engine.putConversation({ ...conv, max_seq: 9, mention_seq: 8, read_seq: 6, unread: 1 } as never)
    ;(h.own.convs as Record<string, unknown>).history = async (_: number, q: { before_seq: number }) => ({ items: [message('new', { conv_id: 11, seq: 8 })].filter((m) => m.seq! < q.before_seq), has_more: false })
    await reopen()
    expect(marks).toHaveLength(1)
    page.visibilityState = 'hidden'
  })
})

describe('提醒、在线状态、和自己的会话', () => {
  const quiet = { type: 'group', name: '值班', status: 'active', muted: true, max_seq: 2, hidden_seq: 2, joined_seq: 0, read_seq: 2, unread: 0 }
  const chat = { type: 'direct', status: 'active', peer_user: { id: 17, display_name: '张伟' }, max_seq: 2, joined_seq: 0, read_seq: 2, unread: 0 }
  const push = (conv_id: number, over: Partial<StoredMessage> = {}) => h.emit('onPush', { t: 'msg.push', d: message(`n${conv_id}`, { conv_id, origin: 'online', ...over }) })
  const seen = () => h.notices.map((n) => [n.title, n.body, n.group, n.reply])
  beforeEach(() => {
    h.setState('online')
    page.visibilityState = 'hidden'
    h.own.wsRequest = async (t: string) => (t === 'sync.msgs' ? { items: [], has_more: false } : {})
    h.own.org = { idle: async () => undefined }
  })
  afterAll(() => void delete h.own.org)

  it('免打扰又从列表移除的群：普通消息不提醒，@本人的照样提醒，标题是群名', async () => {
    for (const id of [21, 22]) await session.engine.putConversation({ ...quiet, id } as never)
    h.own.convs = { get: () => new Promise(() => undefined) }
    push(21)
    push(22, { sender_id: 404, content: { text: '@林晓 在吗', mentions: [9] } })
    await settle()
    expect(seen()).toEqual([['值班', '某同事：@林晓 在吗', true, false]])
  })

  it('移除过的、第一次发来的单聊：标题是对方姓名，能快速回复；取不到资料才写“新消息”', async () => {
    await session.engine.putConversation({ ...chat, id: 23, hidden_seq: 2 } as never)
    h.own.convs = { get: async (id: number) => (id === 24 ? { ...chat, id } : Promise.reject(new Error('超时'))) }
    push(23)
    await settle()
    push(24)
    await settle()
    push(25, { sender_id: 404 })
    await settle()
    expect(seen()).toEqual([['张伟', '在吗', false, true], ['张伟', '在吗', false, true], ['新消息', '某同事：在吗', true, false]])
  })

  it('弹窗、提示音各看各的开关；会话免打扰都没有，免打扰时段里 @我、提醒未读弹但不响', async () => {
    let rang = 0
    const node = { connect: (x: unknown) => x, start: () => undefined, stop: () => undefined, frequency: {}, gain: { setValueAtTime: () => undefined, exponentialRampToValueAtTime: () => undefined } }
    vi.stubGlobal('AudioContext', class {
      currentTime = 0
      destination = node
      createGain = () => node
      createOscillator = () => (rang++, node)
    })
    const old = { ...prefs.notify, dndUntil: prefs.dndUntil }
    await session.engine.putConversation({ ...chat, id: 27 } as never)
    await session.engine.putConversation({ ...quiet, id: 28, hidden_seq: 0 } as never)
    h.own.convs = { get: () => new Promise(() => undefined) }
    let seq = 2
    const got = async (popup: boolean, sound: boolean, conv_id = 27, content: object = { text: '在吗' }) => {
      Object.assign(prefs.notify, { popup, sound })
      rang = h.notices.length = 0
      seq++
      push(conv_id, { id: `s${seq}`, seq, content } as never)
      await settle()
      return [h.notices.length, rang > 0]
    }
    const reminded = async (popup: boolean, sound: boolean, conv_id = 27) => {
      Object.assign(prefs.notify, { popup, sound })
      rang = h.notices.length = 0
      h.emit('onPush', { t: 'event.push', d: { kind: 'msg_remind', conv_id, msg_id: `r${++seq}`, seq, sender: { id: 12, display_name: '赵磊' }, summary: '看一下' } })
      await settle()
      return [h.notices.length, rang > 0]
    }
    const at = { text: '@林晓', mentions: [9] }
    expect([await got(true, true), await got(false, true), await got(true, false), await got(false, false)]).toEqual([[1, true], [0, true], [1, false], [0, false]])
    expect(await got(true, true, 28)).toEqual([0, false])
    expect([await got(false, true, 27, at), await got(true, true, 28, at)]).toEqual([[1, true], [1, true]]) // 强提醒：关了弹窗、会话免打扰也弹
    expect([await reminded(false, true), await reminded(true, false), await reminded(true, true, 28)]).toEqual([[1, true], [1, false], [1, true]])
    prefs.dndUntil = Date.now() + 60_000
    expect([await got(true, true), await got(true, true, 28, at), await reminded(true, true)]).toEqual([[0, false], [1, false], [1, false]])
    prefs.dndUntil = old.dndUntil
    Object.assign(prefs.notify, { popup: old.popup, sound: old.sound })
  })

  it('等资料时退出登录：不提醒', async () => {
    let done = (_: unknown): void => undefined
    h.own.convs = { get: () => new Promise((r) => (done = r)) }
    push(26)
    await settle()
    session.stop()
    done({ ...chat, id: 26 })
    await settle()
    expect(seen()).toEqual([])
    session.start()
    await settle()
  })

  it('人离开时断线又连上：再报一次空闲；断线时离开的连上后补报；人在就不报', async () => {
    const idle = vi.fn(async (_: { idle: boolean }) => undefined)
    h.own.org = { idle }
    const show = (state: string) => ((page.visibilityState = state), page.change())
    const reconnect = () => ['reconnecting', 'resyncing', 'online'].forEach(h.setState)
    const reported = () => idle.mock.calls.splice(0).map(([v]) => v.idle)
    show('visible')
    show('hidden')
    reported()
    reconnect()
    expect(reported()).toEqual([true])
    show('visible')
    expect(reported()).toEqual([false])
    reconnect()
    expect(reported()).toEqual([])
    h.setState('reconnecting')
    show('hidden')
    expect(reported()).toEqual([])
    h.setState('resyncing')
    h.setState('online')
    expect(reported()).toEqual([true])
    await settle()
  })

  it('桌面端按整台电脑算空闲：隐藏窗口不报，锁屏或 10 分钟没有操作才报，回来了取消', async () => {
    const idle = vi.fn(async (_: { idle: boolean }) => undefined)
    h.own.org = { idle }
    const system = { idle_ms: 0, locked: false }
    const invoke = vi.fn(async (cmd: string) => (cmd === 'system_idle' ? { ...system } : undefined))
    const reported = () => idle.mock.calls.splice(0).map(([v]) => v.idle)
    const check = async (now: Partial<typeof system>) => {
      Object.assign(system, now)
      h.windowEvents['im-keepalive']!()
      await settle()
      return reported()
    }
    page.visibilityState = 'visible'
    page.change()
    reported()
    Object.assign(window, { __TAURI_INTERNALS__: { invoke } })
    page.visibilityState = 'hidden'
    page.change()
    expect([...reported(), ...(await check({ idle_ms: 599_999 }))]).toEqual([])
    expect(await check({ idle_ms: 600_000 })).toEqual([true])
    expect(await check({ idle_ms: 10 })).toEqual([false])
    expect(await check({ locked: true })).toEqual([true])
    // 重新连上后服务端清掉了，人还没回来的再报一次
    for (const s of ['reconnecting', 'resyncing', 'online']) h.setState(s)
    await settle()
    expect(reported()).toEqual([true])
    expect(await check({ locked: false })).toEqual([false])
    // 取不到时按页面算；等的时候退出登录了就不报
    invoke.mockRejectedValueOnce('没有取到')
    expect(await check({})).toEqual([true])
    system.idle_ms = 0
    h.windowEvents['im-keepalive']!()
    session.stop()
    await settle()
    expect(reported()).toEqual([])
    Reflect.deleteProperty(window, '__TAURI_INTERNALS__')
    session.start()
    await settle()
  })

  it('搜到自己点开：打开文件传输助手，不去建和自己的单聊', async () => {
    const direct = vi.fn(async () => Promise.reject(new Error('请求参数不对')))
    const self = { id: 27, type: 'self', status: 'active', max_seq: 0, joined_seq: 0, read_seq: 0, unread: 0 }
    h.own.convs = { direct, selfConv: async () => self, get: async () => self, members: async () => ({ items: [] }), reads: async () => ({ items: [] }), history: async () => ({ items: [], has_more: false }) }
    clearToasts()
    await session.openDirect(9)
    expect([direct.mock.calls.length, session.activeConvId.value, toasts.value.length]).toEqual([0, 27, 0])
  })
})
