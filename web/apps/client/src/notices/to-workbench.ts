/** 公告路径里的“工作台”。im/direct 一引入就开始听连接状态，所以不放进只管地址的 route.ts。 */
import { blockedOffline, needsServer } from '../im/direct'
import { view } from '../im/session'

/** 服务器连不上时和导航栏一样，说明原因、不跳过去。 */
export function toWorkbench(): void {
  if (!blockedOffline(needsServer('工作台'))) view.value = 'workbench'
}
