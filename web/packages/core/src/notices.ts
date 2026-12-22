/** 公告的显示规则（docs/api/http/notices.md，原型 NoticeDetail）。 */
import type { NoticeDeptUnread, NoticeStats } from '@im/protocol'
import { ApiError } from './rest'

/** 范围标签：全员、部门、指定人员。 */
export function noticeScopeLabel(kind: string): string {
  return kind === 'all' ? '全员' : kind === 'depts' ? '部门' : '指定人员'
}

/** 接收人看到的发布范围：“全单位 186 人”；部门和人员只给人数。 */
export function noticeScopeText(kind: string, count: number): string {
  return kind === 'all' ? `全单位 ${count} 人` : `${noticeScopeLabel(kind)} ${count} 人`
}

/** 已读、未读的百分比：四舍五入后加起来总是 100；有人读过或没读过时不显示成 0%。 */
export function readPercent(stats: Pick<NoticeStats, 'read_count' | 'recipient_count'>): { read: number; unread: number } {
  const { read_count: read, recipient_count: total } = stats
  if (!total) return { read: 0, unread: 0 }
  const raw = Math.round((read / total) * 100)
  const value = read === 0 ? 0 : read === total ? 100 : Math.min(99, Math.max(1, raw))
  return { read: value, unread: 100 - value }
}

/** 未读汇总的一行：人不多时列全，多了写“……等 14 人”。 */
export function unreadNames(row: Pick<NoticeDeptUnread, 'count' | 'users'>): string {
  const names = row.users.map((u) => u.display_name).join('、')
  return row.count > row.users.length ? `${names} 等 ${row.count} 人` : names
}

const REMIND_GAP_MS = 3_600_000

/** 还能不能提醒：1 小时内提醒过的返回下次可以提醒的时间。 */
export function nextRemindAt(lastRemindedAt: string | null | undefined, now = Date.now()): number | undefined {
  const at = lastRemindedAt ? Date.parse(lastRemindedAt) + REMIND_GAP_MS : NaN
  return at > now ? at : undefined
}

/** 公告已经看不到了：撤回，或不在范围里。 */
export function isNoticeGone(e: unknown): boolean {
  return e instanceof ApiError && (e.code === 'notice_recalled' || e.code === 'not_found')
}

export function noticeErrorText(e: unknown, fallback = '操作失败，请重试'): string {
  if (!(e instanceof ApiError)) return e instanceof TypeError ? '网络连接失败，请稍后重试' : fallback
  switch (e.code) {
    case 'notice_recalled':
      return '这条公告已撤回'
    case 'not_found':
      return '无权访问，或内容已删除'
    case 'notice_scope_not_allowed':
      return '发布范围超出了你能发布的部门'
    case 'forbidden':
      return '你不能发布公告'
    case 'rate_limited':
      return '操作太频繁，请稍后再试'
    default:
      return e.msg || fallback
  }
}
