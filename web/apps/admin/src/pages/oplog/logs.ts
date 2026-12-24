/** 操作日志页用到的说法，和把筛选条件换成查询参数。 */
import type { AuditLogQuery, UserRef } from '@im/protocol'

/** 身份（原型“角色”列）。 */
export const ROLES: Record<string, string> = { sysadmin: '系统管理员', dept_admin: '部门管理员', user: '用户', app: '应用', system: '自动任务', ops: '运维' }
/** 这几种身份不是人：不能按人查，头像用图标。 */
export const NOT_PEOPLE = { app: 'apps', system: 'sliders', ops: 'server' } as const
export const isPeople = (role: string): boolean => !(role in NOT_PEOPLE)

export interface LogFilter {
  people: UserRef[]
  role: string
  /** 动作名；以点结尾的是一个模块的全部动作。 */
  action: string
  days: [Date, Date] | null
  q: string
  ip: string
}
export const blank = (): LogFilter => ({ people: [], role: '', action: '', days: null, q: '', ip: '' })

/** 时间按本机的整天算，结束的那天也包括在内（接口的 to 不含终点）。 */
export function toQuery(f: LogFilter): AuditLogQuery {
  const [from, end] = f.days ?? []
  const whole = f.action.endsWith('.')
  return {
    actor_id: f.people[0]?.id,
    actor_role: f.role || undefined,
    action: whole ? undefined : f.action || undefined,
    action_prefix: whole ? f.action : undefined,
    q: f.q.trim() || undefined,
    ip: f.ip.trim() || undefined,
    from: from?.toISOString(),
    to: end && new Date(end.getFullYear(), end.getMonth(), end.getDate() + 1).toISOString(),
  }
}

const given = (q: AuditLogQuery): string[] => Object.entries(q).flatMap(([key, value]) => (value === undefined ? [] : [key]))
export const filtered = (q: AuditLogQuery): boolean => given(q).length > 0
/** 只填了关键词：服务端只查最近 30 天，要告诉查的人。 */
export const onlyRecent = (q: AuditLogQuery): boolean => given(q).join() === 'q'
