/** 统一登录页的接口（docs/api/sso.md「统一登录页接口」），都不需要登录聊天。 */
import type { SSOAppBrief, SSOLoginResponse, SSORequestInfo } from '@im/protocol'
import type { RestClient } from './rest'

export class SsoApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 登录请求的状态和接入系统；过期或不存在时抛 sso_request_not_found。 */
  request(reqId: string): Promise<SSORequestInfo> {
    return this.rest.get(`/sso/requests/${encodeURIComponent(reqId)}`)
  }

  /** 只建立单点登录会话，不登录聊天；返回跳回接入系统的地址。 */
  login(reqId: string, username: string, password: string): Promise<SSOLoginResponse> {
    return this.rest.post('/sso/login', { req_id: reqId, username, password })
  }

  /** 接入系统的图标，不带令牌就能加载；没有时为 undefined。 */
  iconUrl(app: Pick<SSOAppBrief, 'icon_url'>): string | undefined {
    return app.icon_url ? this.rest.resolveUrl(app.icon_url) : undefined
  }
}
