/** 测试用 fetch 桩：按路径返回固定响应，默认登录成功响应。 */
import type { AuthLoginResponse } from '@im/protocol'

export function loginOkBody(overrides?: Partial<AuthLoginResponse>): AuthLoginResponse {
  return {
    access_token: 'at_test',
    access_expires_in: 7200,
    refresh_token: 'rt_test',
    refresh_expires_in: 2592000,
    device_id: 'dv_test',
    must_change_password: false,
    user: { id: 9, username: 'IT0021', display_name: '王强' },
    ...overrides,
  }
}

export function mockFetch(
  routes: Record<string, unknown | { status: number; body: unknown }>,
): typeof fetch {
  return async (input: string | URL | Request) => {
    const path = new URL(String(input), 'http://x').pathname
    const route = routes[path]
    if (route === undefined) throw new Error('unexpected path: ' + path)
    if (typeof route === 'object' && route !== null && 'status' in route) {
      const r = route as { status: number; body: unknown }
      return new Response(JSON.stringify(r.body), { status: r.status })
    }
    return Response.json(route as unknown)
  }
}
