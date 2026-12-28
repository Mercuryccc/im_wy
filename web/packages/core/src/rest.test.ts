import { describe, expect, it } from 'vitest'
import { ConvApi } from './conv-api'
import { FileApi } from './file-api'
import { OrgApi } from './org-api'
import { ApiError, IncompleteError, RestClient, type FetchLike } from './rest'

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

  it('接口响应不走浏览器缓存；头像等二进制资源按服务端的缓存头', async () => {
    const seen: Array<RequestCache | undefined> = []
    const rest = new RestClient({
      fetcher: async (_, init) => {
        seen.push(init?.cache)
        return Response.json({})
      },
    })
    await rest.get('/notices/86')
    await rest.blob('/users/9/avatar')
    expect(seen).toEqual(['no-store', undefined])
  })

  it('按段取内容：带 Range 和令牌，读出总大小；服务端给了整个内容、读不到总大小时说明', async () => {
    const seen: RequestInit[] = []
    const answers = [
      new Response('cdef', { status: 206, headers: { 'Content-Range': 'bytes 2-5/900' } }),
      new Response('abcdef'),
      new Response('cdef', { status: 206 }),
      Response.json({ err: { code: 'file_gone', msg: '' } }, { status: 410 }),
    ]
    const rest = new RestClient({
      getToken: () => 'at_x',
      fetcher: async (_, init) => {
        seen.push(init!)
        return answers.shift()!
      },
    })
    const part = await rest.range('/files/1/preview/content', 2, 6)
    expect(seen[0]?.headers).toEqual({ Authorization: 'Bearer at_x', Range: 'bytes=2-5' })
    expect(seen[0]?.cache).toBe('no-store')
    expect([new TextDecoder().decode(part.data), part.total, part.whole]).toEqual(['cdef', 900, false])
    expect(await rest.range('/x', 2, 6)).toMatchObject({ total: 6, whole: true })
    expect(await rest.range('/x', 2, 6)).toMatchObject({ total: undefined, whole: false })
    await expect(rest.range('/x', 2, 6)).rejects.toMatchObject({ code: 'file_gone', status: 410 })
  })

  it('断点续传取一段：带令牌、Range 和 If-Range；内容变了返回空且不读整个文件，没收全按断网报错', async () => {
    const seen: Array<[string, RequestInit]> = []
    let canceled = 0
    const whole = () => new Response(new ReadableStream({ pull: (c) => c.enqueue(new Uint8Array(1)), cancel: () => void canceled++ }))
    const answers = [
      Response.json({ err: { code: 'unauthorized', msg: '' } }, { status: 401 }),
      new Response('cdef', { status: 206 }),
      whole(),
      Response.json({ err: { code: 'range_not_satisfiable', msg: '' } }, { status: 416 }),
      new Response('cd', { status: 206 }),
      new Response(new ReadableStream({ start: (c) => c.error(new TypeError('network error')) }), { status: 206 }),
      Response.json({ err: { code: 'file_gone', msg: '文件已撤回' } }, { status: 410 }),
    ]
    let token = 'at_old'
    const rest = new RestClient({
      fetcher: async (url, init) => {
        seen.push([String(url), init!])
        return answers.shift()!
      },
      getToken: () => token,
      onUnauthorized: async () => !!(token = 'at_new'),
    })
    const part = () => new FileApi(rest).downloadPart(7, 2, 6, 'abc')
    expect(new TextDecoder().decode(await part())).toBe('cdef') // 登录过期：刷新后接着取同一段
    expect(seen[1]![0]).toBe('/api/v1/files/7/download')
    expect(seen[1]![1].headers).toEqual({ Authorization: 'Bearer at_new', Range: 'bytes=2-5', 'If-Range': '"abc"' })
    expect(seen[1]![1].cache).toBe('no-store')
    expect(await part()).toBeUndefined()
    expect(canceled).toBe(1)
    expect(await part()).toBeUndefined()
    for (let n = 0; n < 2; n++) await expect(part()).rejects.toBeInstanceOf(IncompleteError) // 少给了；断在中间
    await expect(part()).rejects.toMatchObject({ code: 'file_gone', status: 410 })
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

  it('代理返回 HTML 错误页时按 internal 抛 ApiError（不是 JSON 解析错误）', async () => {
    const { fetcher } = recorder({
      'GET /api/v1/files/policy': () => new Response('<html>502 Bad Gateway</html>', { status: 502 }),
      'GET /api/v1/files/1/thumbnail': () => new Response('<html>504</html>', { status: 504 }),
    })
    const api = new FileApi(new RestClient({ fetcher }))
    await expect(api.policy()).rejects.toMatchObject({ status: 502, code: 'internal' })
    await expect(api.thumbnail(1)).rejects.toMatchObject({ status: 504, code: 'internal' })
  })

  it('分块上传：请求体是原始字节，带 X-Chunk-SHA256，不是 JSON', async () => {
    const { calls, fetcher } = recorder({
      'PUT /api/v1/files/uploads/up_1/chunks/3': { index: 3, received_count: 4, chunk_count: 9 },
      'POST /api/v1/files/uploads/up_1/complete': { upload_id: 'up_1', status: 'completed' },
      'DELETE /api/v1/files/uploads/up_1': () => new Response(null, { status: 204 }),
      'POST /api/v1/stickers': { id: 501 },
      'PUT /api/v1/stickers/order': () => new Response(null, { status: 204 }),
    })
    const api = new FileApi(new RestClient({ fetcher, getToken: () => 'at_x' }))
    const body = new Uint8Array([1, 2, 3]).buffer
    await api.putChunk('up_1', 3, body, 'ab'.repeat(32))
    await api.complete('up_1')
    await api.cancelUpload('up_1')
    await api.addSticker(90211)
    await api.orderStickers([502, 501])
    expect(calls[0]?.body).toBe(body)
    expect(calls[0]?.headers).toEqual({ 'Content-Type': 'application/octet-stream', 'X-Chunk-SHA256': 'ab'.repeat(32), Authorization: 'Bearer at_x' })
    expect(calls[1]?.body).toBeUndefined()
    expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([
      'PUT /api/v1/files/uploads/up_1/chunks/3',
      'POST /api/v1/files/uploads/up_1/complete',
      'DELETE /api/v1/files/uploads/up_1',
      'POST /api/v1/stickers',
      'PUT /api/v1/stickers/order',
    ])
    expect(calls[3]?.body).toEqual({ file_id: 90211 })
    expect(calls[4]?.body).toEqual({ ids: [502, 501] })
  })
})
