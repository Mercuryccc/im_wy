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
  AuthRegistration,
  AuthRegisterStatusRequest,
  AuthRegisterUpdateRequest,
} from '@im/protocol'
import { RestClient, type FetchLike } from './rest'

// ApiError、FetchLike 定义在 rest.ts（全部接口组共用）；这里转出以保持原有导入路径
export { ApiError, type FetchLike } from './rest'

/** 账号接口：请求规则在 RestClient（其余接口组同样基于它）。 */
export class AuthApi {
  private readonly rest: RestClient

  constructor(options?: { base?: string; fetcher?: FetchLike; getToken?: () => string | undefined }) {
    this.rest = new RestClient({ base: options?.base ?? '/api/v1/auth', fetcher: options?.fetcher, getToken: options?.getToken })
  }

  login(req: AuthLoginRequest): Promise<AuthLoginResponse> {
    return this.rest.post('/login', req)
  }

  /** 浏览器端不传参（无请求体，刷新令牌在 Cookie 里）；桌面端带 refresh_token + device_id。 */
  refresh(req?: AuthRefreshRequest, signal?: AbortSignal): Promise<AuthRefreshResponse> {
    return this.rest.post('/refresh', req, { signal })
  }

  /** token 是要吊销的那次登录的访问令牌（本机退出后 getToken 已经取不到）。退出接口总会清掉 Cookie，keepCookie：只吊销这个令牌的会话。 */
  async logout(token: string, signal?: AbortSignal, keepCookie = false): Promise<void> {
    await this.rest.post('/logout', undefined, { headers: { Authorization: `Bearer ${token}` }, signal, noCookie: keepCookie })
  }

  /** token：查这个访问令牌是谁的；不给就用现在的。 */
  me(signal?: AbortSignal, token?: string): Promise<AuthMeResponse> {
    return this.rest.request('GET', '/me', { signal, ...(token ? { headers: { Authorization: `Bearer ${token}` } } : {}) })
  }

  changePassword(req: AuthChangePasswordRequest): Promise<void> {
    return this.rest.post('/password', req)
  }

  passwordPolicy(): Promise<AuthPasswordPolicy> {
    return this.rest.get('/password-policy')
  }

  registerDepartments(): Promise<AuthRegisterDeptListResponse> {
    return this.rest.get('/register/departments')
  }

  register(req: AuthRegisterRequest): Promise<AuthRegistration> {
    return this.rest.post('/register', req)
  }

  registerStatus(req: AuthRegisterStatusRequest): Promise<AuthRegistration> {
    return this.rest.post('/register/status', req)
  }

  registerUpdate(req: AuthRegisterUpdateRequest): Promise<AuthRegistration> {
    return this.rest.put('/register', req)
  }
}
