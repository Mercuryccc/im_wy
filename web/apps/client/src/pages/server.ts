// 登录前要用的服务器地址：浏览器端就是当前页面的来源；桌面端页面的来源不是服务器，只认连接层里配置的地址。
import type { ImClient } from '@im/core'
import { isDesktop } from '../desktop/bridge'

export function serverUrlOf(client: ImClient, path: string): string {
  return new URL(client.rest.resolveUrl(path), location.href).href
}

/** 当前实际连接的服务器（带端口）；桌面端还没有配置服务器地址时返回空，界面上不写名字。 */
export function serverHost(client: ImClient): string {
  if (isDesktop() && client.rest.resolveUrl('/') === '/') return ''
  return new URL(serverUrlOf(client, '/')).host
}
