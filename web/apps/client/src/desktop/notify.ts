/**
 * 右下角提醒（「托盘常驻、通知与开机自启」）：主窗口这边。用户没在看聊天界面时，session.ts 把新消息交给这里，
 * 这里交给 Rust 排队（notify_show），由提醒窗口（popup/NotifyApp.vue）画出来；提醒里点开、快速回复、
 * 通知设置经事件回到这里处理。也负责任务栏图标闪烁和未读角标。
 */
import { watch } from 'vue'
import { emitTo, invoke, listen } from './bridge'
import { prefs } from '../im/prefs'
import { locateMessage, sendTextTo, settingsSection, totalUnread, view } from '../im/session'
import { noticeAvatar, systemNotify, type SystemNotice } from '../im/system-notify'
import type { NotifyCard, NotifyOpen, NotifyReplied, NotifyReply } from '../popup/types'

/** 未读角标的边长（notify.rs 的 BADGE_SIZE）。 */
const BADGE = 32

function hhmm(d: Date): string {
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

export function toCard(n: SystemNotice, now = new Date()): NotifyCard {
  return {
    key: n.key,
    convId: n.convId,
    seq: n.seq,
    msgId: n.msgId,
    title: n.title,
    body: n.body,
    ...noticeAvatar(n),
    group: n.group,
    time: hhmm(now),
    reply: n.reply,
    strong: n.strong,
  }
}

/** 角标上的字：超过 99 写 99+；0 不显示角标。 */
export function badgeText(count: number): string {
  return count <= 0 ? '' : count > 99 ? '99+' : String(count)
}

/** 画任务栏图标上的未读角标（原型 .bdg：品牌蓝底白字的圆），返回 32 × 32 的 RGBA；没有未读时返回空的（去掉角标）。 */
function drawBadge(count: number): Uint8Array {
  const text = badgeText(count)
  const canvas = document.createElement('canvas')
  canvas.width = canvas.height = BADGE
  const g = canvas.getContext('2d')
  if (!text || !g) return new Uint8Array()
  const style = getComputedStyle(document.documentElement)
  g.fillStyle = style.getPropertyValue('--bl').trim() || '#1F56D8'
  g.beginPath()
  g.arc(BADGE / 2, BADGE / 2, BADGE / 2, 0, Math.PI * 2)
  g.fill()
  g.fillStyle = style.getPropertyValue('--on-bl').trim() || '#FFFFFF'
  g.font = `600 ${text.length === 1 ? 22 : text.length === 2 ? 18 : 13}px ${style.getPropertyValue('--f').trim() || 'sans-serif'}`
  g.textAlign = 'center'
  g.textBaseline = 'middle'
  g.fillText(text, BADGE / 2, BADGE / 2 + 1)
  return new Uint8Array(g.getImageData(0, 0, BADGE, BADGE).data.buffer)
}

/** 个人设置「看看效果」：弹一张示例提醒（点开只叫出主窗口）。 */
export function previewNotify(): void {
  const card: NotifyCard = {
    key: `preview:${Date.now()}`,
    convId: 0,
    title: '示例提醒',
    body: '新消息会这样显示在屏幕右下角，点开跳到那条消息，单聊还能直接回复',
    initial: '示',
    color: 'var(--bl)',
    group: true,
    time: hhmm(new Date()),
    reply: false,
    strong: false,
  }
  void invoke('notify_show', { card }).catch(() => undefined)
}

function showMain(): void {
  void invoke('tray_action', { id: 'open' }).catch(() => undefined)
}

async function reply(r: NotifyReply): Promise<void> {
  let result: NotifyReplied
  try {
    await sendTextTo(r.convId, r.text)
    result = { key: r.key, ok: true }
  } catch (e) {
    result = { key: r.key, ok: false, error: e instanceof Error && e.message ? e.message : '发送失败，请重试' }
  }
  await emitTo('notify', 'notify://replied', result).catch(() => undefined)
}

export function installNotify(): void {
  systemNotify.current = {
    available: () => true,
    show(n) {
      void invoke('notify_show', { card: toCard(n) }).catch(() => undefined)
      return true
    },
    attention() {
      if (prefs.notify.flash) void invoke('notify_attention').catch(() => undefined)
    },
  }
  void listen<NotifyOpen>('notify://open', (o) => {
    showMain()
    if (o.convId) void locateMessage(o.convId, o.seq, o.msgId)
  }).catch(() => undefined)
  void listen<NotifyReply>('notify://reply', (r) => void reply(r)).catch(() => undefined)
  void listen('notify://settings', () => {
    showMain()
    settingsSection.value = 'notify'
    view.value = 'settings'
  }).catch(() => undefined)
  watch(totalUnread, (n) => void invoke('taskbar_badge', drawBadge(n)).catch(() => undefined), { immediate: true })
}
