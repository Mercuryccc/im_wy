/** 登录与密码策略的表单：和接口（docs/api/http/admin.md「登录限制与密码策略」）互相转换，检查 IP 段。 */
import type { AdminLoginSettings } from '@im/protocol'

export const IPS_MAX = 100

export interface PolicyForm {
  /** 允许登录的 IP 段，一行一个；空的不限制。 */
  ips: string
  windows: number
  web: number
  /** 安卓和鸿蒙合计。 */
  mobile: number
  onExceed: string
  minLength: number
  /** 四类字符里至少要有几类；0 是不要求。 */
  classes: number
  upperLower: boolean
  digit: boolean
  notUsername: boolean
  threshold: number
  /** 锁定几秒，和接口一样；页面按分钟填，没动过就原样交回。 */
  lock: number
  forceChange: boolean
}

/** 各项在页面上的名称。 */
export const POLICY_NAMES: Record<keyof PolicyForm, string> = {
  ips: '允许登录的 IP 段', windows: 'Windows 客户端同时登录数', web: '浏览器同时登录数', mobile: '手机 App 同时登录数', onExceed: '超出时',
  minLength: '最短长度', classes: '至少包含字符类型', upperLower: '必须同时有大写和小写字母', digit: '必须有数字', notUsername: '不能和工号相同',
  threshold: '连续输错', lock: '锁定时长', forceChange: '首次登录须修改密码',
}

/** 按换行、空格、逗号、顿号、分号分开，去掉重复的。 */
export const splitIps = (text: string): string[] => [...new Set(text.split(/[\s,，、;；]+/).filter(Boolean))]

export function toForm(s: AdminLoginSettings): PolicyForm {
  const max = (cls: string): number => s.device_limits.find((l) => l.class === cls)?.max ?? 1
  const { password: p } = s
  const rule = (name: string): boolean => p.rules.includes(name)
  return {
    ips: [...new Set(s.ip_allowlist)].join('\n'), windows: max('windows'), web: max('web'), mobile: max('mobile'), onExceed: s.on_exceed,
    minLength: p.min_length, classes: rule('char_classes') ? (p.min_char_classes ?? 0) : 0, upperLower: rule('upper_lower'), digit: rule('digit'), notUsername: rule('not_username'),
    threshold: p.lock_threshold, lock: p.lock_duration, forceChange: p.force_change_after_reset,
  }
}

export function toSettings(f: PolicyForm): AdminLoginSettings {
  const rules = [f.upperLower && 'upper_lower', f.digit && 'digit', f.classes && 'char_classes', f.notUsername && 'not_username'].filter((r) => typeof r === 'string')
  return {
    ip_allowlist: splitIps(f.ips),
    device_limits: [{ class: 'windows', max: f.windows }, { class: 'web', max: f.web }, { class: 'mobile', max: f.mobile }],
    on_exceed: f.onExceed,
    password: {
      min_length: f.minLength, rules, ...(f.classes ? { min_char_classes: f.classes } : {}),
      lock_threshold: f.threshold, lock_duration: f.lock, force_change_after_reset: f.forceChange,
    },
  }
}

const V4 = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/
function isV6(v: string): boolean {
  if (!/^[\da-f:.]+$/i.test(v) || !v.includes(':')) return false
  try {
    new URL(`http://[${v}]/`) // 浏览器自己会检查 IPv6 的写法
    return true
  } catch {
    return false
  }
}

/** IPv4 映射的 IPv6 写法（::ffff:10.0.0.1），浏览器统一成十六进制的两段。 */
const isMapped = (v: string): boolean => /^\[::ffff:[\da-f]+:[\da-f]+\]$/.test(new URL(`http://[${v}]/`).hostname)

/** 一个 IP 地址，或“地址/前缀长度”；规则同服务端：IPv4 映射写法的前缀短于 96 位的不收。 */
export function isIpRange(v: string): boolean {
  const [addr = '', bits, ...rest] = v.split('/')
  const max = V4.test(addr) ? 32 : isV6(addr) ? 128 : -1
  if (rest.length || max < 0) return false
  return bits === undefined || (/^(0|[1-9]\d{0,2})$/.test(bits) && Number(bits) <= max && (Number(bits) >= 96 || max === 32 || !isMapped(addr)))
}

/** IP 段填得不对时的说明；没有问题返回空。 */
export function ipsProblem(text: string): string {
  const list = splitIps(text)
  const bad = list.filter((v) => !isIpRange(v))
  if (bad.length) return `${bad.slice(0, 3).map((v) => `“${v}”`).join('、')}${bad.length > 3 ? `等 ${bad.length} 个` : ''}不是 IP 地址或 IP 段，写法例如 10.10.0.0/16`
  return list.length > IPS_MAX ? `最多 ${IPS_MAX} 条，现在有 ${list.length} 条` : ''
}
