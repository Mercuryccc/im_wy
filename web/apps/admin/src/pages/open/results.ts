import type { SSOLoginRecord } from '@im/protocol'

/** 开放接口调用、单点登录没有成功的原因：接口给的代码在页面上怎么写（docs/api/open.md、http/apps.md「最近登录」）。 */
const REASONS: Record<string, string> = {
  invalid_request: '请求内容不对',
  invalid_credentials: 'AppID 或 Secret 不对',
  unauthorized: '访问令牌无效或过期',
  app_disabled: '应用已停用',
  app_unavailable: '应用已停用',
  ip_not_allowed: '来源 IP 不在允许的范围',
  scope_required: '缺少需要的权限',
  receiver_not_allowed: '不能发给这个人或这个群',
  recall_expired: '超过撤回时限',
  message_recalled: '消息已撤回',
  not_found: '要操作的内容不存在',
  payload_too_large: '请求内容太大',
  file_too_large: '文件太大',
  file_type_not_allowed: '不允许的文件类型',
  rate_limited: '请求过于频繁',
  receiver_rate_limited: '给同一个人或同一个群发得太多',
  internal: '服务器内部错误',
  wrong_password: '密码错误',
  account_locked: '账号已锁定',
  account_disabled: '账号已停用',
  out_of_scope: '不在可登录范围',
  wrong_account: '不是接入系统指定的账号',
  registration_pending: '注册申请还没有审核',
  registration_rejected: '注册申请没有通过',
  password_change_required: '还没有修改初始密码',
  notify_retrying: '通知失败，重试中',
  notify_failed: '通知失败',
}
export const reasonText = (code: string): string => REASONS[code] ?? code

/** 调用记录的结果怎么显示。 */
export function callResult(result: string): { kind: 'ok' | 'warn' | 'bad'; text: string } {
  if (result === 'success') return { kind: 'ok', text: '成功' }
  if (result === 'retrying') return { kind: 'warn', text: '失败，重试中' }
  return { kind: 'bad', text: result === 'rejected' ? '已拒绝' : '失败' }
}

/** 登录记录：登录方式、人员、在哪个系统做了什么、结果。工号不存在的只有输入的工号。 */
export const METHODS: Record<string, string> = { password: '输入密码', session: '已有会话', workbench: '工作台免密' }
export const loginName = (r: SSOLoginRecord): string => r.user?.display_name ?? r.username
export function loginText({ app, event, protocol }: SSOLoginRecord): string {
  const what = event === 'login' ? (protocol ?? '').toUpperCase() : event === 'logout_notify' ? '单点退出通知' : '单点退出'
  return [app?.name, what].filter(Boolean).join(' · ')
}
export function loginResult(result: string): { kind: 'ok' | 'warn' | 'bad'; text: string } {
  if (result === 'success') return { kind: 'ok', text: '成功' }
  return { kind: result === 'notify_retrying' ? 'warn' : 'bad', text: reasonText(result) }
}

/** 记录按哪几天查，从当天零点算起；ago 是从几天前开始，till 是到几天前为止（不写就是到现在）。 */
export const PERIODS = [
  { key: 'today', label: '今天', ago: 0 },
  { key: 'yesterday', label: '昨天', ago: 1, till: 0 },
  { key: 'week', label: '最近 7 天', ago: 6 },
  { key: 'month', label: '最近 30 天', ago: 29 },
  { key: 'all', label: '最近 90 天', ago: 89 },
]
export type Period = (typeof PERIODS)[number]
export function rangeOf({ ago, till }: Period, now = new Date()): { from: string; to?: string } {
  const start = (days: number): string => new Date(now.getFullYear(), now.getMonth(), now.getDate() - days).toISOString()
  return { from: start(ago), ...(till !== undefined && { to: start(till) }) }
}
