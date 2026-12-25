/** 本人的登录设备（docs/api/http/auth.md「GET /api/v1/auth/devices」起的三个接口）。 */
import type { AuthDeviceListResponse } from '@im/protocol'
import type { RestClient } from './rest'

export class DeviceApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 登录还有效的终端，本终端在最前；另有各类终端的上限和超出时的处理。 */
  list(): Promise<AuthDeviceListResponse> {
    return this.rest.get('/auth/devices')
  }

  /** 让自己的另一个终端下线；它已经下线时返回 not_found。 */
  logout(deviceId: string): Promise<void> {
    return this.rest.post(`/auth/devices/${encodeURIComponent(deviceId)}/logout`)
  }

  logoutOthers(): Promise<void> {
    return this.rest.post('/auth/logout-others')
  }
}
