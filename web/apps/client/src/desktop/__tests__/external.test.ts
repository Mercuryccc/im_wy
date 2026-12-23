import { afterEach, describe, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ desktop: false, invoke: vi.fn() }))
vi.mock('../bridge', () => ({ isDesktop: () => h.desktop, invoke: h.invoke }))

const { openExternal } = await import('../external')
const URL = 'https://im.example/a'

afterEach(() => vi.unstubAllGlobals())

describe('打开外部网址', () => {
  it('浏览器端开新标签页，对方页面不能反过来操作聊天页', async () => {
    const open = vi.fn()
    vi.stubGlobal('window', { open })
    await openExternal(URL)
    expect(open).toHaveBeenCalledWith(URL, '_blank', 'noopener,noreferrer')
    expect(h.invoke).not.toHaveBeenCalled()
  })

  it('桌面端交给系统默认浏览器；打不开时把错误交给调用方', async () => {
    h.desktop = true
    await openExternal(URL)
    expect(h.invoke).toHaveBeenCalledWith('open_external', { url: URL })
    h.invoke.mockRejectedValue(new Error('没能打开系统的默认浏览器'))
    await expect(openExternal(URL)).rejects.toThrow('没能打开')
  })
})
