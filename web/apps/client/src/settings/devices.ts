/** 登录设备的文字（原型 Settings「登录设备」）。设备的类别、上限和处理办法都按接口返回的来。 */
import { dayLabel, formatClock } from '@im/core'
import type { AuthDevice, AuthDeviceLimit } from '@im/protocol'
import type { IconName } from '../components/icons'

const CLASSES: Record<string, { name: string; icon: IconName }> = {
  windows: { name: 'Windows 桌面端', icon: 'desktop' },
  web: { name: '浏览器', icon: 'globe' },
  mobile: { name: '手机 App', icon: 'phone' },
}
/** 安卓和鸿蒙手机合计算一类。 */
const MOBILE: Record<string, string> = { android: '安卓 App', harmony: '鸿蒙 App' }

export const classOf = (platform: string): string => (platform in MOBILE ? 'mobile' : platform)
export const className = (cls: string): string => CLASSES[cls]?.name ?? cls
export const iconOf = (cls: string): IconName => CLASSES[cls]?.icon ?? 'devices'

/** 浏览器 · Edge；电脑和手机的名称放在下面一行。 */
export function deviceName(d: AuthDevice): string {
  if (d.platform === 'web') return d.name ? `浏览器 · ${d.name}` : '浏览器'
  return MOBILE[d.platform] ?? className(d.platform)
}

export function deviceDetail(d: AuthDevice, gone: boolean): string {
  const at = Date.parse(d.logged_in_at)
  const state = gone ? '刚刚被你下线' : `${dayLabel(at)} ${formatClock(at)} 登录`
  return [d.platform !== 'web' && d.name, d.ip, state, !gone && !d.current && (d.online ? '在线' : '不在线')].filter(Boolean).join(' · ')
}

export function limitText(limits: AuthDeviceLimit[], onExceed: string): string {
  if (!limits.length) return ''
  const max = limits[0]!.max
  const same = limits.every((l) => l.max === max)
  const kick = onExceed === 'kick_oldest'
  if (same && max === 1) return `每类设备只能登录一台，${kick ? '新设备登录会让同类的旧设备下线。' : '同类的新设备要等旧设备下线才能登录。'}`
  const how = same ? `每类设备最多登录 ${max} 台` : `最多登录：${limits.map((l) => `${className(l.class)} ${l.max} 台`).join('、')}`
  return `${how}。${kick ? '超出时，新设备登录会让同类最早登录的设备下线。' : '超出时，同类的新设备要等旧设备下线才能登录。'}`
}
