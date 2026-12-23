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
  /** 锁定几分钟。 */
  minutes: number
  forceChange: boolean
}

/** 按换行、空格、逗号、顿号、分号分开，去掉重复的。 */
export const splitIps = (text: string): string[] => [...new Set(text.split(/[\s,，、;；]+/).filter(Boolean))]

export function toForm(s: AdminLoginSettings): PolicyForm {
  const max = (cls: string): number => s.device_limits.find((l) => l.class === cls)?.max ?? 1
  const { password: p } = s
  const rule = (name: string): boolean => p.rules.includes(name)
  return {
    ips: s.ip_allowlist.join('\n'), windows: max('windows'), web: max('web'), mobile: max('mobile'), onExceed: s.on_exceed,
    minLength: p.min_length, classes: rule('char_classes') ? (p.min_char_classes ?? 0) : 0, upperLower: rule('upper_lower'), digit: rule('digit'), notUsername: rule('not_username'),
    threshold: p.lock_threshold, minutes: Math.round(p.lock_duration / 60), forceChange: p.force_change_after_reset,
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
      lock_threshold: f.threshold, lock_duration: f.minutes * 60, force_change_after_reset: f.forceChange,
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

/** 一个 IP 地址，或“地址/前缀长度”。 */
export function isIpRange(v: string): boolean {
  const [addr = '', bits, ...rest] = v.split('/')
  const max = V4.test(addr) ? 32 : isV6(addr) ? 128 : -1
  return !rest.length && max > 0 && (bits === undefined || (/^(0|[1-9]\d{0,2})$/.test(bits) && Number(bits) <= max))
}

/** IP 段填得不对时的说明；没有问题返回空。 */
export function ipsProblem(text: string): string {
  const list = splitIps(text)
  const bad = list.filter((v) => !isIpRange(v))
  if (bad.length) return `${bad.slice(0, 3).map((v) => `“${v}”`).join('、')}${bad.length > 3 ? `等 ${bad.length} 个` : ''}不是 IP 地址或 IP 段，写法例如 10.10.0.0/16`
  return list.length > IPS_MAX ? `最多 ${IPS_MAX} 条，现在有 ${list.length} 条` : ''
}
