/** 统一登录页的接口（docs/api/sso.md「统一登录页接口」），都不需要登录聊天。 */
import type { SSOAppBrief, SSOLoginResponse, SSORequestInfo } from '@im/protocol'
import type { RestClient } from './rest'

export class SsoApi {
  private readonly rest: RestClient
  private readonly beforeLogin: (work: () => Promise<void>) => Promise<void>

  /** beforeLogin：先补上聊天没完成的退出，再和其他会换 Cookie 的请求排队执行 work。 */
  constructor(rest: RestClient, beforeLogin: (work: () => Promise<void>) => Promise<void>) {
    this.rest = rest
    this.beforeLogin = beforeLogin
  }

  /** 登录请求的状态和接入系统；过期或不存在时抛 sso_request_not_found。 */
  request(reqId: string): Promise<SSORequestInfo> {
    return this.rest.get(`/sso/requests/${encodeURIComponent(reqId)}`)
  }

  /** 只建立单点登录会话，不登录聊天；返回跳回接入系统的地址。 */
  async login(reqId: string, username: string, password: string): Promise<SSOLoginResponse> {
    let res!: SSOLoginResponse
    await this.beforeLogin(async () => {
      res = await this.rest.post('/sso/login', { req_id: reqId, username, password })
    })
    return res
  }

  /** 接入系统的图标，不带令牌就能加载；没有时为 undefined。 */
  iconUrl(app: Pick<SSOAppBrief, 'icon_url'>): string | undefined {
    return app.icon_url ? this.rest.resolveUrl(app.icon_url) : undefined
  }
}
