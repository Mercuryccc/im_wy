/** 应用内打开的链接（messages.md）：本服务器的文件库、公告地址在页面内打开，不另开窗口；其他地址照常。 */
import { parseAppLink } from '@im/core'
import { go as goNotices } from '../notices/route'
import { go } from './state'

/** 点了消息里的网址。按着 Ctrl、Shift 等键点的，按浏览器的习惯另开窗口。 */
export function openLink(e: MouseEvent, href: string): void {
  if (e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return
  const link = parseAppLink(href, location.origin)
  if (!link) return
  e.preventDefault()
  if (link.kind === 'notice') goNotices({ at: 'detail', id: link.noticeId })
  else go({ at: 'entry', spaceId: link.spaceId, entryId: link.entryId })
}
