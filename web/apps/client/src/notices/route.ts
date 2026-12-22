/**
 * 公告页在地址栏里的位置（`#/notices/` 后面的部分，存在 session 的 noticesPath 里）：
 * 空 = 我收到的，`unread` = 未读，`published` = 我发布的，`drafts` = 草稿，`88` = 公告详情，
 * `compose` = 发布公告，`compose/15` = 接着写草稿 15。
 */
import { computed } from 'vue'
import { noticesPath, view } from '../im/session'

export type NoticeTab = 'all' | 'unread' | 'published' | 'drafts'
export type NoticesRoute = { at: 'list'; tab: NoticeTab } | { at: 'detail'; id: number } | { at: 'compose'; draftId: number }

const idOf = (s: string | undefined): number => (s && /^[1-9]\d{0,15}$/.test(s) ? Number(s) : 0)

export function parseNoticesPath(path: string): NoticesRoute {
  const [first = '', second] = path.split('/')
  if (first === 'compose') return { at: 'compose', draftId: idOf(second) }
  if (idOf(first)) return { at: 'detail', id: idOf(first) }
  return { at: 'list', tab: first === 'unread' || first === 'published' || first === 'drafts' ? first : 'all' }
}

export function noticesPathOf(r: NoticesRoute): string {
  if (r.at === 'detail') return String(r.id)
  if (r.at === 'compose') return r.draftId ? `compose/${r.draftId}` : 'compose'
  return r.tab === 'all' ? '' : r.tab
}

export const route = computed<NoticesRoute>(() => parseNoticesPath(noticesPath.value))

export function go(to: NoticesRoute): void {
  noticesPath.value = noticesPathOf(to)
  view.value = 'notices'
}
