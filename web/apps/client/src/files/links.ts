/** 应用内打开的链接（messages.md）：本服务器的文件库地址在文件库页打开，不另开窗口；其他地址照常。 */
import { parseAppLink } from '@im/core'
import { go } from './state'

/** 点了消息里的网址。按着 Ctrl、Shift 等键点的，按浏览器的习惯另开窗口。 */
export function openLink(e: MouseEvent, href: string): void {
  if (e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return
  const link = parseAppLink(href, location.origin)
  if (link?.kind !== 'space') return
  e.preventDefault()
  go({ at: 'entry', spaceId: link.spaceId, entryId: link.entryId })
}
