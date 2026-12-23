/**
 * 客户端版本低于最低版本时的处理（docs/api/http/client.md「最低版本」）。
 * - 浏览器端：刷新页面载入新版本，5 分钟内最多自动刷新一次，仍然过低就停下来提示；
 * - 桌面端：应由更新器立即升级；更新器随「安装包、自动更新与下载页」接入，在那之前按“下载失败”处理，给出安装包地址。
 */
import { shallowRef } from 'vue'
import type { UpgradeInfo } from '@im/core'
import { im } from '../client'
import { isDesktop } from '../desktop/bridge'

const KEY = 'im.upgrade_reload'
const RELOAD_GAP_MS = 5 * 60_000

/** 服务端要求升级时给的版本信息；没有要求时为空。 */
export const upgradeInfo = shallowRef<UpgradeInfo>()

/** 距上次自动刷新满 5 分钟就记下时间并返回 true；记不下来时返回 false，免得反复刷新。 */
export function mayReload(now = Date.now()): boolean {
  try {
    const last = Number(sessionStorage.getItem(KEY) ?? Number.NaN)
    if (Math.abs(now - last) < RELOAD_GAP_MS) return false
    sessionStorage.setItem(KEY, String(now))
    return true
  } catch {
    return false
  }
}

export function onUpgradeRequired(info: UpgradeInfo, reload = () => location.reload()): void {
  upgradeInfo.value = info
  if (!isDesktop() && mayReload()) reload()
}

im.onUpgradeRequired((info) => onUpgradeRequired(info))
