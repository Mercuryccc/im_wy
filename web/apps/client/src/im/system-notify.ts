/**
 * 页面外的提醒（「托盘常驻、通知与开机自启」）：用户没在看聊天界面时（窗口在后台、最小化或藏在托盘里），
 * 新消息不再弹页面内的小卡片，而是走系统级的提醒。
 *
 * - 桌面端：右下角提醒窗口（desktop/notify.ts 接上 systemNotify），可快速回复；任务栏图标闪烁；
 * - 浏览器端：浏览器通知（Notification）。只在个人设置里点了「允许」之后才用，不自动弹授权框；
 *   没授权、被拒绝或浏览器不支持时照旧用页面内的小卡片。
 */
import { avatarColorVar, avatarInitial } from '@im/ui'
import type { MessageNotice } from './notify'

export interface SystemNotice extends Omit<MessageNotice, 'id'> {
  /** 卡片 ID：消息 ID（提醒未读加前缀），同一条消息只弹一张。 */
  key: string
  /** 头像：单聊是发消息的人，群聊是群。 */
  avatarName: string
  group: boolean
  /** 可以直接回复（单聊里别人发来的消息）。 */
  reply: boolean
}

export interface SystemNotifier {
  /** 现在能不能弹页面外的提醒（浏览器通知要先授权）。 */
  available(): boolean
  /** 弹出页面外的提醒；返回 false 表示这条渠道现在不能用，调用方改用页面内的小卡片。 */
  show(n: SystemNotice, open: () => void): boolean
  /** 有新消息时引起注意（任务栏图标闪烁）；用户在看聊天界面时不会调用。 */
  attention?(): void
}

/** 浏览器通知：授权过才用；点通知回到页面并跳到那条消息。 */
export const browserNotifier: SystemNotifier = {
  available: () => typeof Notification !== 'undefined' && Notification.permission === 'granted',
  show(n, open) {
    if (!browserNotifier.available()) return false
    try {
      const note = new Notification(n.title, { body: n.body, tag: n.key, silent: true })
      note.onclick = () => {
        window.focus()
        note.close()
        open()
      }
      return true
    } catch {
      return false
    }
  },
}

/** 当前的页面外提醒渠道：桌面端启动时换成右下角提醒窗口。 */
export const systemNotify: { current: SystemNotifier } = { current: browserNotifier }

/** 浏览器通知的授权状态：unsupported（浏览器不支持或不是安全来源）、default（还没问过）、granted、denied。 */
export function browserNotifyPermission(): NotificationPermission | 'unsupported' {
  return typeof Notification === 'undefined' ? 'unsupported' : Notification.permission
}

/** 个人设置里点「允许」时调用：浏览器只允许在用户点击后弹授权框。 */
export async function requestBrowserNotify(): Promise<NotificationPermission | 'unsupported'> {
  if (typeof Notification === 'undefined') return 'unsupported'
  try {
    return await Notification.requestPermission()
  } catch {
    return Notification.permission
  }
}

/** 头像的字和底色（和聊天界面同一套取色）。 */
export function noticeAvatar(n: Pick<SystemNotice, 'avatarName'>): { initial: string; color: string } {
  return { initial: avatarInitial(n.avatarName), color: avatarColorVar(n.avatarName) }
}
