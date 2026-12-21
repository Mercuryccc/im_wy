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
