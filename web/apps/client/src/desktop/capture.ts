/**
 * 截图的主窗口这一侧（「截图、标注与桌面端文件集成」）；截图界面本身在 capture/（每块显示器一个遮罩窗口）。
 *
 * - 把当前会话告诉 Rust，遮罩窗口的工具条显示“发送到 <会话名>”；不在聊天页、不能发消息（已退出、禁言等）时没有发送目标。
 * - 截图发送时 Rust 发来 capture://send（目标会话 ID），这里取走 PNG，按图片消息发出（与粘贴的截图走同一条上传流程）。
 * - 全局快捷键：启动时、设置里改了之后按个人设置注册；被别的程序占用时提示去设置里换一个。
 */
import { watch } from 'vue'
import { conversationTitle } from '@im/core'
import { toast, toastError } from '../im/notify'
import { prefs } from '../im/prefs'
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

/** 按个人设置注册全局快捷键，被别的程序占用的给出提示；返回没注册上的动作。 */
export async function applyHotkeys(): Promise<HotkeyAction[]> {
  const taken = await invoke<HotkeyAction[]>('hotkeys_set', { ...prefs.hotkeys })
  for (const a of taken) {
    toast(`${HOTKEY_LABELS[a]}的快捷键 ${formatHotkey(prefs.hotkeys[a])} 已被其他程序占用，请在设置里换一个`, 'warn', 5000)
  }
  return taken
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
