import { afterEach, beforeEach, expect, it, vi } from 'vitest'

/** 同一浏览器：一个会话，只有最近换到的访问令牌有效。 */
const s = { n: 0, calls: [] as string[] }
const denied = () => Response.json({ err: { code: 'unauthorized', msg: '登录已失效，请重新登录' } }, { status: 401 })
async function server(input: string, init?: RequestInit): Promise<Response> {
  const path = input.replace('/api/v1', '')
  s.calls.push(path)
  if (path === '/auth/refresh') return Response.json({ access_token: `at_${(s.n += 1)}`, access_expires_in: 7200, refresh_expires_in: 2592000 })
  if ((init?.headers as Record<string, string>).Authorization !== `Bearer at_${s.n}`) return denied()
  if (path === '/auth/me') return Response.json({ id: 9, username: 'IT0021', display_name: '王强', must_change_password: false, roles: [{ role: 'sysadmin' }] })
  return new Response('xlsx', { headers: { 'Content-Disposition': 'attachment; filename="a.xlsx"' } })
}

/** 假的广播通道：不发给自己。 */
class FakeChannel {
  static all: FakeChannel[] = []
  onmessage?: (e: { data: unknown }) => void
  constructor() {
    FakeChannel.all.push(this)
  }
  postMessage(data: unknown): void {
    for (const c of FakeChannel.all) if (c !== this) setTimeout(() => c.onmessage?.({ data }), 1)
  }
}

/** 打开一个后台页面：各有自己的连接层和登录状态。 */
async function tab() {
  vi.resetModules()
  const { createPinia } = await import('pinia')
  const { useAuthStore } = await import('../../auth')
  return { auth: useAuthStore(createPinia()), http: await import('../../api/http') }
}

beforeEach(() => {
  localStorage.clear()
  Object.assign(s, { n: 0, calls: [] })
  FakeChannel.all = []
  let tail: Promise<unknown> = Promise.resolve()
  let held = 0
  vi.stubGlobal('navigator', {
    locks: {
      request: (_: string, a: unknown, b?: (lock: unknown) => Promise<unknown>) => {
        const fn = b ?? (a as (lock: unknown) => Promise<unknown>)
        if (b && held) return fn(null)
        held += 1
        const run = () => fn({}).finally(() => (held -= 1))
        return (tail = tail.then(run, run))
      },
    },
  })
  vi.stubGlobal('BroadcastChannel', FakeChannel)
  vi.stubGlobal('fetch', server)
})
afterEach(() => void vi.unstubAllGlobals())

it('两个后台页几乎同时打开，前一页的令牌刚换好就被后一页换掉：都是已登录', async () => {
  const [a, b] = [await tab(), await tab()]
  await Promise.all([a.auth.loadSession(), b.auth.loadSession()])
  console.log(s.calls.join(), s.n)
  expect(s.calls.slice(0, 3)).toEqual(['/auth/refresh', '/auth/me', '/auth/refresh']) // 前一页还没用上，令牌就换了
  expect([a.auth.identity?.username, b.auth.identity?.username]).toEqual(['IT0021', 'IT0021'])
})

it('下载遇到 401：换上新令牌重试后拿到文件', async () => {
  const { auth, http } = await tab()
  await auth.loadSession()
  s.n += 1 // 别的标签页换了令牌
  s.calls.length = 0
  const file = await http.fetchFile('POST', '/admin/users/export', { user_ids: [1] })
  expect([file.name, await file.blob.text()]).toEqual(['a.xlsx', 'xlsx'])
  expect(s.calls).toEqual(['/admin/users/export', '/auth/refresh', '/auth/me', '/admin/users/export'])
})
