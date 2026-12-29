/** 操作日志详细信息（detail）的显示：各模块写进去的键不同，认得的写中文，不认得的原样写键名。键见各模块文档的「操作日志」。 */
import { exactTime, fileSize } from '../../format'
import { platformName } from '../org/labels'
import { ROLES } from './logs'

const LABELS: Record<string, string> = {
  // 人员、部门、注册、导入
  user_id: '用户编号', user_ids: '用户编号', username: '工号', old_username: '原来的工号', employee_no: '工号', name: '名称', display_name: '姓名', phone: '手机号', email: '邮箱',
  joined_on: '入职日期', office: '办公室', role: '角色', sort: '排序', dept_id: '部门编号', dept_ids: '部门编号', depts: '所属部门', dept: '部门', parent_id: '上级编号', code: '代码', leader_ids: '负责人编号', reason: '原因', error: '错误',
  revoked_devices: '下线的终端数', revoked_roles: '撤销的管理角色', transferred: '转让的群', untransferred: '没能转让的群', removed_shares: '删除的共享数', incomplete: '没有做完',
  file_name: '文件名', user_rows: '人员行数', ok_rows: '可导入行数', error_rows: '错误行数', confirm_rows: '要确认的行数', created_depts: '新建部门数', created_users: '新建人员数', skipped_rows: '跳过行数',
  // 终端和登录
  platform: '终端类型', device_id: '终端编号', by_device_id: '收到指令的终端', online: '当时在线', locked_until: '锁定到',
  // 设置
  ip_allowlist: '允许登录的 IP 段', device_limits: '终端数上限', windows: 'Windows 客户端', web: '浏览器', mobile: '手机', on_exceed: '超出上限时', password: '密码策略',
  min_length: '最短长度', rules: '其他规则', min_char_classes: '至少几类字符', lock_threshold: '输错几次锁定', lock_duration: '锁定时长（秒）', force_change_after_reset: '首次登录须改密码',
  recall_window: '撤回时限（秒）', group_max_members: '群成员上限', max_file_size: '单文件大小上限', type_rule: '文件类型限制', extensions: '文件类型名单', trash_keep_days: '回收站保留天数',
  dept_space_quota: '部门空间默认容量', group_space_quota: '群空间默认容量', personal_space_quota: '个人空间默认容量', message_retention: '消息保留期', file_retention: '聊天文件保留期',
  enabled: '开启', keep_years: '保留年数', audit_log_keep_months: '操作日志保留月数',
  // 文件、文件库、公告
  file_id: '文件编号', space_id: '空间编号', entry_id: '文件库编号', conv_id: '会话编号', purpose: '文件用途', ticket: '用下载票据', from_name: '原来的名称', from_parent_id: '原来的上级编号',
  kind: '类型', files: '文件数', perm: '权限', added: '新增', changed: '改了权限', removed: '取消', from_bytes: '原来的容量', to_bytes: '新的容量', freed_bytes: '腾出的空间', bytes_freed: '腾出的空间',
  purged_count: '彻底删除的项数', items_purged: '彻底删除的项数', spaces: '清理的空间数', spaces_failed: '没清理成的空间数',
  notice_id: '公告编号', draft_id: '草稿编号', title: '标题', important: '重要', read_count: '已读人数', created: '新建的',
  // 查询、校验和运维
  q: '关键词', total: '总数', count: '数量', page: '页码', page_size: '每页条数', limit: '每页条数', from: '开始时间', to: '结束时间', ip: '来源 IP', target: '对象', action: '操作', action_prefix: '操作前缀',
  actor_id: '账号编号', actor_role: '角色', status: '状态', state: '状态', method: '请求方法', path: '请求路径', before: '修改前', after: '修改后',
  verify_id: '校验编号', trigger: '触发方式', checked: '已校验条数', from_id: '起始日志编号', to_id: '结束日志编号', broken_at_id: '断裂处的日志编号', broken_reason: '断裂原因', anchor: '当天的锚点',
  run_id: '任务编号', result: '结果', os_user: '服务器账号', host: '服务器', ok: '做完了', deleted: '删除条数', at: '时间', log_id: '日志编号', hash: '哈希',
  'depts.title': '职务', 'depts.primary': '主部门',
  'before.depts': '修改前 · 部门', 'after.depts': '修改后 · 部门', 'detail.before': '清理这以前的', 'detail.to_id': '删到的日志编号',
  // 嵌在里面的
  id: '编号', updated_at: '修改时间', new_owner_id: '新群主编号', items: '全员', overrides: '单独设置的人', field: '资料', scope: '可见范围', hidden_users: '隐藏的人', visible_depts: '仍能看到的部门', visible_users: '仍能看到的人',
}
/** 固定的几种取值写成中文；按键的最后一段认。 */
const VALUES: Record<string, Record<string, string>> = {
  role: ROLES,
  on_exceed: { kick_oldest: '同类旧终端自动下线', reject: '拒绝新登录' },
  type_rule: { blacklist: '禁止列出的', whitelist: '只允许列出的' },
  rules: { upper_lower: '含大小写字母', digit: '含数字', char_classes: '含几类字符', not_username: '不能和工号相同' },
  field: { phone: '手机号', extension: '分机', office: '办公室' },
  scope: { all: '全员', same_dept: '仅本部门', nobody: '不公开' },
}
/** 键可能是用点连起来的，例如 message_retention.enabled。 */
const labelOf = (key: string): string => key.split('.').map((k) => LABELS[k] ?? k).join(' · ')

const isBytes = (key: string): boolean => /(^|_)bytes(_|$)|_quota$|^max_file_size$/.test(key)
const isTime = (v: string): boolean => /^\d{4}-\d\d-\d\dT[\d:.]+(Z|[+-]\d\d:\d\d)$/.test(v)

type Fields = Record<string, unknown>
const isFields = (v: unknown): v is Fields => typeof v === 'object' && v !== null && !Array.isArray(v)

/** 终端数上限的一项写成“浏览器 1”，人和部门写成“孙悦（编号 31）”；别的对象返回空。 */
function brief(v: Fields): string {
  if ('class' in v && 'max' in v) return `${LABELS[String(v.class)] ?? String(v.class)} ${String(v.max)}`
  const rest = Object.keys(v).filter((k) => !['id', 'name', 'display_name'].includes(k))
  const name = v.display_name ?? v.name
  return 'id' in v && name && !rest.length ? `${String(name)}（编号 ${String(v.id)}）` : ''
}
/** key 是外层的键：同一个键在不同的地方意思不同，例如所属部门里的 title 是职务。 */
function fieldsText(key: string, v: Fields): string {
  const all = Object.entries(v).map(([k, x]) => `${LABELS[`${key}.${k}`] ?? labelOf(k)}：${isFields(x) && !brief(x) && Object.keys(x).length ? `（${fieldsText(k, x)}）` : textOf(k, x)}`)
  return brief(v) || all.join('；') || '（空）'
}
function listText(key: string, list: unknown[]): string {
  if (!list.length) return '（无）'
  return list.map((x) => textOf(key, x)).join(list.some((x) => isFields(x) && !brief(x)) ? '\n' : '、')
}
function textOf(key: string, v: unknown): string {
  if (v === null || v === undefined || v === '') return '（空）'
  if (typeof v === 'boolean') return v ? '是' : '否'
  if (typeof v === 'number') return isBytes(key) ? fileSize(v) : String(v)
  if (typeof v === 'string') return key === 'platform' ? platformName(v) : isTime(v) ? exactTime(v) : (VALUES[key.split('.').pop()!]?.[v] ?? v)
  if (Array.isArray(v)) return listText(key, v)
  return isFields(v) ? fieldsText(key, v) : String(v)
}

const changeText = (before: string, after: string): string =>
  `${before}${after}`.includes('\n') ? `原来：\n${before}\n改为：\n${after}` : `${before} → ${after}`

export interface DetailRow {
  /** 从外到里的键名，各行不重复。 */
  key: string
  /** 中文名；不认得的键就是键名。 */
  label: string
  text: string
}

/** 把 detail 摊成一行一项；里面再套一层的（修改前后的内容、当天的锚点、运维命令的说明）也摊开。changes 里每个改过的字段单独一行，写成“旧值 → 新值”；有好几行的分成“原来”和“改为”两段。 */
export function detailRows(detail: Record<string, unknown> | undefined): DetailRow[] {
  return Object.entries(detail ?? {}).flatMap(([key, v]) => {
    if (!isFields(v) || (key !== 'changes' && (brief(v) || !Object.keys(v).length))) return [{ key, label: labelOf(key), text: textOf(key, v) }]
    if (key !== 'changes') {
      return Object.entries(v).map(([k, x]) => {
        const full = `${key}.${k}`
        return { key: full, label: LABELS[full] ?? labelOf(key === 'detail' ? k : full), text: textOf(k, x) }
      })
    }
    if (!Object.keys(v).length) return [{ key, label: '改动', text: '（没有）' }] // 保存了，内容和原来一样
    return Object.entries(v).map(([field, pair]) => ({
      key: `changes.${field}`,
      label: labelOf(field),
      text: Array.isArray(pair) && pair.length === 2 ? changeText(textOf(field, pair[0]), textOf(field, pair[1])) : textOf(field, pair),
    }))
  })
}
