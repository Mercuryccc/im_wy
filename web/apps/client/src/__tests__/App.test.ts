import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => {
  const on: Record<string, Set<(v?: unknown) => void>> = {}
  const listen = (name: string) => (cb: (v?: unknown) => void) => {
    ;(on[name] ??= new Set()).add(cb)
    return () => on[name]!.delete(cb)
  }
  const emit = (name: string, v?: unknown) => on[name]?.forEach((cb) => cb(v))
  const im = {
    state: 'online',
    user: { id: 9 } as object | undefined,
    onStateChange: listen('state'),
    onKicked: listen('kicked'),
    onSessionExpired: listen('expired'),
    onWiped: listen('wiped'),
    onLogoutPending: listen('pending'),
    loadSession: async () => undefined,
    rest: { resolveUrl: (p: string) => p, get: async () => ({ package: null }) },
  }
  return { emit, im, start: vi.fn() }
})
vi.mock('../client', () => ({ im: h.im, MOCK_ENABLED: false }))
vi.mock('../im/session', () => ({ start: h.start }))
vi.mock('../im/avatar', () => ({ clearAvatars: vi.fn() }))
vi.mock('../shell/MainShell.vue', () => ({ default: { render: () => null } }))

beforeEach(() => vi.stubGlobal('fetch', async () => new Response('{"status":"ready"}')))

it('被强制下线：回到登录页，写明原因；重新登录后不再留着', async () => {
  const { default: App } = await import('../App.vue')
  const w = mount(App)
  expect(w.find('#lg-acc').exists()).toBe(false)
  /** 连接层先清掉登录态，再告诉原因。 */
  const kick = async (msg: string) => {
    Object.assign(h.im, { state: 'anonymous', user: undefined })
    h.emit('state', 'anonymous')
    h.emit('kicked', { code: 'same_platform_login', msg })
    await flushPromises()
    return w.get('[data-test=login-note]').text()
  }
  expect(await kick('你的账号在另一处浏览器登录，本机已下线')).toBe('你的账号在另一处浏览器登录，本机已下线')
  Object.assign(h.im, { state: 'online', user: { id: 9 } })
  h.emit('state', 'online')
  await flushPromises()
  expect([w.find('#lg-acc').exists(), h.start.mock.calls.length]).toEqual([false, 2])
  // 自己退出：没有上次留下的提示
  Object.assign(h.im, { state: 'anonymous', user: undefined })
  h.emit('state', 'anonymous')
  await flushPromises()
  expect([w.find('#lg-acc').exists(), w.find('[data-test=login-note]').exists()]).toEqual([true, false])
  expect(await kick('')).toBe('你已被下线，请重新登录')
  w.unmount()
})

it('登录失效（断线时被下线、别处改了密码）：写明要重新登录；没登录过的、自己退出后的不提示', async () => {
  const { default: App } = await import('../App.vue')
  const go = (user?: object) => {
    Object.assign(h.im, { state: user ? 'online' : 'anonymous', user })
    h.emit('state', h.im.state)
  }
  const note = async () => {
    await flushPromises()
    const el = w.find('[data-test=login-note]')
    return el.exists() ? el.text() : undefined
  }
  go()
  const w = mount(App)
  h.emit('expired')
  expect(await note()).toBeUndefined()
  go({ id: 9 })
  await flushPromises()
  /** 连接层先清掉登录态，马上通知失效。 */
  go()
  h.emit('expired')
  expect(await note()).toBe('登录已失效，请重新登录')
  go({ id: 9 })
  await flushPromises()
  expect(w.find('#lg-acc').exists()).toBe(false)
  go()
  expect(await note()).toBeUndefined()
  h.emit('expired')
  expect(await note()).toBeUndefined()
  w.unmount()
})
