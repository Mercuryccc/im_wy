import { describe, expect, it, vi } from 'vitest'
import { createDesktopSyncStore, createSecretStore, type Invoke } from './desktop-store'
import type { StoredMessage } from './store-adapter'

type Call = [string, Record<string, unknown> | undefined]

/** 假的 Tauri invoke：记下每次调用；answer 决定返回什么（默认 null，同 Rust 的 Option::None / ()）。 */
function fakeInvoke(answer: (cmd: string, args?: Record<string, unknown>) => unknown = () => null) {
  const calls: Call[] = []
  const invoke = (async (cmd: string, args?: Record<string, unknown>) => {
    calls.push([cmd, args])
    return answer(cmd, args)
  }) as Invoke
  return { calls, invoke }
}

const message: StoredMessage = { conv_id: 1, id: 'm1', kind: 'text', content: { text: '周报' }, hlc: '7' }

describe('桌面端存储适配', () => {
  it('打开之前的调用排在打开之后；参数名与 Rust 一致，undefined 转成 null 表示删字段', async () => {
    let opened!: () => void
    const gate = new Promise<void>((r) => (opened = r))
    const { calls, invoke } = fakeInvoke((cmd) => (cmd === 'local_db_open' ? gate : null))
    const store = createDesktopSyncStore(invoke)
    void store.open(17)
    const put = store.putMessage({ ...message, content: undefined, local: undefined })
    const read = store.setReadSeq(1, 5)
    await Promise.resolve()
    expect(calls).toEqual([['local_db_open', { userId: 17 }]])
    opened()
    await Promise.all([put, read])
    expect(calls.slice(1)).toEqual([
      ['local_db_call', { op: 'putMessage', args: { msg: { conv_id: 1, id: 'm1', kind: 'text', content: null, hlc: '7', local: null } } }],
      ['local_db_call', { op: 'setReadSeq', args: { convId: 1, readSeq: 5, unread: undefined } }],
    ])
    // Rust 的 None 回来是 null，接口上是 undefined
    expect(await store.getConversation(3)).toBeUndefined()
    expect(await store.getLocalMaxSeq(3)).toBeUndefined()
  })

  it('退出登录只关库；关库后读为空、写不再到 Rust，之前发出又失败的调用不报错', async () => {
    let fail = false
    const { calls, invoke } = fakeInvoke((cmd) => {
      if (cmd === 'local_db_call' && fail) throw new Error('本地库没有打开')
      return cmd === 'local_db_call' ? [message] : null
    })
    const store = createDesktopSyncStore(invoke)
    await store.open(17)
    expect(await store.listMessages(1)).toEqual([message])
    const late = store.listMessages(1)
    fail = true
    await store.close()
    expect(await late).toEqual([])
    expect(calls.at(-1)).toEqual(['local_db_close', undefined])
    calls.length = 0
    expect(await store.listConversations()).toEqual([])
    await store.putMessage(message)
    expect(calls).toEqual([])
  })

  it('大小和清理经 Rust；库打不开改用内存时没有', async () => {
    const usage = { bytes: 4096, waiting: 1, unsent: 0, refused: 0 }
    const { calls, invoke } = fakeInvoke((cmd, args) => (cmd !== 'local_db_call' ? null : args?.op === 'usage' ? usage : 7))
    const store = createDesktopSyncStore(invoke)
    expect(await store.usage!()).toBeUndefined() // 没登录
    await store.open(17)
    expect([await store.usage!(), await store.clearSynced!()]).toEqual([usage, 7])
    expect(calls.slice(1).map(([, args]) => args)).toEqual([{ op: 'usage', args: {} }, { op: 'clearSynced', args: {} }])
    const broken = createDesktopSyncStore((() => Promise.reject(new Error('打不开'))) as Invoke)
    await broken.open(17)
    expect([await broken.usage!(), await broken.clearSynced!()]).toEqual([undefined, undefined])
  })

  it('打开、关闭、擦除按调用顺序到 Rust', async () => {
    const { calls, invoke } = fakeInvoke()
    const store = createDesktopSyncStore(invoke)
    void store.open(1)
    void store.close()
    void store.open(2)
    await store.wipe()
    expect(calls.map(([cmd, args]) => (args ? `${cmd}:${args.userId}` : cmd))).toEqual([
      'local_db_open:1',
      'local_db_close',
      'local_db_open:2',
      'local_wipe',
    ])
    expect(await store.listContacts()).toEqual([])
  })

  it('库打不开时这次登录用内存：照常读写，不搜本地，关闭时不调 Rust', async () => {
    const failed = vi.fn()
    const { calls, invoke } = fakeInvoke((cmd) => {
      if (cmd === 'local_db_open') throw new Error('本地库读写失败')
      return null
    })
    const store = createDesktopSyncStore(invoke, failed)
    await store.open(17)
    expect(failed).toHaveBeenCalledTimes(1)
    await store.putMessage(message)
    expect(await store.listMessages(1)).toEqual([message])
    expect(await store.searchMessages({ q: '周报' })).toEqual({ items: [], total: 0 })
    await store.close()
    expect(calls.map(([cmd]) => cmd)).toEqual(['local_db_open'])
  })

  it('本地搜索把条件原样交给 Rust', async () => {
    const page = { items: [{ message, text: '周报' }], total: 1 }
    const { calls, invoke } = fakeInvoke((cmd) => (cmd === 'local_db_call' ? page : null))
    const store = createDesktopSyncStore(invoke)
    await store.open(17)
    expect(await store.searchMessages({ q: '周报', conv_id: 1, limit: 50 })).toEqual(page)
    expect(calls.at(-1)).toEqual(['local_db_call', { op: 'searchMessages', args: { q: '周报', conv_id: 1, limit: 50 } }])
  })
})

describe('秘密存储', () => {
  it('经 secret_get / secret_set 读写；undefined 表示删掉', async () => {
    const { calls, invoke } = fakeInvoke((cmd, args) => (cmd === 'secret_get' && args?.key === 'im.device_id' ? 'dv_1' : null))
    const secrets = createSecretStore(invoke)
    expect(await secrets.get('im.device_id')).toBe('dv_1')
    expect(await secrets.get('im.refresh')).toBeUndefined()
    await secrets.set('im.refresh', { refresh_token: 'rt', device_id: 'dv_1' })
    await secrets.set('im.refresh', undefined)
    expect(calls.slice(2)).toEqual([
      ['secret_set', { key: 'im.refresh', value: { refresh_token: 'rt', device_id: 'dv_1' } }],
      ['secret_set', { key: 'im.refresh', value: null }],
    ])
  })
})
