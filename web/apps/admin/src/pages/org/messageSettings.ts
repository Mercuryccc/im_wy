/** 消息与文件设置：接口的字段（秒、字节）和表单（分钟、MB、GB）互相转换，以及保存前要提醒的后果。 */
import type { AdminMessageSettings, AdminRetentionPreview } from '@im/protocol'
import { fileSize, fullTime } from '../../format'

const MB = 1024 ** 2
const GB = 1024 ** 3
export const QUOTA_MAX = 1024 ** 2 // GB，合 1 PB
export const EXTENSIONS_MAX = 200
export const LOG_MONTHS_MIN = 6

export interface SettingsForm {
  recall: number
  group: number
  fileMB: number
  /** 限制方式和名单合成一项：别人改了方式，名单的意思就反过来了，不能分开合并。 */
  types: { rule: string; text: string }
  dept: number
  groupSpace: number
  personal: number
  trash: number
  messages: { enabled: boolean; keep_years: number }
  files: { enabled: boolean; keep_years: number }
  /** 接口里 0 个月是不清理。开关单独记：输入框清空的瞬间不能当成关掉，关掉再打开还是原来的月数。 */
  logs: { enabled: boolean; months: number }
}

/** 各项在页面上的名称。 */
export const SETTING_NAMES: Record<keyof SettingsForm, string> = {
  recall: '撤回时限', group: '群成员上限', fileMB: '单文件上限', types: '文件类型限制', dept: '部门空间默认容量', groupSpace: '群空间默认容量', personal: '个人空间默认容量',
  trash: '回收站保留', messages: '聊天消息保留', files: '聊天文件保留', logs: '操作日志保留',
}

const whole = (bytes: number, unit: number): number => Math.max(1, Math.round(bytes / unit))

export const toForm = (s: AdminMessageSettings): SettingsForm => ({
  recall: s.recall_window / 60, group: s.group_max_members, fileMB: whole(s.max_file_size, MB), types: { rule: s.type_rule, text: s.extensions.join(', ') },
  dept: whole(s.dept_space_quota, GB), groupSpace: whole(s.group_space_quota, GB), personal: whole(s.personal_space_quota, GB), trash: s.trash_keep_days,
  messages: { ...s.message_retention }, files: { ...s.file_retention }, logs: { enabled: s.audit_log_keep_months > 0, months: s.audit_log_keep_months || 12 },
})

/** 只把改过的项写回去：没改的原样交回，不会因为换算单位变了（例如接口里存的不是整 GB）。 */
export function applyPatch(s: AdminMessageSettings, p: Partial<SettingsForm>): AdminMessageSettings {
  return {
    ...s,
    ...(p.recall !== undefined && { recall_window: p.recall * 60 }),
    ...(p.group !== undefined && { group_max_members: p.group }),
    ...(p.fileMB !== undefined && { max_file_size: p.fileMB * MB }),
    ...(p.types && { type_rule: p.types.rule, extensions: splitTypes(p.types.text) }),
    ...(p.dept !== undefined && { dept_space_quota: p.dept * GB }),
    ...(p.groupSpace !== undefined && { group_space_quota: p.groupSpace * GB }),
    ...(p.personal !== undefined && { personal_space_quota: p.personal * GB }),
    ...(p.trash !== undefined && { trash_keep_days: p.trash }),
    ...(p.messages && { message_retention: p.messages }),
    ...(p.files && { file_retention: p.files }),
    ...(p.logs && { audit_log_keep_months: p.logs.enabled ? p.logs.months : 0 }),
  }
}

/** 名单按空白、逗号、顿号、分号分开；去掉开头的“*.”或“.”，换成小写，去掉重复的。 */
export const splitTypes = (text: string): string[] => [...new Set(text.toLowerCase().split(/[\s,，、;；]+/).map((v) => v.replace(/^\*?\.+/, '')).filter(Boolean))]

/** 名单填得不对时的说明；没有问题返回空。 */
export function typesProblem({ rule, text }: SettingsForm['types']): string {
  const list = splitTypes(text)
  const bad = list.find((v) => /[./\\*?]/.test(v))
  if (bad) return `“${bad}”不是扩展名：只写最后一个点后面的部分，例如 exe、gz`
  if (list.length > EXTENSIONS_MAX) return `最多 ${EXTENSIONS_MAX} 个，现在有 ${list.length} 个`
  return rule === 'whitelist' && !list.length ? '只允许列出的类型时，至少写一个' : ''
}

type Keep = SettingsForm['messages']
const stricter = (old: Keep, next: Keep): boolean => next.enabled && (!old.enabled || next.keep_years < old.keep_years)

/** 保存后会开始删除、或删得更多的保留期限：要先预估影响。 */
export function shortened(old: AdminMessageSettings, next: AdminMessageSettings): { message_keep_years?: number; file_keep_years?: number } | undefined {
  const req = {
    ...(stricter(old.message_retention, next.message_retention) && { message_keep_years: next.message_retention.keep_years }),
    ...(stricter(old.file_retention, next.file_retention) && { file_keep_years: next.file_retention.keep_years }),
  }
  return Object.keys(req).length ? req : undefined
}

/** 保存后会删掉什么、什么时候删，一条一行；不会删东西时为空。preview 是 shortened 那几项的预估。 */
export function losses(old: AdminMessageSettings, next: AdminMessageSettings, preview?: AdminRetentionPreview): string[] {
  const num = (n: number): string => n.toLocaleString('zh-CN')
  const day = (iso?: string): string => fullTime(iso).slice(0, 10)
  const when = preview ? `下一次清理是 ${fullTime(preview.run_at)}，之后每天 01:00。` : ''
  const out: string[] = []
  if (preview?.messages_before) out.push(`聊天消息只保留 ${next.message_retention.keep_years} 年：删除 ${day(preview.messages_before)} 以前的消息，${preview.message_count ? `现在有 ${num(preview.message_count)} 条` : '现在还没有这么早的'}。消息里的图片和文件一起删除，聊天文件设为不清理或期限更长也一样；公网 AI 的留存记录和调用记录也按这个期限删除。${when}`)
  if (preview?.files_before) out.push(`聊天文件只保留 ${next.file_retention.keep_years} 年：删除 ${day(preview.files_before)} 以前上传的，${preview.file_count ? `现在有 ${num(preview.file_count)} 个，共 ${fileSize(preview.file_bytes)}` : '现在还没有这么早的'}。文件库和公告附件不清理。${when}`)
  if (next.trash_keep_days < old.trash_keep_days) out.push(`回收站只保留 ${next.trash_keep_days} 天（原来 ${old.trash_keep_days} 天）：文件库里超过天数的文件，在下一次清理（每天 03:00）时彻底删除。`)
  const [was, now] = [old.audit_log_keep_months, next.audit_log_keep_months]
  if (now && (!was || now < was)) out.push(`操作日志只保留 ${now} 个月：运维在服务器上执行清理命令时，更早的会被删除。`)
  return out
}
