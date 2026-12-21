/**
 * REST 客户端与账号接口（连接层、登录与注册页交付项）。
 *
 * 行为以 docs/api/http/auth.md 与 docs/api/stub.md 为准：
 * - 失败响应统一 {"err": {code, msg, details}}，抛 ApiError；
 * - 浏览器端刷新令牌在 Cookie（im_rt），请求带 credentials: include；
 * - 桌面端刷新令牌在响应体，由调用方经 Store 加密保存（im-desktop-store）。
 */
import type {
  AuthChangePasswordRequest,
  AuthLoginRequest,
  AuthLoginResponse,
  AuthMeResponse,
  AuthPasswordPolicy,
  AuthRefreshRequest,
  AuthRefreshResponse,
  AuthRegisterDeptListResponse,
  AuthRegisterRequest,
  AuthRegisterUpdateRequest,
  AuthRegistration,
  AuthRegisterStatusRequest,
  ErrorBody,
} from '@im/protocol'

/** REST/WebSocket 失败的统一错误；客户端只按 code 判断，msg 可直接展示。 */
export class ApiError extends Error {
  readonly code: string
  readonly msg: string
  readonly details: Record<string, unknown>
  readonly status: number

  constructor(status: number, code: string, msg: string, details?: Record<string, unknown>) {
    super(msg)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.msg = msg
    this.details = details ?? {}
  }
}

export interface FetchLike {
  (input: string, init?: RequestInit): Promise<Response>
}

export class AuthApi {
  private base: string
  private fetcher: FetchLike
  private getToken: () => string | undefined

  constructor(options?: { base?: string; fetcher?: FetchLike; getToken?: () => string | undefined }) {
    this.base = options?.base ?? '/api/v1/auth'
    this.fetcher = options?.fetcher ?? ((input, init) => fetch(input, init))
    this.getToken = options?.getToken ?? (() => undefined)
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const token = this.getToken()
    const res = await this.fetcher(`${this.base}${path}`, {
      method,
      credentials: 'include',
      headers: {
        ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
    if (res.status === 204) return undefined as T
    const text = await res.text()
    const parsed: unknown = text ? JSON.parse(text) : undefined
    if (!res.ok) {
      const err = (parsed as ErrorBody | undefined)?.err
      throw new ApiError(res.status, err?.code ?? 'internal', err?.msg ?? `请求失败（${res.status}）`, err?.details)
    }
    return parsed as T
  }

  login(req: AuthLoginRequest): Promise<AuthLoginResponse> {
    return this.request('POST', '/login', req)
  }

  /** 浏览器端不传参（无请求体，刷新令牌在 Cookie 里）；桌面端带 refresh_token + device_id。 */
  refresh(req?: AuthRefreshRequest): Promise<AuthRefreshResponse> {
    return this.request('POST', '/refresh', req)
  }

  async logout(): Promise<void> {
    await this.request('POST', '/logout')
  }

  me(): Promise<AuthMeResponse> {
    return this.request('GET', '/me')
  }

  changePassword(req: AuthChangePasswordRequest): Promise<void> {
    return this.request('POST', '/password', req)
  }

  passwordPolicy(): Promise<AuthPasswordPolicy> {
    return this.request('GET', '/password-policy')
  }

  registerDepartments(): Promise<AuthRegisterDeptListResponse> {
    return this.request('GET', '/register/departments')
  }

  register(req: AuthRegisterRequest): Promise<AuthRegistration> {
    return this.request('POST', '/register', req)
  }

  registerStatus(req: AuthRegisterStatusRequest): Promise<AuthRegistration> {
    return this.request('POST', '/register/status', req)
  }

  registerUpdate(req: AuthRegisterUpdateRequest): Promise<AuthRegistration> {
    return this.request('PUT', '/register', req)
  }
}
