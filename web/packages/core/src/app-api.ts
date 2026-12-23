/** 应用、机器人的名称和图标（docs/api/http/apps.md「普通用户用」）。 */
import type { OpenAppProfile, OpenLookupResponse } from '@im/protocol'
import type { RestClient } from './rest'

/** 一次最多各查几个。 */
const LOOKUP_MAX = 100

export class AppApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 按 ID 批量查；不存在、无权查看的不返回。超过 100 个时分几次查。 */
  async lookup(appIds: number[], robotIds: number[]): Promise<OpenLookupResponse> {
    const out: OpenLookupResponse = { apps: [], robots: [] }
    for (let i = 0; i < Math.max(appIds.length, robotIds.length); i += LOOKUP_MAX) {
      // 参数是重复写的（app_ids=5&app_ids=7），不是逗号连接
      const page = (key: string, ids: number[]) => ids.slice(i, i + LOOKUP_MAX).map((id) => `${key}=${id}`)
      const res = await this.rest.get<OpenLookupResponse>(`/apps/lookup?${[...page('app_ids', appIds), ...page('robot_ids', robotIds)].join('&')}`)
      out.apps.push(...(res.apps ?? []))
      out.robots.push(...(res.robots ?? []))
    }
    return out
  }

  /** 图标：本服务器上的路径，不带令牌就能加载；没有时为 undefined。 */
  iconUrl(app: Pick<OpenAppProfile, 'icon_url'> | undefined): string | undefined {
    return app?.icon_url ? this.rest.resolveUrl(app.icon_url) : undefined
  }
}
