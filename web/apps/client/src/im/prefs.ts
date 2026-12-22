/**
 * 只影响本机的个人设置（org.md：外观、消息通知、快捷键没有接口，各终端不同步）。
 * 界面偏好不是聊天数据，可以放 localStorage；计划只禁止浏览器端把消息写进本地存储。
 */
import { reactive } from 'vue'

export type SendKey = 'enter' | 'ctrl-enter'

export interface Prefs {
  /** 发送消息：Enter 发送（Shift + Enter 换行）或 Ctrl + Enter 发送。 */
  sendKey: SendKey
  notify: {
    /** 新消息在页面内弹出提醒。 */
    popup: boolean
    /** 提示音。 */
    sound: boolean
    /** @我和重要公告始终提醒（即使会话设了免打扰）。 */
    mentionAlways: boolean
    /** 任务栏图标闪烁（桌面端生效）。 */
    flash: boolean
  }
  /** 免打扰时段（HH:mm），这段时间不弹窗、不响铃。 */
  dnd: { enabled: boolean; start: string; end: string }
  /** 桌面端：文件默认保存位置（下载时“另存为”的起始文件夹）；空 = 系统“下载”文件夹下的 IM 文件。 */
  saveDir: string
  /** 桌面端全局快捷键（“Ctrl+Alt+A”的写法，空串 = 不用）：截图、显示或隐藏主窗口。 */
  hotkeys: { capture: string; toggle: string }
  /** 桌面端：点主窗口的关闭按钮时最小化到托盘（关掉则直接退出）。 */
  closeToTray: boolean
  /** 托盘菜单「免打扰 1 小时」到什么时候（毫秒时间戳，0 = 没开）。 */
  dndUntil: number
}

const STORAGE_KEY = 'im.prefs'

const DEFAULTS: Prefs = {
  sendKey: 'enter',
  notify: { popup: true, sound: false, mentionAlways: true, flash: true },
  dnd: { enabled: false, start: '22:00', end: '07:30' },
  saveDir: '',
  hotkeys: { capture: 'Ctrl+Alt+A', toggle: 'Ctrl+Alt+W' },
  closeToTray: true,
  dndUntil: 0,
}

function load(): Prefs {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (!raw) return structuredClone(DEFAULTS)
    const saved = JSON.parse(raw) as Partial<Prefs>
    return {
      ...DEFAULTS,
      ...saved,
      notify: { ...DEFAULTS.notify, ...saved.notify },
      dnd: { ...DEFAULTS.dnd, ...saved.dnd },
      hotkeys: { ...DEFAULTS.hotkeys, ...saved.hotkeys },
    }
  } catch {
    return structuredClone(DEFAULTS)
  }
}

export const prefs = reactive<Prefs>(load())

let saveTimer: ReturnType<typeof setTimeout> | undefined
/** 改了设置后调用；延迟写入，避免拖动时频繁写盘。 */
export function savePrefs(): void {
  clearTimeout(saveTimer)
  saveTimer = setTimeout(() => {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(prefs))
    } catch {
      /* 存储不可用时只在本页生效 */
    }
  }, 200)
}

/** 现在是否在免打扰时段内（支持跨夜的区间，如 22:00–07:30）。 */
export function inDndNow(now = new Date(), dnd = prefs.dnd): boolean {
  if (!dnd.enabled) return false
  const minutes = now.getHours() * 60 + now.getMinutes()
  const [sh, sm] = dnd.start.split(':').map(Number)
  const [eh, em] = dnd.end.split(':').map(Number)
  const start = (sh ?? 0) * 60 + (sm ?? 0)
  const end = (eh ?? 0) * 60 + (em ?? 0)
  return start <= end ? minutes >= start && minutes < end : minutes >= start || minutes < end
}

/** 现在是否免打扰：在免打扰时段内，或托盘菜单开了「免打扰 1 小时」还没到点。 */
export function quietNow(now = new Date()): boolean {
  return inDndNow(now) || now.getTime() < prefs.dndUntil
}
