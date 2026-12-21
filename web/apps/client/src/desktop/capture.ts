/**
 * 截图的主窗口这一侧（「截图、标注与桌面端文件集成」）；截图界面本身在 capture/（每块显示器一个遮罩窗口）。
 *
 * - 把当前会话告诉 Rust，遮罩窗口的工具条显示“发送到 <会话名>”；不在聊天页、不能发消息（已退出、禁言等）时没有发送目标。
 * - 截图发送时 Rust 发来 capture://send（目标会话 ID），这里取走 PNG，按图片消息发出（与粘贴的截图走同一条上传流程）。
 * - 全局快捷键：启动时按个人设置注册，被别的程序占用时提示去设置里换一个；
 *   设置里录入新组合键时先全部注销（免得按下的组合键直接触发截图或隐藏主窗口），录完再注册。
 */
import { watch } from 'vue'
import { conversationTitle } from '@im/core'
import { toast, toastError } from '../im/notify'
import { prefs, savePrefs } from '../im/prefs'
import { activeCaps, activeConversation, view } from '../im/session'
import { pastedName, sendFiles } from '../im/transfers'
import { invoke, listen } from './bridge'

export type HotkeyAction = 'capture' | 'toggle'

export const HOTKEY_LABELS: Record<HotkeyAction, string> = { capture: '截图', toggle: '显示或隐藏主窗口' }

/** “Ctrl+Alt+A” → “Ctrl + Alt + A”（原型的写法）。 */
export function formatHotkey(combo: string): string {
  return combo.split('+').join(' + ')
}

/** 开始截图（输入区的“截图”按钮；快捷键和托盘菜单由 Rust 直接开始）。 */
export function startCapture(): void {
  void invoke('capture_start').catch((e) => toastError(e, '截图失败，请重试'))
}

function currentTarget(): { convId: number; name: string } | null {
  const conv = activeConversation.value
  if (view.value !== 'messages' || !conv || !activeCaps.value?.canSend) return null
  return { convId: conv.id, name: conversationTitle(conv) }
}

async function sendShot(convId: number): Promise<void> {
  try {
    const png = await invoke<ArrayBuffer>('capture_take')
    const file = new File([png], 'image.png', { type: 'image/png' })
    await sendFiles(convId, [file], [pastedName(file)])
  } catch (e) {
    toastError(e, '截图没有发出去，请重新截图')
  }
}

const register = () => invoke<HotkeyAction[]>('hotkeys_set', { ...prefs.hotkeys })

/** 按个人设置注册全局快捷键，被别的程序占用的给出提示；返回没注册上的动作。 */
export async function applyHotkeys(): Promise<HotkeyAction[]> {
  const taken = await register()
  for (const a of taken) {
    toast(`${HOTKEY_LABELS[a]}的快捷键 ${formatHotkey(prefs.hotkeys[a])} 已被其他程序占用，请在设置里换一个`, 'warn', 5000)
  }
  return taken
}

/** 录入新组合键时先注销全部全局快捷键。 */
export function suspendHotkeys(): Promise<void> {
  return invoke<HotkeyAction[]>('hotkeys_set', { capture: '', toggle: '' }).then(
    () => undefined,
    () => undefined,
  )
}

/** 取消录入：按原来的设置重新注册（占用的提示启动时已经给过，这里不再提示）。 */
export function resumeHotkeys(): Promise<void> {
  return register().then(
    () => undefined,
    () => undefined,
  )
}

const MODIFIER = /^(Control|Alt|Shift|Meta|OS)(Left|Right)?$/
const BY_CODE = /^(?:Key([A-Z])|Digit(\d)|(F(?:[1-9]|1[0-2])))$/
const BY_KEY = /^(?:([a-zA-Z0-9])|(F(?:[1-9]|1[0-2])))$/

type KeyPress = Pick<KeyboardEvent, 'key' | 'code' | 'ctrlKey' | 'altKey' | 'shiftKey' | 'metaKey'>

/** 按下的是哪个字母、数字或 F1–F12；按物理键位认（不受 Shift、输入法影响），个别远程桌面、虚拟键盘没有 code 时按 key 认。 */
function keyName(e: KeyPress): string | null {
  const byCode = BY_CODE.exec(e.code)
  if (byCode) return byCode[1] ?? byCode[2] ?? byCode[3] ?? null
  if (e.code) return null
  const byKey = BY_KEY.exec(e.key)
  return byKey ? (byKey[1]?.toUpperCase() ?? byKey[2] ?? null) : null
}

/**
 * 录入时按下的键 → “Ctrl+Alt+A”。只按了修饰键返回 null（继续等）；
 * 与 Rust 一致：Ctrl / Alt / Shift 加字母、数字或 F1–F12，且要有 Ctrl 或 Alt（只按 Shift 会挡住正常打字）。
 */
export function hotkeyFromKey(e: KeyPress): { combo: string } | { error: string } | null {
  if (MODIFIER.test(e.code || e.key)) return null
  const key = keyName(e)
  if (!key || e.metaKey || !(e.ctrlKey || e.altKey)) {
    return { error: '请用 Ctrl 或 Alt 加字母、数字或 F1–F12' }
  }
  return { combo: [e.ctrlKey && 'Ctrl', e.altKey && 'Alt', e.shiftKey && 'Shift', key].filter(Boolean).join('+') }
}

/**
 * 设置里改一个全局快捷键：注册上了才保存；和另一个相同、被别的程序占用或注册失败时
 * 恢复原来的组合键并返回原因。调用前已经 suspendHotkeys，这里无论成败都会重新注册。
 */
export async function changeHotkey(action: HotkeyAction, combo: string): Promise<string | null> {
  const other: HotkeyAction = action === 'capture' ? 'toggle' : 'capture'
  if (combo === prefs.hotkeys[other]) {
    await resumeHotkeys()
    return `和“${HOTKEY_LABELS[other]}”的快捷键相同，换一个`
  }
  const old = prefs.hotkeys[action]
  prefs.hotkeys[action] = combo
  const taken = await register().catch(() => null)
  if (taken && !taken.includes(action)) {
    savePrefs()
    return null
  }
  prefs.hotkeys[action] = old
  await resumeHotkeys()
  return taken ? `${formatHotkey(combo)} 已被其他程序占用，换一个` : '快捷键没有设置成功，请重试'
}

export async function installCapture(): Promise<void> {
  watch(
    () => JSON.stringify(currentTarget()),
    (target) => void invoke('capture_target', { target: JSON.parse(target) }).catch(() => undefined),
    { immediate: true },
  )
  await listen<number>('capture://send', (convId) => void sendShot(convId))
  await applyHotkeys().catch((e) => toastError(e, '全局快捷键没有设置成功'))
}
