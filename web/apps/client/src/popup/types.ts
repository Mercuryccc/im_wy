/** 主窗口经 Rust（tray_update）交给托盘菜单窗口的内容；Rust 不看，原样转发。 */
export interface TrayMenuInfo {
  /** 没登录时为空：菜单只留打开主界面、设置、退出。 */
  name: string
  initial: string
  /** 头像底色（CSS 颜色，如 var(--av-3)）。 */
  color: string
  /** 头像下面那行：“在线 · 已连接 im.local”。 */
  status: string
  tone: 'online' | 'dnd' | 'offline'
  /** 托盘「免打扰 1 小时」到几点（HH:mm）；没开为空。 */
  dndUntil: string
  hotkeys: { toggle: string; capture: string }
}

/** 主窗口经 Rust（notify_show）交给提醒窗口的一张提醒卡片。 */
export interface NotifyCard {
  /** 消息 ID（提醒未读加前缀）：同一条消息只留一张。 */
  key: string
  convId: number
  seq?: number
  msgId?: string
  /** 单聊是对方姓名，群聊是群名。 */
  title: string
  body: string
  initial: string
  color: string
  /** 群：头像用圆角方块。 */
  group: boolean
  /** 收到的时间（HH:mm）。 */
  time: string
  /** 可以快速回复（单聊里别人发来的消息）。 */
  reply: boolean
  /** @我、群公告、提醒未读：停留久一点。 */
  strong: boolean
}

/** 提醒窗口 → 主窗口：点开卡片（notify://open）。 */
export type NotifyOpen = Pick<NotifyCard, 'convId' | 'seq' | 'msgId'>
/** 提醒窗口 → 主窗口：快速回复（notify://reply）。 */
export interface NotifyReply {
  key: string
  convId: number
  text: string
}
/** 主窗口 → 提醒窗口：快速回复发出去了没有（notify://replied）。 */
export interface NotifyReplied {
  key: string
  ok: boolean
  error?: string
}
