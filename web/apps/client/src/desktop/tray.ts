/**
 * 托盘（「托盘常驻、通知与开机自启」）：把登录状态、连接状态、免打扰和未读数交给 Rust，画托盘图标上的状态点、
 * 提示文字和托盘菜单（tray.rs 的 tray_update）。托盘菜单里的「免打扰 1 小时」「设置」由这里处理。
 */
import { computed, ref, watch } from 'vue'
import { avatarColorVar, avatarInitial } from '@im/ui'
import { im } from '../client'
import { serverHost } from '../pages/server'
import { invoke, listen } from './bridge'
import { prefs, quietNow, savePrefs } from '../im/prefs'
import { connection, connectionLabel, me, meProfile, totalUnread, view } from '../im/session'
import type { TrayMenuInfo } from '../popup/types'

const TITLE = '局域网聊天工作台'
const HOUR = 3600_000

export type TrayTone = 'none' | TrayMenuInfo['tone']

export interface TrayInput {
  /** 本人姓名；没登录为空。 */
  name: string
  online: boolean
  /** 连不上时显示的连接状态（session.ts 的 connectionLabel）。 */
  connectionText: string
  host: string
  quiet: boolean
  dndUntil: number
  now: number
  unread: number
  hotkeys: { toggle: string; capture: string }
}

function hhmm(ms: number): string {
  const d = new Date(ms)
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

/** 托盘图标的状态点、提示文字和菜单内容。 */
export function buildTrayInfo(i: TrayInput): { tone: TrayTone; tooltip: string; menu: TrayMenuInfo } {
  const tone: TrayTone = !i.name ? 'none' : !i.online ? 'offline' : i.quiet ? 'dnd' : 'online'
  const status = tone === 'offline' ? i.connectionText : `${tone === 'dnd' ? '免打扰中' : '在线'} · 已连接 ${i.host}`
  let tooltip = TITLE
  if (i.unread > 0) tooltip += ` · ${i.unread > 99 ? '99+' : i.unread} 条新消息`
  if (tone === 'offline') tooltip += ` · ${i.connectionText}`
  return {
    tone,
    tooltip,
    menu: {
      name: i.name,
      initial: i.name ? avatarInitial(i.name) : '',
      color: i.name ? avatarColorVar(i.name) : '',
      status: i.name ? status : '',
      tone: tone === 'none' ? 'offline' : tone,
      dndUntil: i.dndUntil > i.now ? hhmm(i.dndUntil) : '',
      hotkeys: { ...i.hotkeys },
    },
  }
}

/** 时钟：免打扰到点、进出免打扰时段时刷新托盘。页面隐藏后定时器被节流，Rust 每 25 秒派发的 im-keepalive 也推它。 */
const now = ref(Date.now())
let expiryTimer: ReturnType<typeof setTimeout> | undefined

function scheduleExpiry(): void {
  clearTimeout(expiryTimer)
  const left = prefs.dndUntil - Date.now()
  if (left > 0) expiryTimer = setTimeout(() => (now.value = Date.now()), left + 50)
}

/** 托盘菜单「免打扰 1 小时」/「关闭免打扰」。 */
export function setTrayDnd(on: boolean): void {
  prefs.dndUntil = on ? Date.now() + HOUR : 0
  savePrefs()
  now.value = Date.now()
}

export function installTray(): void {
  window.addEventListener('im-keepalive', () => (now.value = Date.now()))
  watch(() => prefs.dndUntil, scheduleExpiry, { immediate: true })
  watch(
    () => prefs.closeToTray,
    (on) => void invoke('tray_close_to_tray', { on }).catch(() => undefined),
    { immediate: true },
  )
  const info = computed(() =>
    buildTrayInfo({
      name: connection.value === 'anonymous' ? '' : (meProfile.value?.display_name ?? me.value?.display_name ?? ''),
      online: connection.value === 'online' || connection.value === 'resyncing',
      connectionText: connectionLabel.value,
      host: serverHost(im) || '本机',
      quiet: quietNow(new Date(now.value)),
      dndUntil: prefs.dndUntil,
      now: now.value,
      unread: totalUnread.value,
      hotkeys: prefs.hotkeys,
    }),
  )
  // 内容没变就不打扰 Rust（computed 每次都是新对象）
  watch(
    () => JSON.stringify(info.value),
    () => void invoke('tray_update', { info: info.value }).catch(() => undefined),
    { immediate: true },
  )
  void listen<boolean>('tray://dnd', setTrayDnd).catch(() => undefined)
  void listen('tray://settings', () => (view.value = 'settings')).catch(() => undefined)
}
