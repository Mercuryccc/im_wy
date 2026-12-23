/** 人员页用到的状态、来源、角色的中文说法（文字照原型）。 */
import type { AdminUser } from '@im/protocol'

type Kind = 'ok' | 'warn' | 'bad' | 'info' | 'neutral'

export const USER_STATES: Record<string, { kind: Kind; text: string }> = {
  active: { kind: 'ok', text: '正常' },
  not_activated: { kind: 'warn', text: '待激活' },
  locked: { kind: 'bad', text: '已锁定' },
  disabled: { kind: 'neutral', text: '已禁用' },
}

export function userState(u: Pick<AdminUser, 'state' | 'disabled_reason'>): { kind: Kind; text: string } {
  const s = USER_STATES[u.state] ?? { kind: 'neutral' as const, text: u.state }
  return u.state === 'disabled' && u.disabled_reason ? { kind: s.kind, text: `${s.text} · ${u.disabled_reason}` } : s
}

export const PLATFORMS: Record<string, string> = { windows: 'Windows 客户端', web: '浏览器', android: '安卓 App', harmony: '鸿蒙 App' }
export const platformName = (key?: string): string => (key ? (PLATFORMS[key] ?? key) : '未知终端')

export const USER_SOURCES: Record<string, string> = { builtin: '系统内置', manual: '后台新建', import: 'Excel 导入', register: '自助注册' }
