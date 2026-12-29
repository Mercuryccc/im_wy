/** 应用内打开的链接（messages.md）：本服务器的文件库、公告地址在页面内打开，不另开窗口；其他地址按外部链接打开。 */
import { parseAppLink } from '@im/core'
import { isDesktop } from '../desktop/bridge'
import { onExternalClick, serverUrl } from '../desktop/external'
import { blockedOffline, needsServer } from '../im/direct'
import { go as goNotices, type NoticesRoute } from '../notices/route'
import type { FilesRoute } from './route'
import { go } from './state'

/** 从别的页面去公告、文件库：降级时都不能用，说明原因，留在当前页。 */
export function openNotices(route: NoticesRoute): void {
  if (!blockedOffline(needsServer('公告'))) goNotices(route)
}

export function openFiles(route: FilesRoute): void {
  if (!blockedOffline(needsServer('文件库'))) go(route)
}

/**
 * 点了消息、公告里的网址（click 和 auxclick 都接到这里）。
 * 用中键或按着 Ctrl、Shift 等键点的，浏览器端按浏览器的习惯另开窗口；桌面端没有别的窗口，仍在应用内打开。
 */
export function openLink(e: MouseEvent, href: string): void {
  if (e.button > 1) return
  const apart = e.button === 1 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey
  const link = !apart || isDesktop() ? parseAppLink(href, serverUrl('/')) : undefined
  if (!link) return onExternalClick(e, href)
  e.preventDefault()
  if (link.kind === 'notice') openNotices({ at: 'detail', id: link.noticeId })
  else openFiles({ at: 'entry', spaceId: link.spaceId, entryId: link.entryId })
}
