/**
 * 假的连接层：按“方法 路径”登记响应、记下每次请求。
 * 用法：vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))
 * 这里不能引用业务代码：业务代码会引用 client，和上面的 mock 互相等待。
 */
export interface Call {
  method: string
  path: string
  data?: unknown
}

export const calls: Call[] = []
const routes = new Map<string, (data: never) => unknown>()

/** 登记一个接口的响应；处理函数收到请求体（GET、DELETE 是查询参数），可以抛 ApiError。 */
export function on<T = unknown>(route: string, handler: (data: T) => unknown): void {
  routes.set(route, handler)
}

async function send(method: string, path: string, data?: unknown): Promise<unknown> {
  calls.push({ method, path, data })
  const handler = routes.get(`${method} ${path}`)
  if (!handler) throw new Error(`测试没有准备 ${method} ${path}`)
  return handler(data as never)
}

/** 查询参数只能是一层，值是文字、数字、开关或它们的数组：多包一层时，真的连接层会发出“[object Object]”。 */
function flat(query?: unknown): unknown {
  for (const [k, v] of Object.entries(query ?? {})) if (typeof v === 'object' && v !== null && !Array.isArray(v)) throw new Error(`查询参数 ${k} 不能是对象`)
  return query
}

let onState: ((state: string) => void) | undefined
/** 会话失效：同连接层，状态马上变成未登录并通知（要先用 watchSession 接上）。 */
export function signOut(): void {
  fakeClient.state = 'anonymous'
  onState?.('anonymous')
}

export const fakeClient = {
  state: 'online',
  onStateChange: (cb: (state: string) => void) => ((onState = cb), () => (onState = undefined)),
  onWiped: () => () => undefined,
  logout: (): void => void calls.push({ method: 'LOGOUT', path: '' }),
  rest: {
    get: (path: string, query?: unknown) => send('GET', path, flat(query)),
    post: (path: string, body?: unknown) => send('POST', path, body),
    patch: (path: string, body?: unknown) => send('PATCH', path, body),
    put: (path: string, body?: unknown) => send('PUT', path, body),
    delete: (path: string, query?: unknown) => send('DELETE', path, flat(query)),
    request: (method: string, path: string, opts?: { body?: unknown }) => send(method, path, opts?.body),
  },
}

/** 某个接口的全部请求内容。 */
export const sent = (route: string): unknown[] => calls.filter((c) => `${c.method} ${c.path}` === route).map((c) => c.data)

export function resetClient(): void {
  fakeClient.state = 'online'
  calls.length = 0
  routes.clear()
}
