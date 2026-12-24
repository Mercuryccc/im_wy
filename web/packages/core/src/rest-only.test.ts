import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createClient } from './index'
import { MockSocket } from './test-socket'

/** 假服务端：只有现在这个令牌有效；refresh 换一个新的，或按设定拒绝。 */
function server() {
  const s = { token: '', n: 0, me: 9, refresh: 'ok' as 'ok' | 'rejected' | 'down', calls: [] as string[] }
  const issue = () => (s.token = `at_${(s.n += 1)}`)
  const fail = (status: number, code: string) => Response.json({ err: { code, msg: '登录已失效，请重新登录' } }, { status })
  const fetcher = vi.fn(async (input: string, init?: RequestInit) => {
    const path = input.replace('/api/v1', '')
    s.calls.push(path)
    const body = { access_token: '', access_expires_in: 7200, refresh_expires_in: 2592000 }
    if (path === '/auth/login') return Response.json({ ...body, access_token: issue(), device_id: 'dv_1', must_change_password: false, user: { id: 9, username: 'IT0021', display_name: '王强' } })
    if (path === '/auth/refresh') {
      if (s.refresh === 'down') throw new TypeError('断网')
      return s.refresh === 'ok' ? Response.json({ ...body, access_token: issue() }) : fail(401, 'unauthorized')
    }
    if ((init?.headers as Record<string, string>).Authorization !== `Bearer ${s.token}`) return fail(401, 'unauthorized')
    if (path === '/auth/me') return Response.json({ id: s.me, username: 'x', display_name: 'x', must_change_password: false, roles: [{ role: 'sysadmin' }] })
    if (path === '/denied') return fail(401, 'wrong_password')
    return Response.json({ path, body: init?.body })
  })
  return { s, fetcher }
}

const sockets = vi.fn((url: string) => new MockSocket(url) as unknown as WebSocket)

async function signedIn() {
  const { s, fetcher } = server()
  const client = createClient({ clientVersion: '0.1.0', realtime: false, fetcher, socketFactory: sockets })
  const expired = vi.fn()
  client.onSessionExpired(expired)
  await client.login('IT0021', 'x')
  await vi.waitFor(() => expect(client.roles).toHaveLength(1))
  s.calls.length = 0
  return { s, client, expired }
}

beforeEach(() => {
  localStorage.clear()
  sockets.mockClear()
})
afterEach(() => void expect(sockets).not.toHaveBeenCalled())

describe('只调 REST 的客户端（管理后台）', () => {
  it('登录、恢复会话都不建 WebSocket，状态是 online', async () => {
    const { client } = await signedIn()
    expect(client.state).toBe('online')
    const again = createClient({ clientVersion: '0.1.0', realtime: false, fetcher: server().fetcher, socketFactory: sockets })
    await expect(again.loadSession()).resolves.toBe('ok')
    expect(again.state).toBe('online')
  })

  it('令牌失效：刷新一次再重试；同时失败的几个请求只刷新一次', async () => {
    const { s, client, expired } = await signedIn()
    s.token = '别的'
    await expect(Promise.all([client.rest.post('/a', { x: 1 }), client.rest.get('/b')])).resolves.toEqual([{ path: '/a', body: '{"x":1}' }, { path: '/b' }])
    expect(s.calls.filter((c) => c === '/auth/refresh')).toHaveLength(1)
    expect([client.state, expired.mock.calls.length]).toEqual(['online', 0])
  })

  it('刷新被拒：清掉会话并通知，请求照样报 401；之后的请求不再刷新', async () => {
    const { s, client, expired } = await signedIn()
    s.token = '别的'
    s.refresh = 'rejected'
    await expect(client.rest.get('/a')).rejects.toMatchObject({ status: 401, code: 'unauthorized' })
    expect([client.state, client.user, expired.mock.calls.length]).toEqual(['anonymous', undefined, 1])
    await expect(client.rest.get('/a')).rejects.toMatchObject({ status: 401 })
    expect(s.calls.filter((c) => c === '/auth/refresh')).toHaveLength(1)
  })

  it('刷新时连不上服务器：保留会话；不是登录失效的 401 不刷新', async () => {
    const { s, client, expired } = await signedIn()
    await expect(client.rest.get('/denied')).rejects.toMatchObject({ code: 'wrong_password' })
    expect(s.calls).toEqual(['/denied'])
    s.token = '别的'
    s.refresh = 'down'
    await expect(client.rest.get('/a')).rejects.toMatchObject({ status: 401 })
    expect([client.state, expired.mock.calls.length]).toEqual(['online', 0])
    await client.logout()
  })

  it('同一浏览器换了人登录：不拿那个人的令牌重发，回登录页', async () => {
    const { s, client, expired } = await signedIn()
    s.token = '别的'
    s.me = 21
    await expect(client.rest.post('/a')).rejects.toMatchObject({ status: 401 })
    expect(s.calls.filter((c) => c === '/a')).toHaveLength(1)
    expect([client.state, expired.mock.calls.length]).toEqual(['anonymous', 1])
  })
})
