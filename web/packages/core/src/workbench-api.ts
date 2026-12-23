/** 工作台接口（docs/api/http/workbench.md）：“我的应用”和打开接入系统用的一次性登录码。 */
import type { WorkbenchApp, WorkbenchAppsResponse, WorkbenchLoginCodeResponse } from '@im/protocol'
import type { RestClient } from './rest'

export class WorkbenchApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 自带功能（固定顺序）和本人有权登录的接入系统。 */
  apps(): Promise<WorkbenchAppsResponse> {
    return this.rest.get('/workbench/apps')
  }

  /** 换一次性登录码；拿到后立即打开 open_url，不保存、不记日志。 */
  loginCode(appId: number, signal?: AbortSignal): Promise<WorkbenchLoginCodeResponse> {
    return this.rest.post(`/workbench/apps/${appId}/login-code`, undefined, { signal })
  }

  /** 接入系统的图标：本服务器上的路径，不带令牌就能加载；没有登记图标时为 undefined。 */
  iconUrl(app: Pick<WorkbenchApp, 'icon_url'>): string | undefined {
    return app.icon_url ? this.rest.resolveUrl(app.icon_url) : undefined
  }
}
