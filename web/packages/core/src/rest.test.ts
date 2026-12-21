import { describe, expect, it } from 'vitest'
import { ConvApi } from './conv-api'
import { OrgApi } from './org-api'
import { ApiError, RestClient, type FetchLike } from './rest'

/** 记录请求并按“方法 路径”返回的 fetch 桩；路由可以是函数（每次调用新建 Response）。 */
function recorder(routes: Record<string, unknown | (() => Response)> = {}) {
  const calls: Array<{ method: string; path: string; query: string; body: unknown; headers: Record<string, string> }> = []
  const fetcher: FetchLike = async (input, init) => {
    const url = new URL(String(input), 'http://x')
    calls.push({
      method: init?.method ?? 'GET',
      path: url.pathname,
      query: url.search,
      body: typeof init?.body === 'string' ? JSON.parse(init.body) : init?.body,
      headers: (init?.headers ?? {}) as Record<string, string>,
    })
    const route = routes[`${init?.method ?? 'GET'} ${url.pathname}`]
    if (route === undefined) throw new Error(`unexpected ${init?.method} ${url.pathname}`)
    if (typeof route === 'function') return route()
    if (route instanceof Response) return route
    return Response.json(route)
  }
  return { calls, fetcher }
}

describe('RestClient', () => {
  it('查询参数里的数组用逗号连接，空值不出现；失败响应抛 ApiError', async () => {
    const notFound = () => Response.json({ err: { code: 'not_found', msg: '会话不存在', details: { a: 1 } } }, { status: 404 })
    const { calls, fetcher } = recorder({
      'GET /api/v1/org/presence': { items: [] },
      'GET /api/v1/missing': notFound,
    })
    const rest = new RestClient({ fetcher, getToken: () => 'at_x' })
    await rest.get('/org/presence', { user_ids: [12, 21], since: undefined, empty: [] })
    expect(calls[0]?.query).toBe('?user_ids=12%2C21')
    expect(calls[0]?.headers.Authorization).toBe('Bearer at_x')
    await expect(rest.get('/missing')).rejects.toMatchObject({ code: 'not_found', msg: '会话不存在', details: { a: 1 }, status: 404 })
    await expect(rest.get('/missing')).rejects.toBeInstanceOf(ApiError)
  })

  it('JSON 请求体带 Content-Type，二进制请求体（头像）用调用方给的类型；204 返回 undefined', async () => {
    const noContent = () => new Response(null, { status: 204 })
    const { calls, fetcher } = recorder({
      'PATCH /api/v1/convs/1/settings': { pinned: true, muted: false, hidden_seq: 0 },
      'PUT /api/v1/org/me/avatar': { avatar_ver: 4 },
      'DELETE /api/v1/convs/1/members/2': noContent,
    })
    const rest = new RestClient({ fetcher })
    await rest.patch('/convs/1/settings', { pinned: true })
    expect(calls[0]?.headers['Content-Type']).toBe('application/json')
    expect(calls[0]?.body).toEqual({ pinned: true })
    const png = new Blob([new Uint8Array([137, 80])], { type: 'image/png' })
    await rest.put('/org/me/avatar', png, { headers: { 'Content-Type': 'image/png' } })
    expect(calls[1]?.body).toBe(png)
    expect(calls[1]?.headers['Content-Type']).toBe('image/png')
    await expect(rest.delete('/convs/1/members/2')).resolves.toBeUndefined()
  })
})

describe('ConvApi / OrgApi', () => {
  it('会话接口的路径与方法照 convs.md', async () => {
    const conv = { id: 2048, type: 'direct' }
    const { calls, fetcher } = recorder({
      'POST /api/v1/convs/direct': conv,
      'POST /api/v1/convs/self': conv,
      'POST /api/v1/convs/groups': conv,
      'GET /api/v1/convs/1024/members': { items: [] },
      'GET /api/v1/convs/1024/messages': { items: [], has_more: false },
      'GET /api/v1/convs/1024/reads': { items: [] },
      'PATCH /api/v1/convs/1024/settings': { pinned: false, muted: true, hidden_seq: 0 },
      'PUT /api/v1/convs/1024/admins/17': new Response(null, { status: 204 }),
      'DELETE /api/v1/convs/1024/members/31': new Response(null, { status: 204 }),
      'POST /api/v1/convs/1024/messages/m1/remind': { user_ids: [], online_count: 0 },
    })
    const api = new ConvApi(new RestClient({ fetcher }))
    await api.direct({ user_id: 17 })
    await api.selfConv()
    await api.createGroup({ name: '评审', user_ids: [12, 21] })
    await api.members(1024)
    await api.history(1024, { before_seq: 356, limit: 50 })
    await api.history(1024, { msg_ids: ['a', 'b'] })
    await api.reads(1024)
    await api.settings(1024, { muted: true })
    await api.setAdmin(1024, 17)
    await api.removeMember(1024, 31)
    await api.remind(1024, 'm1')
    expect(calls.map((c) => `${c.method} ${c.path}${c.query}`)).toEqual([
      'POST /api/v1/convs/direct',
      'POST /api/v1/convs/self',
      'POST /api/v1/convs/groups',
      'GET /api/v1/convs/1024/members',
      'GET /api/v1/convs/1024/messages?before_seq=356&limit=50',
      'GET /api/v1/convs/1024/messages?msg_ids=a%2Cb',
      'GET /api/v1/convs/1024/reads',
      'PATCH /api/v1/convs/1024/settings',
      'PUT /api/v1/convs/1024/admins/17',
      'DELETE /api/v1/convs/1024/members/31',
      'POST /api/v1/convs/1024/messages/m1/remind',
    ])
    expect(calls[7]?.body).toEqual({ muted: true })
  })

  it('在线状态一次最多查 500 个，分段请求后合并', async () => {
    const { calls, fetcher } = recorder({
      'GET /api/v1/org/presence': { items: [{ user_id: 1, status: 'online' }] },
    })
    const api = new OrgApi(new RestClient({ fetcher }))
    const items = await api.presence(Array.from({ length: 1201 }, (_, i) => i + 1))
    expect(calls).toHaveLength(3)
    expect(items).toHaveLength(3)
    expect(calls[2]?.query.match(/user_ids=([^&]*)/)![1]!.split('%2C')).toHaveLength(201)
  })
})
