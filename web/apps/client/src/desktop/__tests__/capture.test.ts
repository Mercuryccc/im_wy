// @vitest-environment node
// 截图的主窗口这一侧：告诉 Rust 发送目标、收到截图后按图片消息发出、注册全局快捷键。
import type { Ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { toasts } from '../../im/notify'
import { prefs } from '../../im/prefs'
import { sendFiles } from '../../im/transfers'
import { applyHotkeys, installCapture, startCapture } from '../capture'
import { fakeTauri } from './fake-tauri'

// 会话状态换成可以直接改的 ref（vi.mock 的工厂会提升到文件顶部，ref 在工厂里建）
const session = vi.hoisted(() => ({
  view: undefined as unknown as Ref<string>,
  activeConversation: undefined as unknown as Ref<unknown>,
  activeCaps: undefined as unknown as Ref<unknown>,
}))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  session.view = ref('messages')
  session.activeConversation = ref(undefined)
  session.activeCaps = ref(undefined)
  return session
})
vi.mock('../../im/transfers', () => ({
  sendFiles: vi.fn(async () => 1),
  pastedName: () => '截图 2026-12-21 10.42.05.png',
}))

const tauri = fakeTauri()
const flush = () => new Promise((r) => setTimeout(r, 0))
const lastToast = () => toasts.value.at(-1)?.text

beforeEach(() => {
  tauri.reset()
  vi.stubGlobal('window', { __TAURI_INTERNALS__: tauri.internals })
  tauri.handlers.capture_target = () => undefined
  tauri.handlers.hotkeys_set = () => []
  session.view.value = 'messages'
  session.activeConversation.value = undefined
  session.activeCaps.value = undefined
  prefs.hotkeys = { capture: 'Ctrl+Alt+A', toggle: 'Ctrl+Alt+W' }
  vi.mocked(sendFiles).mockClear()
})

afterEach(() => vi.unstubAllGlobals())

describe('截图：主窗口', () => {
  it('当前会话能发消息时把它作为发送目标告诉 Rust；不能发、离开聊天页时清掉', async () => {
    await installCapture()
    session.activeConversation.value = { id: 1024, type: 'group', name: '信息技术部' }
    session.activeCaps.value = { canSend: true }
    await flush()
    session.activeCaps.value = { canSend: false }
    await flush()
    session.activeCaps.value = { canSend: true }
    session.view.value = 'settings'
    await flush()
    expect(tauri.called('capture_target')).toEqual([
      { target: null },
      { target: { convId: 1024, name: '信息技术部' } },
      { target: null },
    ])
  })

  it('收到 capture://send：取走截图，按图片消息发到目标会话（与粘贴的截图同样命名）', async () => {
    tauri.handlers.capture_take = () => new Uint8Array([0x89, 0x50, 0x4e, 0x47]).buffer
    await installCapture()
    tauri.emit('capture://send', 1024)
    await flush()
    const [convId, files, names] = vi.mocked(sendFiles).mock.calls[0]!
    expect(convId).toBe(1024)
    expect(files[0]!.type).toBe('image/png')
    expect(files[0]!.size).toBe(4)
    expect(names).toEqual(['截图 2026-12-21 10.42.05.png'])
  })

  it('取截图失败时提示重新截图', async () => {
    tauri.handlers.capture_take = () => Promise.reject('截图已经发出')
    await installCapture()
    tauri.emit('capture://send', 1024)
    await flush()
    expect(sendFiles).not.toHaveBeenCalled()
    expect(lastToast()).toBe('截图已经发出')
  })

  it('按个人设置注册全局快捷键；被别的程序占用的提示去设置里换一个', async () => {
    prefs.hotkeys = { capture: 'Ctrl+Shift+X', toggle: 'Ctrl+Alt+W' }
    tauri.handlers.hotkeys_set = () => ['toggle']
    expect(await applyHotkeys()).toEqual(['toggle'])
    expect(tauri.called('hotkeys_set')).toEqual([{ capture: 'Ctrl+Shift+X', toggle: 'Ctrl+Alt+W' }])
    expect(lastToast()).toBe('显示或隐藏主窗口的快捷键 Ctrl + Alt + W 已被其他程序占用，请在设置里换一个')
  })

  it('点“截图”开始截图，失败时提示原因', async () => {
    tauri.handlers.capture_start = () => Promise.reject('枚举显示器失败')
    startCapture()
    await flush()
    expect(tauri.called('capture_start')).toHaveLength(1)
    expect(lastToast()).toBe('枚举显示器失败')
  })
})
