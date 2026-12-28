/**
 * 轻提示与页面内消息提醒（主界面、通讯录、会话列表与文本聊天交付项）。
 *
 * - toast：顶部居中、3 秒消失的操作反馈（原型 .tst）；
 * - notice：浏览器端的新消息提醒，页面右下角的小卡片，点开跳到会话；桌面端的系统弹窗与响铃
 *   由「后台常驻与通知」做，这里只管页面内的部分；
 * - 提示音用 Web Audio 合成一个短音，不引入音频文件。
 */
import { readonly, ref } from 'vue'

export type ToastKind = 'ok' | 'info' | 'warn' | 'bad'

export interface Toast {
  id: number
  text: string
  kind: ToastKind
}

const toastList = ref<Toast[]>([])
let nextId = 1

export const toasts = readonly(toastList)

/** 轻提示；kind 默认 info（中性），ok 带对勾。同一句话还在显示时换成新的，不叠出几条一样的。 */
export function toast(text: string, kind: ToastKind = 'info', ms = 3000): void {
  const id = nextId++
  toastList.value = [...toastList.value.filter((t) => t.text !== text).slice(-2), { id, text, kind }]
  setTimeout(() => dismissToast(id), ms)
}

export function dismissToast(id: number): void {
  toastList.value = toastList.value.filter((t) => t.id !== id)
}

/** 把失败的请求变成一句话提示：服务端给了 msg 就用它；网络不通时浏览器给的是英文的 TypeError，不用。 */
export function toastError(e: unknown, fallback = '操作失败，请重试'): void {
  const msg = e instanceof Error && !(e instanceof TypeError) && e.message ? e.message : fallback
  toast(msg, 'bad', 4000)
}

export interface MessageNotice {
  id: number
  convId: number
  seq?: number
  msgId?: string
  title: string
  body: string
  /** 强提醒（提醒未读、群公告）：免打扰时段也弹。 */
  strong: boolean
}

const noticeList = ref<MessageNotice[]>([])
export const notices = readonly(noticeList)

export function pushNotice(notice: Omit<MessageNotice, 'id'>): void {
  const id = nextId++
  noticeList.value = [...noticeList.value.slice(-3), { ...notice, id }]
  setTimeout(() => dismissNotice(id), notice.strong ? 12_000 : 6_000)
}

export function dismissNotice(id: number): void {
  noticeList.value = noticeList.value.filter((n) => n.id !== id)
}

let audio: AudioContext | undefined

/** 提示音：两个短音（C6 → G6），音量很小。浏览器要求先有用户操作才能出声，失败就静默。 */
export function beep(): void {
  try {
    audio ??= new AudioContext()
    if (audio.state === 'suspended') void audio.resume()
    const now = audio.currentTime
    for (const [i, freq] of [1046.5, 1568].entries()) {
      const osc = audio.createOscillator()
      const gain = audio.createGain()
      osc.frequency.value = freq
      gain.gain.setValueAtTime(0.0001, now + i * 0.12)
      gain.gain.exponentialRampToValueAtTime(0.06, now + i * 0.12 + 0.02)
      gain.gain.exponentialRampToValueAtTime(0.0001, now + i * 0.12 + 0.11)
      osc.connect(gain).connect(audio.destination)
      osc.start(now + i * 0.12)
      osc.stop(now + i * 0.12 + 0.12)
    }
  } catch {
    /* 不能出声就算了 */
  }
}
