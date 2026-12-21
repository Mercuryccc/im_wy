import { afterEach, describe, expect, it, vi } from 'vitest'

vi.mock('@im/ui', () => ({
  avatarColorVar: () => 'var(--av-1)',
  avatarInitial: (name: string) => name.slice(0, 1),
}))

const { browserNotifier, browserNotifyPermission, requestBrowserNotify } = await import('../system-notify')

const notice = { key: 'm1', convId: 7, seq: 3, msgId: 'm1', title: '张伟', body: '现场照片我放到部门空间了', strong: false, avatarName: '张伟', group: false, reply: true }

/** 假的浏览器通知：记下弹过的通知。 */
function fakeNotification(permission: NotificationPermission, answer: NotificationPermission = permission) {
  const shown: Array<{ title: string; options: NotificationOptions; onclick: (() => void) | null; close: () => void }> = []
  class FakeNotification {
    static permission = permission
    static requestPermission = vi.fn(async () => (FakeNotification.permission = answer))
    onclick: (() => void) | null = null
    close = vi.fn()
    constructor(public title: string, public options: NotificationOptions) {
      shown.push(this)
    }
  }
  vi.stubGlobal('Notification', FakeNotification)
  // node 环境没有 window；jsdom 里有，用它自己的 focus
  if (typeof window === 'undefined') vi.stubGlobal('window', { focus: vi.fn() })
  return { shown, FakeNotification }
}

afterEach(() => vi.unstubAllGlobals())

describe('浏览器通知', () => {
  it('浏览器不支持：不弹，调用方改用页面内的小卡片', () => {
    vi.stubGlobal('Notification', undefined)
    expect(browserNotifyPermission()).toBe('unsupported')
    expect(browserNotifier.available()).toBe(false)
    expect(browserNotifier.show(notice, () => undefined)).toBe(false)
  })

  it('没授权：不弹，也不自动弹授权框', () => {
    const { shown, FakeNotification } = fakeNotification('default')
    expect(browserNotifier.show(notice, () => undefined)).toBe(false)
    expect(shown).toHaveLength(0)
    expect(FakeNotification.requestPermission).not.toHaveBeenCalled()
  })

  it('授权过：弹通知，点通知回到页面并跳到那条消息', () => {
    const { shown } = fakeNotification('granted')
    const open = vi.fn()
    expect(browserNotifier.show(notice, open)).toBe(true)
    expect(shown[0]).toMatchObject({ title: '张伟', options: { body: '现场照片我放到部门空间了', tag: 'm1', silent: true } })
    shown[0]!.onclick?.()
    expect(open).toHaveBeenCalledOnce()
    expect(shown[0]!.close).toHaveBeenCalled()
  })

  it('点「允许」才问浏览器；被拒绝就记下来', async () => {
    const { FakeNotification } = fakeNotification('default', 'denied')
    await expect(requestBrowserNotify()).resolves.toBe('denied')
    expect(FakeNotification.requestPermission).toHaveBeenCalledOnce()
    expect(browserNotifyPermission()).toBe('denied')
  })
})
